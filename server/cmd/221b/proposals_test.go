package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/knowledge"
	"github.com/ucesys/221b/server/internal/kv"
)

type driftConsole struct{ hosts []knowledge.ConsoleHost }

func (c driftConsole) Items(context.Context) ([]knowledge.ConsoleItem, error) { return nil, nil }
func (c driftConsole) Hosts(context.Context) ([]knowledge.ConsoleHost, error) { return c.hosts, nil }

// owner-36, through the cards store as the console wires it: a drift
// card a person approves or rejects keeps its difference from being
// proposed again, whether the store's hook tells Mycroft or the next
// check reads the card; one that expires does not.
func TestADriftCardDecidedIsNotProposedAgain(t *testing.T) {
	for _, hook := range []bool{true, false} {
		for _, how := range []string{"approved", "rejected", "expired"} {
			t.Run(how, func(t *testing.T) {
				ctx := t.Context()
				var ahead atomic.Int64
				now := func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
				log := slog.New(slog.DiscardHandler)
				st := cards.New(cards.Options{Backend: &kv.Memory{}, Logger: log, Now: now,
					Cluster: func(id string) (cards.ClusterInfo, bool) { return cards.ClusterInfo{Name: id}, true }})
				t.Cleanup(st.Wait)
				prop := &knowledgeProposer{}
				prop.cards.Store(&cardsProposer{st})
				wiki := knowledge.NewMemoryStore()
				body, _ := json.Marshal(knowledge.Manifest{Items: map[string]*knowledge.ItemState{
					"documents:hosts.md": {Source: "documents", ID: "hosts.md", Title: "Hosts", Hosts: []knowledge.HostFact{{Name: "db-3", Address: "10.0.0.3"}}}}})
				wiki.Put(knowledge.ManifestPath, body)
				svc := knowledge.New(knowledge.Options{Store: wiki, Dir: t.TempDir(), Proposer: prop, Logger: log, Now: now,
					Console: driftConsole{[]knowledge.ConsoleHost{{Cluster: "local", Name: "db-3", Address: "10.0.9.9", Kind: "host", Answering: true}}}})
				t.Cleanup(svc.Wait)
				if err := svc.Refresh(ctx); err != nil {
					t.Fatal(err)
				}
				var cases atomic.Int64
				if hook {
					st.OnChange(cardChanged(svc, log, func(cards.Card) { cases.Add(1) }))
				}
				if res, err := svc.Drift(ctx); err != nil || res.Proposals != 1 {
					t.Fatalf("the first check: %+v, %v", res, err)
				}
				list, err := st.List(ctx, cards.Filter{})
				if err != nil || len(list) != 1 {
					t.Fatalf("%d cards, %v", len(list), err)
				}
				id := list[0].ID
				pat := cards.Person{Key: "pat", Name: "Pat"}
				switch how {
				case "approved":
					if _, err := st.Approve(ctx, id, cards.Approver{Person: pat, Admin: true}, ""); err != nil {
						t.Fatal(err)
					}
					st.Wait()
				case "rejected":
					if _, err := st.Reject(ctx, id, pat, "known"); err != nil {
						t.Fatal(err)
					}
				case "expired":
					ahead.Store(int64(25 * time.Hour))
					st.Sweep(ctx)
				}
				if hook && cases.Load() == 0 {
					t.Error("the cases did not hear of the change")
				}
				ahead.Add(int64(time.Hour))
				res, err := svc.Drift(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if how == "expired" {
					if res.Proposals != 1 || len(res.NotProposed) != 0 {
						t.Fatalf("expired: %+v", res)
					}
					return
				}
				if res.Proposals != 0 || len(res.NotProposed) != 1 || !strings.Contains(res.NotProposed[0], how+" on ") || !strings.Contains(res.NotProposed[0], "("+id+")") {
					t.Fatalf("%s: %+v", how, res)
				}
				if list, _ := st.List(ctx, cards.Filter{}); len(list) != 1 {
					t.Fatalf("%d cards", len(list))
				}
			})
		}
	}
}

// owner-36: what counts as a decision on a drift card.
func TestWhatDecidesADriftCard(t *testing.T) {
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	card := func(edit func(*cards.Card)) cards.Card {
		c := cards.Card{ID: "PC-7", Proposal: cards.Proposal{Agent: knowledge.MycroftID, Source: cards.Source{Kind: "knowledge", ID: knowledge.DriftSourceID},
			Actions: []cards.Action{{Kind: "record", Args: map[string]any{"name": "db-3"}}}}}
		edit(&c)
		return c
	}
	approved := []cards.Decision{{At: at.Add(-time.Hour)}, {At: at}}
	for _, x := range []struct {
		name, verdict string
		c             cards.Card
	}{
		{"applied", knowledge.DriftApproved, card(func(c *cards.Card) { c.State, c.Approvals = cards.Applied, approved })},
		{"approved, its action failed", knowledge.DriftApproved, card(func(c *cards.Card) { c.State, c.Approvals = cards.Failed, approved })},
		{"rejected after a first approval", knowledge.DriftRejected, card(func(c *cards.Card) {
			c.State, c.Approvals, c.Rejection = cards.Rejected, approved[:1], &cards.Decision{At: at}
		})},
		{"one approval of two", "", card(func(c *cards.Card) { c.State, c.Approvals = cards.Queued, approved[:1] })},
		{"expired with one of two", "", card(func(c *cards.Card) { c.State, c.Approvals = cards.Expired, approved[:1] })},
		{"replaced", "", card(func(c *cards.Card) { c.State = cards.Replaced })},
		{"another of Mycroft's cards", "", card(func(c *cards.Card) { c.State, c.Approvals, c.Source.ID = cards.Applied, approved, "documents:hosts.md" })},
		{"another agent's", "", card(func(c *cards.Card) { c.State, c.Approvals, c.Agent = cards.Applied, approved, "auditor" })},
	} {
		d, ok := driftDecision(x.c)
		if ok != (x.verdict != "") || d.Verdict != x.verdict || (ok && (!d.At.Equal(at) || d.Card != "PC-7")) {
			t.Errorf("%s: %+v, %v", x.name, d, ok)
		}
	}
}
