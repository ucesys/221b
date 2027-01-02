package learning

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/signatures"
)

// Cases reads the completed cases (*casework.Service).
type Cases interface {
	Completed(ctx context.Context, n int) (casework.Completed, bool, error)
}

// Signatures keeps what the job suggests (*signatures.Service).
type Signatures interface {
	Suggest(ctx context.Context, form, reason, run, by string) (signatures.Entry, error)
	StartBacktest(ctx context.Context, id, cluster, by string) (signatures.Backtest, signatures.Version, error)
	Store() signatures.Store
}

// Options are what the service is made of.
type Options struct {
	Store Store
	Cases Cases
	// Signatures keeps what is suggested; nil suggests none.
	Signatures Signatures
	// Querier asks a cluster's store as the console itself
	// (lestrade.ErrNoSource for none), and Cache is its cluster's cache.
	Querier func(ctx context.Context, cluster string) (firetest.Querier, time.Duration, error)
	Cache   func(cluster string) platform.Source
	// HideAppMetrics says whether an application's own metrics are kept
	// from AI (sherlocktools.HideAppMetricsOption); nil is no.
	HideAppMetrics func(ctx context.Context) bool
	// Fire starts the jobs an event starts (jobs.Service.Fire).
	Fire   func(ev jobs.Event) int
	Now    func() time.Time
	Logger *slog.Logger
}

// Service learns from the completed cases, and compares the new anomalies
// with them.
type Service struct {
	o     Options
	queue chan lestrade.Anomaly
	once  sync.Once
}

// queued is how many anomalies may wait to be compared; more are not.
const queued = 200

// New makes it; Run compares the anomalies it is given.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Cache == nil {
		o.Cache = func(string) platform.Source { return nil }
	}
	return &Service{o: o, queue: make(chan lestrade.Anomaly, queued)}
}

// --- A completed case (MX-30, and what starts MX-29) ---

// objectOf is a case's object as the store's objects are; false for none.
func objectOf(c casework.Completed) (firetest.Object, bool) {
	if c.Object == nil || c.Cluster == "" {
		return firetest.Object{}, false
	}
	return firetest.Object{Cluster: c.Cluster, Kind: c.Object.Kind, Namespace: c.Object.Namespace, Name: c.Object.Name}, true
}

// Completed learns from a completed case: it measures and keeps its
// fingerprint, and starts the job that may suggest a signature from it
// when its RCA says when the problem began and its category is one whose
// failures show in the metrics beforehand (casework.HookFunc).
func (s *Service) Completed(ctx context.Context, c casework.Completed) {
	f, err := s.fingerprint(ctx, c)
	if err != nil {
		if !errors.Is(err, ErrNotWatched) && !errors.Is(err, lestrade.ErrNoSource) {
			s.o.Logger.Warn("a completed case's fingerprint could not be measured", "case", c.Key, "err", err)
		}
		return
	}
	if err := s.o.Store.PutFingerprint(ctx, f); err != nil {
		s.o.Logger.Warn("a completed case's fingerprint cannot be kept", "case", c.Key, "err", err)
		return
	}
	if s.o.Fire != nil && whyNotSuggested(c, f) == "" {
		s.o.Fire(jobs.Event{Kind: jobs.EventCompleted, JobKind: jobs.KindSignature, Cluster: c.Cluster, Key: "completed:" + c.Key,
			Label: fmt.Sprintf("Case %s, completed", c.Key), Ref: "case:" + c.Key, Data: c.Number})
	}
}

func (s *Service) fingerprint(ctx context.Context, c casework.Completed) (Fingerprint, error) {
	obj, ok := objectOf(c)
	if !ok {
		return Fingerprint{}, ErrNotWatched
	}
	q, _, err := s.o.Querier(ctx, c.Cluster)
	if err != nil {
		return Fingerprint{}, err
	}
	f, err := Measure(ctx, q, s.o.Cache(c.Cluster), obj, c.ProblemBegan(), s.o.Now())
	f.Number = c.Number
	return f, err
}

// --- A new anomaly (MX-30) ---

// Anomaly hears a confirmed anomaly or trend (lestrade.Options.Compare):
// it is compared in the background, one after another.
func (s *Service) Anomaly(a lestrade.Anomaly) {
	select {
	case s.queue <- a:
	default:
		s.o.Logger.Warn("too many anomalies wait to be compared with the past cases: this one is not", "anomaly", a.ID)
	}
}

// Run compares the anomalies as they come, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	s.once.Do(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case a := <-s.queue:
				actx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				if err := s.Compare(actx, a); err != nil && ctx.Err() == nil {
					s.o.Logger.Warn("an anomaly could not be compared with the past cases", "anomaly", a.ID, "err", err)
				}
				cancel()
			}
		}
	})
}

// kindsLike are the kinds of object an object is compared with: its own,
// and for a workload or its pod every kind of workload.
func kindsLike(kind string) []string {
	switch kind {
	case "Pod", "Deployment", "StatefulSet", "DaemonSet":
		return []string{"Deployment", "StatefulSet", "DaemonSet"}
	case "Node", "PersistentVolumeClaim":
		return []string{kind}
	}
	return nil
}

// Compare measures an anomaly's object and keeps the past cases it
// resembles. With no fingerprint of its kind of object nothing is
// measured, and the case it belongs to is not one it resembles.
func (s *Service) Compare(ctx context.Context, a lestrade.Anomaly) error {
	kinds := kindsLike(a.Object.Kind)
	if kinds == nil {
		return nil
	}
	past, err := s.o.Store.Fingerprints(ctx, kinds...)
	if err != nil {
		return err
	}
	past = slices.DeleteFunc(past, func(f Fingerprint) bool { return fmt.Sprintf("C-%d", f.Number) == a.Case })
	if len(past) == 0 {
		return nil
	}
	q, _, err := s.o.Querier(ctx, a.Cluster)
	if errors.Is(err, lestrade.ErrNoSource) {
		return nil
	} else if err != nil {
		return err
	}
	obj, now := a.Object, s.o.Now()
	obj.Cluster = a.Cluster
	f, err := Measure(ctx, q, s.o.Cache(a.Cluster), obj, now, now)
	if errors.Is(err, ErrNotWatched) {
		return nil
	} else if err != nil {
		return err
	}
	return s.o.Store.SetSimilar(ctx, a.ID, MostAlike(f, past, now.UTC()))
}

// SimilarTo are the completed cases an anomaly resembles, each as it
// stands now: one opened again since is no past case.
func (s *Service) SimilarTo(ctx context.Context, anomaly string) ([]PastCase, error) {
	list, err := s.o.Store.SimilarOf(ctx, anomaly)
	if err != nil {
		return nil, err
	}
	var out []PastCase
	for _, x := range list {
		c, ok, err := s.o.Cases.Completed(ctx, x.Number)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, PastCase{Similar: x, Case: c})
		}
	}
	return out, nil
}

// PastCase is a past case an anomaly resembles.
type PastCase struct {
	Similar
	Case casework.Completed
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}
