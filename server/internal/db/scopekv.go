package db

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/kv"
)

// ScopeKV keeps a service's singleton documents as scopes of the settings
// table (model rule 14), behind the kv.Backend the service already reads
// and writes them through: each key it is given is one scope, and the
// row's version is the version a save is made over. A service whose
// record is one document read whole needs no repository beyond this.
type ScopeKV struct {
	d *DB
	// scopes names the scope of each key.
	scopes map[string]string
}

// NewScopeKV keeps each key of scopes (key to scope) in d.
func NewScopeKV(d *DB, scopes map[string]string) *ScopeKV {
	return &ScopeKV{d: d, scopes: scopes}
}

// Has says whether key is one of the documents kept here.
func (s *ScopeKV) Has(key string) bool { _, ok := s.scopes[key]; return ok }

func (s *ScopeKV) scope(key string) (string, error) {
	scope, ok := s.scopes[key]
	if !ok {
		return "", errors.New("the database keeps no settings under " + key)
	}
	return scope, nil
}

// LoadKey returns the scope's document and its version; a scope never
// saved is kv.ErrNotFound at version "0".
func (s *ScopeKV) LoadKey(ctx context.Context, key string) ([]byte, string, error) {
	scope, err := s.scope(key)
	if err != nil {
		return nil, "", err
	}
	var b []byte
	var version int
	err = s.d.Do(ctx, func(q Querier) (err error) {
		b, version, err = LoadScope(ctx, q, scope)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return nil, "0", kv.ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	return b, strconv.Itoa(version), nil
}

// SaveKey writes the scope's document over version ("" for whatever it is
// at), announces the change to the other replicas, and returns the new
// version; kv.ErrConflict when another writer came first.
func (s *ScopeKV) SaveKey(ctx context.Context, key string, b []byte, version string) (string, error) {
	scope, err := s.scope(key)
	if err != nil {
		return "", err
	}
	over := AnyVersion
	if version != "" {
		if over, err = strconv.Atoi(version); err != nil {
			return "", kv.ErrConflict
		}
	}
	var next int
	err = s.d.Tx(ctx, func(tx pgx.Tx) (err error) {
		if next, err = SaveScope(ctx, tx, scope, b, over, ""); err != nil {
			return err
		}
		return s.d.Notify(ctx, tx, "settings/"+scope)
	})
	if errors.Is(err, ErrConflict) {
		return "", kv.ErrConflict
	}
	return strconv.Itoa(next), err
}

// DeleteKey removes the scope.
func (s *ScopeKV) DeleteKey(ctx context.Context, key string) error {
	scope, err := s.scope(key)
	if err != nil {
		return err
	}
	return s.d.Do(ctx, func(q Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM settings WHERE scope = $1", scope)
		return err
	})
}

// ImportIDs are the names the one-time copies are recorded under: the keys.
func (s *ScopeKV) ImportIDs() []string {
	ids := make([]string, 0, len(s.scopes))
	for key := range s.scopes {
		ids = append(ids, key)
	}
	sort.Strings(ids)
	return ids
}

// Import copies each key's document from another backend into its scope,
// once each (DB-17), and returns the keys it copied. A scope saved already
// is left as it is (db#8): a copy tried again after a start whose copy
// failed must not write the ConfigMap's document over what was saved
// since. A document that is not JSON is not copied, as it could not be
// read before either (db-cut-10): before, one such value failed the copy
// of every scope at every start.
func (s *ScopeKV) Import(ctx context.Context, from kv.Backend, source string) ([]string, error) {
	var copied []string
	for _, key := range s.ImportIDs() {
		scope := s.scopes[key]
		wrote := false
		_, err := s.d.ImportOnce(ctx, key, source, func(ctx context.Context, tx pgx.Tx) (int, error) {
			wrote = false
			b, _, err := from.LoadKey(ctx, key)
			if errors.Is(err, kv.ErrNotFound) {
				return 0, nil
			}
			if err != nil {
				return 0, err
			}
			if !json.Valid(b) {
				return 0, nil
			}
			// Insert only: version 0 is a scope never saved.
			if _, err = SaveScope(ctx, tx, scope, b, 0, ""); errors.Is(err, ErrConflict) {
				return 0, nil
			} else if err != nil {
				return 0, err
			}
			wrote = true
			return 1, nil
		})
		if err != nil {
			return copied, err
		}
		if wrote {
			copied = append(copied, key)
		}
	}
	return copied, nil
}
