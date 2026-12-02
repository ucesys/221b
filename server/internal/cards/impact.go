package cards

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/audit"
)

// --- What is contacted for an agent's proposal (owner-30) ---
//
// Reading what an agent's helm install or upgrade would do can contact
// the address the agent names. One that is not set up in 221B is not
// contacted until someone who may approve the change asks for its impact
// (WorkOut). Until then nobody approves the change, a standing approval
// neither.

// How a plan keeps the address it waits for, in Unread, so that it reads
// as a sentence where that is shown, on a replica of before too.
const (
	waitsFor  = "its impact is not worked out yet: that would contact "
	waitsRest = ", which is not set up in 221B, so nothing was contacted there"
)

// Waits says whether an action's impact is not worked out yet, for it
// would contact an address that is not set up in 221B, and which.
func (p Plan) Waits() (address string, ok bool) {
	rest, ok := strings.CutPrefix(p.Unread, waitsFor)
	if !ok || p.Fingerprint != "" {
		return "", false
	}
	return strings.TrimSuffix(rest, waitsRest), true
}

// Waits says whether the impact of one of the card's actions is not
// worked out yet (Plan.Waits): the first's number, and the address.
func (c Card) Waits() (action int, address string, ok bool) {
	for i, p := range c.Plans {
		if a, ok := p.Waits(); ok {
			return i + 1, a, true
		}
	}
	return 0, "", false
}

// waitsText says why such a card is not approved.
func waitsText(action int, address string) string {
	return fmt.Sprintf("The impact of action %d is not worked out yet: that would contact %s, which is not set up in 221B. Someone who may approve this change can have it worked out; nobody can approve it before", action, address)
}

// unread notes on a plan why its action could not be read.
func (p *Plan) unread(err error) {
	p.Fingerprint, p.Unread = "", clean(err.Error(), MaxText)
	var e apps.Elsewhere
	if errors.As(err, &e) {
		p.Impact, p.Unread = nil, clean(waitsFor+e.Address+waitsRest, MaxText)
	}
}

// Asked says who asks for what an Executor's Describe reads of an agent's
// own card (one with no requester), and so what it may contact.
type Asked int

const (
	// AskedByNobody is the agent itself, a standing approval, or someone
	// who may not approve the card: nothing that is not set up in 221B is
	// contacted.
	AskedByNobody Asked = iota
	// AskedByApprover is someone who may approve it, whose card's impact
	// is worked out.
	AskedByApprover
	// AskedToWorkOut is someone who may approve it and asks for its
	// impact: Describe works it out or fails.
	AskedToWorkOut
)

type askedKey struct{}

func withAsked(ctx context.Context, a Asked) context.Context {
	return context.WithValue(ctx, askedKey{}, a)
}

// AskedFrom is who asks, as Describe is told it.
func AskedFrom(ctx context.Context) Asked {
	a, _ := ctx.Value(askedKey{}).(Asked)
	return a
}

// WorkOut works out the impact of the actions that wait for it, for
// someone who may approve the card: what they would contact is contacted
// now. An action whose impact still cannot be worked out waits on.
func (s *Store) WorkOut(ctx context.Context, id string, by Approver) (Card, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return c, err
	}
	if c.State != Queued {
		return c, fmt.Errorf("%w: %s", ErrState, DecidedText(c))
	}
	if !s.now().Before(c.Expires) {
		return c, fmt.Errorf("%w: it expired", ErrState)
	}
	if _, err := s.may(c, by, ""); err != nil {
		return c, err
	}
	if _, _, ok := c.Waits(); !ok {
		return c, fmt.Errorf("%w: its impact is worked out already", ErrState)
	}
	found := map[int]Plan{}
	var asked []string
	var failed error
	for i, a := range c.Actions {
		if i >= len(c.Plans) {
			break
		}
		address, ok := c.Plans[i].Waits()
		if !ok {
			continue
		}
		e := s.executor(a.Kind)
		if e == nil {
			failed = fmt.Errorf("%w: Watson does not run %q on this console", ErrStale, a.Kind)
			break
		}
		asked = append(asked, address)
		dctx, cancel := context.WithTimeout(withRequester(withAsked(ctx, AskedToWorkOut), c.Requester), time.Minute)
		pl, err := e.Describe(dctx, c.Cluster, a)
		cancel()
		if err == nil && pl.Fingerprint == "" {
			err = errors.New("nothing was read")
		}
		if err != nil {
			failed = fmt.Errorf("%w: the impact of action %d could not be worked out: %s", ErrStale, i+1, clean(err.Error(), MaxText))
			break
		}
		if pl.Summary == "" {
			pl.Summary = a.Kind
		}
		found[i] = validPlan(pl)
	}
	places := strings.Join(slices.Compact(asked), ", ")
	if len(found) > 0 {
		c, err = s.edit(ctx, id, func(x *Card) error {
			if x.State != Queued {
				return fmt.Errorf("%w: %s", ErrState, DecidedText(*x))
			}
			worked := false
			for i, pl := range found {
				// Someone else's, worked out meanwhile, stays.
				if _, ok := x.Plans[i].Waits(); ok {
					x.Plans[i], worked = pl, true
				}
			}
			if worked {
				// A check from before says the impact is missing.
				x.Recheck = nil
				addEvent(x, s.now(), "its impact was worked out, which contacted "+places, by.Name, ActorOf(by.Person))
			}
			return nil
		})
		if err != nil {
			return c, err
		}
	}
	outcome, detail := audit.OutcomeOK, "worked out, which contacted "+places
	if failed != nil {
		outcome, detail = audit.OutcomeFailed, failed.Error()+"; contacted "+places
	}
	s.record(audit.ActionCardImpact, c, by.Person, outcome, detail)
	if len(found) > 0 {
		s.changed(c)
	}
	return c, failed
}
