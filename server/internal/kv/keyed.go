package kv

import (
	"context"
	"errors"
)

// ErrFull is a save refused for its size: the key, or what holds it, would
// pass its limit. The error says which and by how much.
var ErrFull = errors.New("too large to keep")

// Deleter is a backend that can drop a key.
type Deleter interface {
	DeleteKey(ctx context.Context, key string) error
}

// Keyed sends the keys it names to backends of their own and every other
// key to Rest, with nothing read from Rest in their place: the console
// keeps each of a service's documents where the database keeps it, and
// every key it does not name nowhere (Phase 13, DB-69).
type Keyed struct {
	Keys map[string]Backend
	Rest Backend
}

func (k *Keyed) of(key string) Backend {
	if b, ok := k.Keys[key]; ok && b != nil {
		return b
	}
	return k.Rest
}

func (k *Keyed) LoadKey(ctx context.Context, key string) ([]byte, string, error) {
	return k.of(key).LoadKey(ctx, key)
}

func (k *Keyed) SaveKey(ctx context.Context, key string, b []byte, version string) (string, error) {
	return k.of(key).SaveKey(ctx, key, b, version)
}

// DeleteKey drops a key where it is kept, when that backend can.
func (k *Keyed) DeleteKey(ctx context.Context, key string) error {
	if d, ok := k.of(key).(Deleter); ok {
		return d.DeleteKey(ctx, key)
	}
	return nil
}
