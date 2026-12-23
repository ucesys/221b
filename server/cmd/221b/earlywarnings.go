package main

import (
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/earlywarnings"
)

// --- Observability M2: Administration › Observability › Early warnings ---

// wireEarlyWarnings opens what the page sets beside the channels: the
// namespaces watched, kept in the database (MX-36). The channels' switch
// for early warnings is the cards' own; the cards learn here which
// signatures in pilot or live name a channel, so that Settings › Watson
// cannot remove one they name (the M2 contract).
func (w *wiring) wireEarlyWarnings() {
	w.earlyWarnings = earlywarnings.NewPG(w.database)
	if w.cardStore != nil {
		w.cardStore.SetChannelUses(cards.ChannelsNamedPG(w.database))
	}
}
