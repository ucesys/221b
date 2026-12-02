package knowledge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// decided is a proposer whose cards' decisions are given back, as the
// cards store keeps them; err fails the read.
type decided struct {
	MemoryProposer
	list []DriftDecision
	err  error
}

func (d *decided) DriftDecisions(context.Context) ([]DriftDecision, error) { return d.list, d.err }

// driftCase is one console comparing one document's db-3 with its own.
type driftCase struct {
	*fixture
	props *decided
	set   *Settings
}

func newDriftCase(t *testing.T, book driftBook) *driftCase {
	t.Helper()
	f := newFixture(t)
	f.space(t, map[string]string{"Server inventory": "<p>hosts</p>"})
	c := &driftCase{fixture: f, props: &decided{}}
	f.s.o.Proposer = c.props
	if book != nil {
		f.s.drifts = book
	}
	c.document(t, "10.0.0.3")
	c.seen("10.0.9.9")
	return c
}

// document has the document give db-3 an address; none lists no db-3.
func (c *driftCase) document(t *testing.T, address string) {
	t.Helper()
	hosts := []HostFact{{Name: "other", Address: "10.0.0.8"}}
	if address != "" {
		hosts = append(hosts, HostFact{Name: "db-3", Address: address})
	}
	m := newManifest()
	m.Items["infra:1"] = &ItemState{Source: "infra", ID: "1", Title: "Server inventory", Version: fmt.Sprint(len(c.props.Proposals())), Hosts: hosts}
	c.store.Put(ManifestPath, m.encode())
	if err := c.s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
}

// seen has the console reach db-3 at an address.
func (c *driftCase) seen(address string) {
	c.console.hosts = []ConsoleHost{
		{Cluster: "local", Name: "db-3", Address: address, Kind: "host", Answering: true},
		{Cluster: "local", Name: "other", Address: "10.0.0.8", Kind: "host", Answering: true},
	}
	if address == "" {
		c.console.hosts = c.console.hosts[1:]
	}
}

// check runs a drift check an hour later, and says whether it proposed db-3's
// address.
func (c *driftCase) check(t *testing.T) (bool, DriftResult) {
	t.Helper()
	c.clock.add(time.Hour)
	was := len(c.props.Proposals())
	res, err := c.s.Drift(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return len(c.props.Proposals()) > was, res
}

// decide decides the last card, in the cards alone or through the hook
// too, a minute after the last check.
func (c *driftCase) decide(t *testing.T, verdict string, hook bool) {
	t.Helper()
	c.clock.add(time.Minute)
	all := c.props.Proposals()
	d := DriftDecision{Args: all[len(all)-1].Actions[0].Args, Card: "PC-12", Verdict: verdict, At: c.clock.now()}
	if hook {
		if err := c.s.DriftDecided(ctx, d); err != nil {
			t.Fatal(err)
		}
		return
	}
	c.props.list = append(c.props.list, d)
}

// owner-36: an approved or rejected difference is not proposed again
// while it stays as it was, and the run's report says it was left out,
// why and when, whether the decision was kept as it was made or is read
// from the card. In the database, another console (a restart, a change of
// leader) keeps to it, and so it does once the card is gone.
func TestADecidedDifferenceStaysQuiet(t *testing.T) {
	for _, verdict := range []string{DriftApproved, DriftRejected} {
		for _, hook := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, hook %v", verdict, hook), func(t *testing.T) {
				d := dbtest.Open(t)
				c := newDriftCase(t, pgDrifts{d})
				if proposed, _ := c.check(t); !proposed {
					t.Fatal("the first check proposed nothing")
				}
				if proposed, _ := c.check(t); !proposed {
					t.Fatal("undecided, it is proposed again, for its card to wait on")
				}
				c.decide(t, verdict, hook)
				proposed, res := c.check(t)
				want := "db-3: the document's address differs: " + verdict + " on 2026-11-05 (PC-12), and nothing about it has changed since"
				if proposed || !slices.Equal(res.NotProposed, []string{want}) || len(res.Differences) != 0 || !strings.Contains(res.Text, "Not proposed:\n- "+want) {
					t.Fatalf("decided: proposed %v, %+v", proposed, res)
				}
				// The same from another document, newer and titled otherwise.
				m := newManifest()
				m.Items["infra:2"] = &ItemState{Source: "infra", ID: "2", Title: "Hosts", Version: "9", Hosts: []HostFact{{Name: "DB-3", Address: "10.0.0.3"}, {Name: "other", Address: "10.0.0.8"}}}
				c.store.Put(ManifestPath, m.encode())
				if err := c.s.Refresh(ctx); err != nil {
					t.Fatal(err)
				}
				if proposed, _ := c.check(t); proposed {
					t.Fatal("the same difference in another document was proposed")
				}
				// Another console, the cards gone.
				other := newDriftCase(t, pgDrifts{d})
				other.clock.add(48 * time.Hour)
				if proposed, res := other.check(t); proposed || !slices.Equal(res.NotProposed, []string{want}) {
					t.Fatalf("another console: proposed %v, %+v", proposed, res)
				}
			})
		}
	}
}

