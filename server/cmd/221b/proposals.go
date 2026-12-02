package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/knowledge"
)

// cardsProposer hands what the agents on their own propose to the cards
// store (WC-01), so it waits in AIOps › Inbox and survives a restart. The
// producers keep a proposal of their own with the cards' JSON shape, so a
// proposal crosses as JSON.
type cardsProposer struct{ store *cards.Store }

func (c cardsProposer) propose(ctx context.Context, v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var p cards.Proposal
	if err := json.Unmarshal(b, &p); err != nil {
		return "", fmt.Errorf("the proposed change does not fit a card: %w", err)
	}
	return c.store.Propose(ctx, p)
}

// jobsProposer is the jobs' Proposer (JB-15).
type jobsProposer struct{ cardsProposer }

func (j jobsProposer) Propose(ctx context.Context, p jobs.Proposal) (string, error) {
	return j.propose(ctx, p)
}

// knowledgeProposer is Mycroft's Proposer (KN-19). The cards store opens
// after the knowledge, so it is set once it has; until then a proposal is
// refused, and the next drift check makes it again.
type knowledgeProposer struct{ cards atomic.Pointer[cardsProposer] }

func (k *knowledgeProposer) Propose(ctx context.Context, p knowledge.Proposal) (string, error) {
	c := k.cards.Load()
	if c == nil {
		return "", errors.New("the store of proposed changes is not open yet")
	}
	return c.propose(ctx, p)
}

// DriftDecisions are the decisions on the drift checks' cards the store
// keeps (owner-36).
func (k *knowledgeProposer) DriftDecisions(ctx context.Context) ([]knowledge.DriftDecision, error) {
	c := k.cards.Load()
	if c == nil {
		return nil, errors.New("the store of proposed changes is not open yet")
	}
	list, err := c.store.List(ctx, cards.Filter{Agent: knowledge.MycroftID})
	if err != nil {
		return nil, err
	}
	var out []knowledge.DriftDecision
	for _, x := range slices.Backward(list) {
		if d, ok := driftDecision(x); ok {
			out = append(out, d)
		}
	}
	return out, nil
}

// driftDecision is what people decided on a card of Mycroft's drift
// check: approved once it has every approval it needs, whatever became of
// its action, or rejected. One that waits, expired or was replaced was
// not decided, also with a first of two approvals.
func driftDecision(c cards.Card) (knowledge.DriftDecision, bool) {
	if c.Agent != knowledge.MycroftID || c.Source.Kind != "knowledge" || c.Source.ID != knowledge.DriftSourceID || len(c.Actions) != 1 {
		return knowledge.DriftDecision{}, false
	}
	d := knowledge.DriftDecision{Args: c.Actions[0].Args, Card: c.ID}
	switch {
	case c.State == cards.Rejected && c.Rejection != nil:
		d.Verdict, d.At = knowledge.DriftRejected, c.Rejection.At
	case (c.State == cards.Approved || c.State == cards.Applied || c.State == cards.Failed) && len(c.Approvals) > 0:
		d.Verdict, d.At = knowledge.DriftApproved, c.Approvals[len(c.Approvals)-1].At
	default:
		return knowledge.DriftDecision{}, false
	}
	return d, true
}

// cardChanged hears of every card whose state changed, on the replica
// that changed it: what people decided on a drift difference is kept at
// once (owner-36; one missed here is found in the cards at the next
// check), then next hears of it.
func cardChanged(svc *knowledge.Service, log *slog.Logger, next func(cards.Card)) func(cards.Card) {
	return func(c cards.Card) {
		if d, ok := driftDecision(c); ok && svc != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if err := svc.DriftDecided(ctx, d); err != nil {
				log.Warn("what was decided on a drift difference could not be kept; the next drift check reads it from the card", "proposal", c.ID, "err", err)
			}
			cancel()
		}
		if next != nil {
			next(c)
		}
	}
}

// registerKnowledgeJobs shows Mycroft's jobs in AIOps › Jobs (KN-07,
// JB-03): each source's Wiki sync job (KN-28), made from the sources and
// changed with them, and the drift check (KN-19), which a SuperAdmin
// turns on and sets when.
func registerKnowledgeJobs(ctx context.Context, svc *knowledge.Service, js *jobs.Service) {
	if svc == nil {
		return
	}
	k := knowledge.JobDrift
	spec := k.Default
	jobs.Register(jobs.Kind{ID: k.ID, Label: k.Label, Agent: k.Agent, AgentName: "Mycroft", Order: 62, Does: "Compares the documents with what the console sees, and proposes a card for each difference",
		Default: jobs.When{Schedule: &spec}, Schedulable: true, NoFindings: true, WithoutAgent: k.WithoutAgent,
		Run: func(ctx context.Context, env *jobs.RunEnv) (jobs.Outcome, error) {
			res, err := svc.Drift(ctx)
			return jobs.Outcome{Report: res.Text}, err
		}})
	svc.SetJobs(ctx, js)
}
