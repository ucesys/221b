package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/settings"
	"github.com/ucesys/221b/server/internal/version"
)

const serviceAccountNamespace = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// ConfigMapStorage reads one ConfigMap of the console's namespace, key by
// key, and deletes it whole: what is left of the ConfigMaps the console
// kept records in before 0.13 is the temporary wiki store's, whose wiki
// is copied into the database once and which is then deleted (DB-96). It
// writes no ConfigMap (DB-69).
type ConfigMapStorage struct {
	rest      rest.Interface
	namespace string
	name      string
}

// NewConfigMapStorage resolves "namespace/name" or "name" (in the pod's
// own namespace) to a storage backed by that ConfigMap.
func NewConfigMapStorage(cfg *rest.Config, ref string) (*ConfigMapStorage, error) {
	ns, name, ok := strings.Cut(ref, "/")
	if !ok {
		ns, name = "", ref
	}
	if ns == "" {
		b, err := os.ReadFile(serviceAccountNamespace)
		if err != nil {
			return nil, fmt.Errorf("the ConfigMap %q has no namespace and the pod's namespace is not mounted: %w", ref, err)
		}
		ns = strings.TrimSpace(string(b))
	}
	if name == "" || ns == "" {
		return nil, fmt.Errorf("a ConfigMap: give namespace/name, got %q", ref)
	}
	c := rest.CopyConfig(cfg)
	c.ContentType, c.AcceptContentTypes = "application/json", "application/json"
	if c.UserAgent == "" {
		c.UserAgent = "221b/" + version.Version
	}
	core, err := corev1client.NewForConfig(c)
	if err != nil {
		return nil, fmt.Errorf("creating the client for the ConfigMap %s/%s: %w", ns, name, err)
	}
	return &ConfigMapStorage{rest: core.RESTClient(), namespace: ns, name: name}, nil
}

// SettingsKey is the shared settings' key, which the database keeps
// (settings.NewPG); a release before 0.13 kept them under it in its
// settings ConfigMap.
const SettingsKey = "settings.json"

// KeyStorage is the settings kept under one key of a key-value backend:
// the database's, behind the key the service reads them by.
type KeyStorage struct {
	Backend kv.Backend
	Key     string
}

func (k KeyStorage) Kind() string { return "configmap" }

func (k KeyStorage) Load(ctx context.Context) ([]byte, string, error) {
	b, version, err := k.Backend.LoadKey(ctx, k.Key)
	if errors.Is(err, kv.ErrNotFound) {
		return nil, version, settings.ErrNotFound
	}
	return b, version, err
}

func (k KeyStorage) Save(ctx context.Context, b []byte, version string) (string, error) {
	next, err := k.Backend.SaveKey(ctx, k.Key, b, version)
	if errors.Is(err, kv.ErrConflict) {
		return "", settings.ErrConflict
	}
	return next, err
}

// Ref returns namespace/name.
func (c *ConfigMapStorage) Ref() string { return c.namespace + "/" + c.name }

// configMap is the part of a ConfigMap the storage reads.
type configMap struct {
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
	} `json:"metadata"`
	Data map[string]string `json:"data"`
}

// LoadKey reads one key of the ConfigMap and the ConfigMap's
// resourceVersion; a ConfigMap that is not there is kv.ErrNotFound with no
// version.
func (c *ConfigMapStorage) LoadKey(ctx context.Context, key string) ([]byte, string, error) {
	raw, err := rawOf(ctx, c.rest.Get().Namespace(c.namespace).Resource("configmaps").Name(c.name))
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "", kv.ErrNotFound
		}
		return nil, "", describeConfigMapError("reading", c.Ref(), err)
	}
	var cm configMap
	if err := json.Unmarshal(raw, &cm); err != nil {
		return nil, "", fmt.Errorf("the ConfigMap %s is not valid JSON: %w", c.Ref(), err)
	}
	v, ok := cm.Data[key]
	if !ok {
		return nil, cm.Metadata.ResourceVersion, kv.ErrNotFound
	}
	return []byte(v), cm.Metadata.ResourceVersion, nil
}

// Remove deletes the ConfigMap whole: the temporary wiki store's, once the
// database holds the wiki (DB-96). One that is gone already is not an
// error.
func (c *ConfigMapStorage) Remove(ctx context.Context) error {
	err := c.rest.Delete().Namespace(c.namespace).Resource("configmaps").Name(c.name).Do(ctx).Error()
	switch {
	case err == nil || apierrors.IsNotFound(err):
		return nil
	case apierrors.IsForbidden(err):
		return fmt.Errorf("not allowed to delete the ConfigMap %s; check the Role the chart installs", c.Ref())
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		return fmt.Errorf("deleting the ConfigMap %s: %s", c.Ref(), status.Status().Message)
	}
	return fmt.Errorf("deleting the ConfigMap %s: %s", c.Ref(), unreachable(err))
}

func describeConfigMapError(doing, ref string, err error) error {
	switch {
	case apierrors.IsForbidden(err):
		return fmt.Errorf("not allowed to %s the ConfigMap %s; check the Role the chart installs", verbOf(doing), ref)
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		return fmt.Errorf("%s the ConfigMap %s: %s", doing, ref, status.Status().Message)
	}
	return fmt.Errorf("%s the ConfigMap %s: %s", doing, ref, unreachable(err))
}

// verbOf is what the console was doing as a verb: "reading" is "read",
// "saving to" "save to" (kube-cut-5).
func verbOf(doing string) string {
	word, rest, _ := strings.Cut(doing, " ")
	if v, ok := map[string]string{"reading": "read", "saving": "save", "deleting": "delete", "listing": "list"}[word]; ok {
		word = v
	}
	return strings.TrimSpace(word + " " + rest)
}
