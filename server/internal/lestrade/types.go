// Package lestrade is the watch (Phase 14 M2, MX-20 to MX-23, MX-25;
// docs/observability.md, "Lestrade, the watch"): a watcher on the replica
// that reads the clusters, with no agent and no AI spend, that evaluates
// the signatures in pilot or live, records their firings, raises early
// warnings, tells the notification channels, opens or joins a case, and
// gives each firing its result.
//
// This file holds the interfaces the parts of M2 agreed on (the contract
// commit): what Lestrade needs of the channels (cards) and of the cases
// (casework). The watch itself is this package's own work.
package lestrade

import (
	"context"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
)

// Notifier tells the notification channels of an early warning, the
// moment it is raised (MX-22). *cards.Store implements it.
type Notifier interface {
	// EarlyWarning sends msg to each of channelIDs that is switched on
	// for early warnings, or, when channelIDs is empty (the signature
	// names none), to every channel switched on for early warnings
	// (decision 2). It returns a delivery for each channel it tried, in
	// the channels' order: none when no channel is switched on, and the
	// warning is then told to nobody (decision 3). It never fails as a
	// whole: a channel that could not be told says why in its delivery.
	EarlyWarning(ctx context.Context, msg cards.EarlyWarningMessage, channelIDs []string) []cards.Delivery
}

// CaseOpener opens the case of an early warning, or joins the case open on
// its object or the object's node (MX-23). *casework.Service implements
// it.
type CaseOpener interface {
	// OpenForEarlyWarning opens a case for in, or adds it as evidence to
	// the case already open on one of its objects or their nodes. It
	// returns the case's id as people read it (C-12) and its number, and
	// joined is true when the case was open already.
	OpenForEarlyWarning(ctx context.Context, in casework.EarlyWarningInput) (caseID string, number int, joined bool, err error)
}
