package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/config"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/leader"
)

// Nothing is kept in memory in the Secrets' place (DB-97): without the
// release, which names the Secrets, the connections and the applications,
// the credentials, the sign-in sessions and Automation's sensitive values
// have nowhere to go, and each refuses rather than keep them in memory.
func TestNothingIsKeptInMemoryWithoutTheSecretsDB96(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &wiring{cfg: config.Config{ClusterName: "here"}, log: slog.New(slog.NewTextHandler(io.Discard, nil)), restCfg: &rest.Config{Host: "http://127.0.0.1:1"}, mode: kube.ModeURL, activity: leader.NewActivity(true), database: dbtest.Open(t)}
	if err := w.wireClusters(ctx); !errors.Is(err, errNoRelease) || w.manager != nil {
		t.Fatalf("the connections without Secrets: %v", err)
	}
	if err := w.wireCredentials(ctx); !errors.Is(err, errNoRelease) || w.creds != nil {
		t.Fatalf("the credentials without Secrets: %v", err)
	}
	if err := w.wireAuth(ctx); !errors.Is(err, errNoRelease) {
		t.Fatalf("the sessions without Secrets: %v", err)
	}
	if _, err := w.sensitiveStore(); !errors.Is(err, errNoRelease) {
		t.Fatalf("the sensitive values without Secrets: %v", err)
	}
}
