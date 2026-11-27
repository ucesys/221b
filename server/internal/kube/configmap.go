package kube

import (
	"context"
	"errors"

	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/settings"
)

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