// owner-36: it is proposed again once the document's value or the
// console's changes, also back to the one decided, or once it was gone
// and came back; the decision made before is not counted then, though
// its card is still kept.
func TestADecidedDifferenceComesBackWhenItChanges(t *testing.T) {
	books := map[string]func(t *testing.T) driftBook{
		"memory":   func(*testing.T) driftBook { return nil },
		"database": func(t *testing.T) driftBook { return pgDrifts{dbtest.Open(t)} },
	}
	for _, x := range []struct {
		name         string
		change, back func(t *testing.T, c *driftCase)
		// proposed is whether the change itself is a difference to propose.
		proposed bool
	}{
		{"the document's value", func(t *testing.T, c *driftCase) { c.document(t, "10.0.0.4") }, func(t *testing.T, c *driftCase) { c.document(t, "10.0.0.3") }, true},
		{"the console's value", func(t *testing.T, c *driftCase) { c.seen("10.0.9.10") }, func(t *testing.T, c *driftCase) { c.seen("10.0.9.9") }, true},
		{"corrected, then wrong again", func(t *testing.T, c *driftCase) { c.seen("10.0.0.3") }, func(t *testing.T, c *driftCase) { c.seen("10.0.9.9") }, false},
		{"gone from the document", func(t *testing.T, c *driftCase) { c.document(t, "") }, func(t *testing.T, c *driftCase) { c.document(t, "10.0.0.3") }, false},
		{"gone from the console", func(_ *testing.T, c *driftCase) { c.seen("") }, func(_ *testing.T, c *driftCase) { c.seen("10.0.9.9") }, false},
	} {
		for kind, book := range books {
			t.Run(x.name+", "+kind, func(t *testing.T) {
				c := newDriftCase(t, book(t))
				c.check(t)
				c.decide(t, DriftRejected, false)
				if proposed, _ := c.check(t); proposed {
					t.Fatal("decided, it was proposed again")
				}
				x.change(t, c)
				addresses := func() (n int) {
					for _, p := range c.props.Proposals() {
						if strings.HasPrefix(p.DedupKey, "drift:address:") {
							n++
						}
					}
					return n
				}
				was := addresses()
				c.check(t)
				if got := addresses() > was; got != x.proposed {
					t.Fatalf("changed: proposed %v, want %v", got, x.proposed)
				}
				x.back(t, c)
				was = addresses()
				c.check(t)
				if addresses() != was+1 {
					t.Fatal("back, it stayed quiet on the decision of before")
				}
			})
		}
	}
}

// owner-36: no decision is no reason to be quiet: a card that expired or
// waits is none, and neither is one decided before the difference was
// found (a console upgraded, or a difference back).
func TestAnUndecidedDifferenceIsProposed(t *testing.T) {
	c := newDriftCase(t, pgDrifts{dbtest.Open(t)})
	c.props.list = []DriftDecision{{Args: map[string]any{"name": "db-3", "cluster": "local", "field": "address", "document": "10.0.0.3", "console": "10.0.9.9"}, Card: "PC-2", Verdict: DriftApproved, At: c.clock.now()}}
	for range 3 {
		if proposed, _ := c.check(t); !proposed {
			t.Fatal("an undecided difference was not proposed")
		}
		c.clock.add(25 * time.Hour)
	}
	// One that waits from before it went away and came back, decided after
	// it came back, counts.
	c.seen("10.0.0.3")
	c.check(t)
	c.seen("10.0.9.9")
	c.check(t)
	c.decide(t, DriftRejected, false)
	if proposed, _ := c.check(t); proposed {
		t.Fatal("decided since it came back, it was proposed")
	}
}

