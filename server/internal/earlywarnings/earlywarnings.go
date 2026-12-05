// Package earlywarnings keeps what Administration › Observability › Early
// warnings sets beside the channels (Phase 14 M2, MX-36): for each
// cluster, the namespaces whose constant metrics the watch, Lestrade, also
// watches (decision 15 of docs/observability.md), and it reads which
// signatures in pilot or live name which channels, for the page to say who
// is told. The channels' own switch for early warnings is the cards
// package's (cards.Channel.EarlyWarnings).
//
// In M2 the choice is kept and shown: Lestrade watches only the metrics
// signatures name until the nightly pass profiles the series (M3, the M2
// contract's decision 9).
package earlywarnings

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ActionSave is the audit log's action of a save of the page.
const ActionSave = "observability.early-warnings.save"

// MaxNamespaces bounds a cluster's list of watched namespaces.
const MaxNamespaces = 50

// SeriesCap is how many constant series the watch keeps to in a cluster
// (the design's 5,000); beyond it the namespaces listed first are watched
// first. The nightly pass (M3) keeps to it.
const SeriesCap = 5000

// Namespace is one watched namespace of a cluster.
type Namespace struct {
	Cluster string `json:"cluster"`
	Name    string `json:"name"`
	// Position is its place in the cluster's list, from 0.
	Position int       `json:"position"`
	AddedAt  time.Time `json:"addedAt"`
	AddedBy  string    `json:"addedBy,omitempty"`
}

// SignatureChannels is a signature in pilot or live and the channels its
// version in effect names (none: every channel switched on for early
// warnings).
type SignatureChannels struct {
	SignatureID string   `json:"signatureId"`
	Check       string   `json:"check"`
	State       string   `json:"state"`
	Channels    []string `json:"channels"`
}

// Repo keeps the watched namespaces (ADR-162): the table
// observability_watched_namespaces.
type Repo interface {
	// Watched is every cluster's watched namespaces, by cluster and in
	// each cluster's order.
	Watched(ctx context.Context) ([]Namespace, error)
	// SetWatched replaces a cluster's list with names, in their order. A
	// namespace kept keeps when it was added and by whom; one added is
	// added at at, by by.
	SetWatched(ctx context.Context, cluster string, names []string, by string, at time.Time) error
	// Signatures are the signatures in pilot or live, by check name, with
	// the channels their version in effect names.
	Signatures(ctx context.Context) ([]SignatureChannels, error)
}

// ErrInvalid is a list that cannot be saved.
var ErrInvalid = errors.New("not valid")

// dns1123 is a namespace's name as Kubernetes takes it.
var dns1123 = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// CheckNamespaces is a cluster's list as it is kept: each name trimmed, a
// Kubernetes namespace's name, given once, at most MaxNamespaces.
func CheckNamespaces(names []string) ([]string, error) {
	if len(names) > MaxNamespaces {
		return nil, fmt.Errorf("%w: at most %d namespaces a cluster", ErrInvalid, MaxNamespaces)
	}
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		switch {
		case len(n) > 63 || !dns1123.MatchString(n):
			return nil, fmt.Errorf("%w: %q is not a namespace's name", ErrInvalid, n)
		case seen[n]:
			return nil, fmt.Errorf("%w: %s is listed twice", ErrInvalid, n)
		}
		seen[n] = true
		out = append(out, n)
	}
	return out, nil
}

// ByCluster is a list of watched namespaces as names, by cluster.
func ByCluster(list []Namespace) map[string][]string {
	out := map[string][]string{}
	for _, n := range list {
		out[n.Cluster] = append(out[n.Cluster], n.Name)
	}
	return out
}
