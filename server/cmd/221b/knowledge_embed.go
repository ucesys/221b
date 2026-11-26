package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/ucesys/221b/server/internal/ai"
	"github.com/ucesys/221b/server/internal/knowledge"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// knowledgeEmbedder embeds the knowledge search's passages and queries
// with a provider of Administration › AI (KN-55): an OpenAI-compatible
// one's /embeddings, with its credential, as the agents reach it.
type knowledgeEmbedder struct{ ai *ai.Service }

func (e knowledgeEmbedder) Embed(ctx context.Context, provider, model string, texts []string) ([][]float32, error) {
	if e.ai == nil {
		return nil, fmt.Errorf("the providers are not open")
	}
	p, ok := e.ai.ProviderOf(ctx, provider)
	if !ok {
		return nil, fmt.Errorf("there is no provider %q", provider)
	}
	if p.Provider.Kind != sherlock.KindOpenAI {
		return nil, fmt.Errorf("%s is not an OpenAI-compatible provider", p.Name)
	}
	return e.ai.Client(provider).Embed(ctx, model, texts)
}

func (e knowledgeEmbedder) Providers(ctx context.Context) []knowledge.EmbeddingProvider {
	var out []knowledge.EmbeddingProvider
	if e.ai == nil {
		return out
	}
	for _, p := range e.ai.View(ctx).Providers {
		if p.Resolved.Kind != sherlock.KindOpenAI {
			continue
		}
		out = append(out, knowledge.EmbeddingProvider{ID: p.ID, Name: p.Name, Endpoint: p.Resolved.Endpoint})
	}
	return out
}

// clusterVersions are the Kubernetes versions the clusters run, for the
// knowledge sources that follow them (KN-56).
func (w *wiring) clusterVersions(context.Context) []string {
	var out []string
	if w.manager == nil {
		return out
	}
	for _, c := range w.manager.List() {
		if c.Version != "" {
			out = append(out, c.Version)
		}
	}
	return out
}

// minVolume is the smallest size taken for a database's volume: anything
// less is a slip (500m is half a byte), not a volume.
const minVolume = 1 << 20

// volumeBytes is the database volume's size the chart gives (KN-58); 0
// when it gives none, or one that is not a whole number of bytes of a
// volume's size (500m, a negative one, one past what an int64 holds),
// which is logged (cmd-221b#13).
func volumeBytes(size string, log *slog.Logger) int64 {
	if size == "" {
		return 0
	}
	q, err := resource.ParseQuantity(size)
	if err != nil {
		log.Warn("the database's volume size is not a quantity; the knowledge index does not warn when the database fills it", "size", size, "err", err)
		return 0
	}
	n, ok := q.AsInt64()
	if !ok || n < minVolume {
		log.Warn("the database's volume size is not a volume's size (a whole number of bytes, 1Mi or more); the knowledge index does not warn when the database fills it", "size", size)
		return 0
	}
	return n
}

// claimCapacity is the capacity the cluster reports for a claim, as a
// quantity; "" when it reports none (a claim not bound yet).
func claimCapacity(ctx context.Context, cs kubernetes.Interface, namespace, name string) (string, error) {
	pvc, err := cs.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	q, ok := pvc.Status.Capacity[corev1.ResourceStorage]
	if !ok {
		return "", nil
	}
	return q.String(), nil
}

// databaseVolume reads the bundled database's data claim's capacity,
// when the chart names the claim, and makes it the volume's size the
// knowledge index measures against (KN-58): the size after an expansion
// (Storage › Expand, kubectl), from the next start rather than the next
// upgrade (cmd-221b#13). What cannot be read leaves the chart's size,
// said in the log.
func (w *wiring) databaseVolume(ctx context.Context, cs kubernetes.Interface) {
	claim, ns := w.cfg.DatabaseVolumeClaim, w.cfg.ReleaseNamespace
	if claim == "" || ns == "" || cs == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	size, err := claimCapacity(cctx, cs, ns, claim)
	switch {
	case err != nil:
		w.dbLog().Info("the database's data claim cannot be read; the knowledge index measures against the chart's volume size", "claim", ns+"/"+claim, "size", w.cfg.DatabaseVolume, "err", err)
	case size != "" && volumeBytes(size, w.dbLog()) > 0:
		w.cfg.DatabaseVolume = size
	}
}