// owner-36: a check that could not see a difference does not take it for
// gone: its source off, the wiki not read yet, the cluster's nodes not
// read yet. It stays decided. Known issues and exceptions work as before,
// and are said first.
func TestADifferenceACheckCannotSeeStaysDecided(t *testing.T) {
	for _, x := range []struct {
		name       string
		hide, show func(t *testing.T, c *driftCase)
	}{
		{"its source off", func(t *testing.T, c *driftCase) { c.sourceOff(t, true) }, func(t *testing.T, c *driftCase) { c.sourceOff(t, false) }},
		{"the wiki not read yet", func(_ *testing.T, c *driftCase) {
			c.s.mu.Lock()
			c.s.fromStore, c.s.manifest = false, newManifest()
			c.s.mu.Unlock()
		}, func(t *testing.T, c *driftCase) { c.document(t, "10.0.0.3") }},
		{"its nodes not read yet", func(_ *testing.T, c *driftCase) {
			c.console.hosts = []ConsoleHost{{Cluster: "local", Name: "other", Address: "10.0.0.8", Kind: "host", Answering: true}}
		}, func(_ *testing.T, c *driftCase) { c.node() }},
		{"an exception covers it", func(_ *testing.T, c *driftCase) {
			c.s.SetCovers(&fakeCovers{exceptions: map[string]string{"local|Node/db-3|" + RuleAddressDiffers: "EX-4"}})
		}, func(_ *testing.T, c *driftCase) { c.s.SetCovers(nil) }},
	} {
		t.Run(x.name, func(t *testing.T) {
			c := newDriftCase(t, pgDrifts{dbtest.Open(t)})
			c.node()
			c.check(t)
			c.decide(t, DriftApproved, true)
			x.hide(t, c)
			_, res := c.check(t)
			if len(res.Differences) != 0 {
				t.Fatalf("hidden: %+v", res)
			}
			if strings.HasPrefix(x.name, "an exception") && !slices.Equal(res.NotProposed, []string{"db-3: the document's address differs: accepted as-is by EX-4"}) {
				t.Fatalf("an exception is said first: %+v", res.NotProposed)
			}
			x.show(t, c)
			if proposed, res := c.check(t); proposed || len(res.NotProposed) != 1 || !strings.Contains(res.NotProposed[0], "approved on 2026-11-05 (PC-12)") {
				t.Fatalf("back in sight: proposed %v, %+v", proposed, res)
			}
		})
	}
}

// node makes db-3 a node of the cluster, at another address than the
// document's.
func (c *driftCase) node() {
	c.console.hosts = []ConsoleHost{
		{Cluster: "local", Name: "db-3", Address: "10.0.9.9", Kind: "node", Answering: true},
		{Cluster: "local", Name: "other", Address: "10.0.0.8", Kind: "host", Answering: true},
	}
}

func (c *driftCase) sourceOff(t *testing.T, off bool) {
	t.Helper()
	if _, err := c.s.editSettings(ctx, func(set *Settings) error {
		for i := range set.Sources {
			if set.Sources[i].ID == "infra" {
				set.Sources[i].Off = off
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// owner-36: a check that cannot read what was decided proposes nothing.
func TestADriftCheckThatCannotReadTheDecisionsProposesNothing(t *testing.T) {
	c := newDriftCase(t, nil)
	c.props.err = errors.New("the database is away")
	if _, err := c.s.Drift(ctx); err == nil || len(c.props.Proposals()) != 0 {
		t.Fatalf("%v, %d proposed", err, len(c.props.Proposals()))
	}
}
