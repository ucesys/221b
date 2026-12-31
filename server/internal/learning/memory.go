package learning

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
)

// Memory is a Store in memory, for the tests and a console with no
// database.
type Memory struct {
	mu       sync.Mutex
	prints   map[int]Fingerprint
	similar  map[string][]Similar
	capacity map[string][]CapacityFinding
}

// NewMemory makes one.
func NewMemory() *Memory {
	return &Memory{prints: map[int]Fingerprint{}, similar: map[string][]Similar{}, capacity: map[string][]CapacityFinding{}}
}

var (
	_ Store = (*Memory)(nil)
	_ Store = (*PG)(nil)
)

func (m *Memory) PutFingerprint(_ context.Context, f Fingerprint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.prints, f.Number)
	if len(f.Shifts) > 0 {
		f.Shifts = slices.Clone(f.Shifts)
		m.prints[f.Number] = f
	}
	return nil
}

func (m *Memory) Fingerprints(_ context.Context, kinds ...string) ([]Fingerprint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Fingerprint
	for _, f := range m.prints {
		if slices.Contains(kinds, f.Object.Kind) {
			f.Shifts = slices.Clone(f.Shifts)
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b Fingerprint) int { return cmp.Compare(b.Number, a.Number) })
	return out, nil
}

func (m *Memory) SetSimilar(_ context.Context, anomaly string, list []Similar) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.similar[anomaly] = slices.Clone(list)
	return nil
}

func (m *Memory) SimilarOf(_ context.Context, anomaly string) ([]Similar, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.similar[anomaly]), nil
}

func (m *Memory) ReplaceCapacity(_ context.Context, cluster string, list []CapacityFinding) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.capacity[cluster] = slices.Clone(list)
	return nil
}

func (m *Memory) Capacity(_ context.Context, clusters []string) ([]CapacityFinding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []CapacityFinding
	for _, c := range clusters {
		out = append(out, m.capacity[c]...)
	}
	slices.SortStableFunc(out, inOrder)
	return out, nil
}

// inOrder puts the trends first, the soonest first, then the rest by
// object.
func inOrder(a, b CapacityFinding) int {
	rank := func(k string) int { return strings.Index(CapacityTrend+CapacityRequest+CapacityNode, k) }
	return cmp.Or(cmp.Compare(rank(a.Kind), rank(b.Kind)), a.From.Compare(b.From), strings.Compare(a.Cluster, b.Cluster),
		strings.Compare(a.Object.Namespace, b.Object.Namespace), strings.Compare(a.Object.Name, b.Object.Name), strings.Compare(a.Check, b.Check))
}
