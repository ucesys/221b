package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/settings"
	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/twoperson"
)

// The shared settings.

// wireSettings opens the shared settings and what is kept beside them.
func (w *wiring) wireSettings(ctx context.Context) error {
	cfg, log := w.cfg, w.log
	// Getting started's dismissed steps (GS-04) are a scope of the
	// database's settings (Phase 13), and so is who said Never show again
	// to the star banner (CU-21, 0.14.0).
	keys := w.scopes(map[string]string{api.SetupKey: "setup", api.StarKey: "star-prompt"})
	// The requests that wait for a second person, rows of the database's
	// approval_requests, and the shared settings. Every reader of this
	// backend, the backup among them, finds both where they are kept.
	d := w.database
	defaults := settings.Settings{RefreshSeconds: int(cfg.Refresh / time.Second)}
	w.generalOptions = settings.General(defaults)
	keys[twoperson.Key], keys[kube.SettingsKey], keys[apps.RepositoriesKey] = twoperson.NewPG(d), settings.NewPG(d, w.generalOptions), apps.NewReposPG(d)
	// Inventory: the hosts outside Kubernetes and the nodes' pairings.
	keys[nodessh.HostsKey], keys[nodessh.PairingsKey] = nodessh.NewHostsPG(d), nodessh.NewPairingsPG(d)
	// What the agents spent, for a backup: the ledger itself adds rows
	// (DB-41).
	keys[sherlock.SpendKey] = sherlock.NewSpendPG(d, nil)
	spendBackend := keptIn(keys)
	// The shared settings themselves: three scopes and the acknowledged
	// alerts' rows, read through the same backend. Every change reaches
	// every browser through the stores.
	w.inDatabase = append(w.inDatabase, "platform", "approvals", "inventory")
	storage := databaseSettings{kube.KeyStorage{Backend: spendBackend, Key: kube.SettingsKey}}
	shared := settings.NewService(ctx, storage, defaults, log.With("component", "settings"), func(st settings.State) {
		b, _ := json.Marshal(st)
		w.manager.SetSettings(st.Refresh(), b)
	})
	// Read again every few seconds: a change saved through another replica,
	// or by hand, reaches this one's browsers within seconds (P7-02).
	go shared.Run(ctx, 3*time.Second)
	w.spendBackend, w.shared = spendBackend, shared
	return nil
}

// databaseSettings is where the shared settings are kept: the database's
// rows, behind the key the service reads them by. The Settings page says
// so.
type databaseSettings struct{ kube.KeyStorage }

func (databaseSettings) Kind() string { return "database" }
