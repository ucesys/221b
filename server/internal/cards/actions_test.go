package cards

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"strings"
	"sync"
	"testing"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/nodessh"
)

type fakeHosts struct {
	mu    sync.Mutex
	hosts []nodessh.Host
	by    []string
}

func (f *fakeHosts) Hosts(_ context.Context, cluster string) ([]nodessh.Host, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []nodessh.Host
	for _, h := range f.hosts {
		if h.Cluster == cluster {
			out = append(out, h)
		}
	}
	return out, nil
}

func (f *fakeHosts) AddHost(_ context.Context, h nodessh.Host, by string) (nodessh.Host, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.hosts {
		if x.Cluster == h.Cluster && x.Name == h.Name {
			return h, fmt.Errorf("%w: %s", nodessh.ErrConflict, h.Name)
		}
	}
	h.State, h.AddedBy = nodessh.HostPending, by
	f.hosts = append(f.hosts, h)
	f.by = append(f.by, by)
	return h, nil
}

func (f *fakeHosts) RemoveHost(_ context.Context, cluster, name string) (nodessh.Host, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, x := range f.hosts {
		if x.Cluster == cluster && x.Name == name {
			f.hosts = append(f.hosts[:i], f.hosts[i+1:]...)
			return x, "sudo sh -c 'remove the console lines'", nil
		}
	}
	return nodessh.Host{}, "", nodessh.ErrNoHost
}

type fakeFleets struct {
	mu   sync.Mutex
	list map[string][]fleets.Fleet
}

func (f *fakeFleets) Fleets(cluster string) []fleets.Fleet {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fleets.Fleet(nil), f.list[cluster]...)
}

func (f *fakeFleets) SetFleets(_ context.Context, cluster string, list []fleets.Fleet) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list[cluster] = list
	return nil
}

type fakeParams struct {
	mu   sync.Mutex
	vars map[string]automation.FleetVariables
}

func (f *fakeParams) Variables(context.Context, string) (map[string]automation.FleetVariables, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.vars), nil
}

func (f *fakeParams) SetVariablesFrom(_ context.Context, _, fleet string, _, next automation.FleetVariables) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vars[fleet] = next
	return nil
}

type console struct {
	hosts  *fakeHosts
	fleets *fakeFleets
	params *fakeParams
}

func withConsole(w *world) console {
	c := console{hosts: &fakeHosts{}, fleets: &fakeFleets{list: map[string][]fleets.Fleet{"dev-1": {{ID: "db", Name: "Databases", Kind: fleets.KindNodes, Nodes: []string{"db-0"}, Labels: []string{}, Taints: []string{}}}}}, params: &fakeParams{vars: map[string]automation.FleetVariables{"db": {Values: map[string]string{"SWAPPINESS": "60"}}}}}
	w.st.RegisterConsole(Console{Hosts: c.hosts, Fleets: c.fleets, Params: c.params, LoginUser: func() string { return "ops" }, Audit: w.st.opts.Audit})
	return c
}

func proposal(actions ...Action) Proposal {
	return Proposal{Agent: "mycroft", Source: Source{Kind: SourceKnowledge, Label: "Confluence: Server inventory, version 12", SetBy: "Sam"}, Cluster: "dev-1", Title: "Inventory from Server inventory", Actions: actions}
}

var admin = Approver{Person: Person{Key: "root", Name: "Root"}, Admin: true}

// Each console action runs as the SuperAdmin who approves it; a card of
// them is a SuperAdmin's to approve, as the records are today.
func TestTheConsoleActions(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	c := withConsole(w)
	// host.add: pending, with no key and no credential.
	id, err := w.st.Propose(ctx, proposal(
		Action{Kind: KindHostAdd, Args: map[string]any{"name": "backup-1", "address": "10.0.0.9", "labels": map[string]any{"role": "backup"}}},
		Action{Kind: KindHostAdd, Args: map[string]any{"name": "backup-2", "address": "10.0.0.10", "port": 2222}},
	))
	if err != nil {
		t.Fatal(err)
	}
	card, _ := w.st.Get(ctx, id)
	if card.Plans[0].Fingerprint != "absent" || !strings.Contains(strings.Join(card.Plans[0].Impact, " "), "pending until a person pairs it") {
		t.Fatalf("plan %+v", card.Plans[0])
	}
	if _, err := w.st.Approve(ctx, id, person("pat"), ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a non-SuperAdmin: %v", err)
	}
	if _, err := w.st.Approve(ctx, id, admin, ""); err != nil {
		t.Fatal(err)
	}
	waitState(t, w.st, id, Applied)
	hosts, _ := c.hosts.Hosts(ctx, "dev-1")
	if len(hosts) != 2 || hosts[0].State != nodessh.HostPending || hosts[0].LoginUser != "ops" || hosts[1].Port != 2222 || !strings.Contains(c.hosts.by[0], "proposed change "+id) {
		t.Fatalf("hosts %+v by %v", hosts, c.hosts.by)
	}
	// A bad host is refused as it is proposed.
	if _, err := w.st.Propose(ctx, proposal(Action{Kind: KindHostAdd, Args: map[string]any{"name": "Bad Name", "address": "10.0.0.1"}})); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a bad name: %v", err)
	}
	// host.label is gone with the hosts' labels (Phase 13): a host is in a
	// fleet by being listed.
	if _, err := w.st.Propose(ctx, proposal(Action{Kind: "host.label", Args: map[string]any{"name": "backup-1", "set": map[string]any{"zone": "a"}}})); err == nil {
		t.Fatal("host.label was accepted")
	}
	// host.remove gives the cleanup command.
	id, _ = w.st.Propose(ctx, proposal(Action{Kind: KindHostRemove, Args: map[string]any{"name": "backup-2"}}))
	_, _ = w.st.Approve(ctx, id, admin, "")
	card = waitState(t, w.st, id, Applied)
	if card.Results[0].Detail == "" {
		t.Fatalf("no cleanup: %+v", card.Results)
	}
	// fleet.create, of labels; then fleet.update of the list one.
	id, err = w.st.Propose(ctx, proposal(Action{Kind: KindFleetCreate, Args: map[string]any{"name": "Backup hosts", "labels": []any{"role=backup"}}}))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.st.Approve(ctx, id, admin, "")
	waitState(t, w.st, id, Applied)
	if got := c.fleets.Fleets("dev-1"); len(got) != 2 || got[1].ID != "backup-hosts" || got[1].Labels[0] != "role=backup" {
		t.Fatalf("fleets %+v", got)
	}
	if _, err := w.st.Propose(ctx, proposal(Action{Kind: KindFleetCreate, Args: map[string]any{"name": "X", "labels": []any{"bad key!=x"}}})); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a bad fleet: %v", err)
	}
	id, _ = w.st.Propose(ctx, proposal(Action{Kind: KindFleetUpdate, Args: map[string]any{"id": "db", "addNodes": []any{"db-1"}, "name": "DB"}}))
	card, _ = w.st.Get(ctx, id)
	if !strings.Contains(strings.Join(card.Plans[0].Impact, "; "), "adds node db-1") {
		t.Fatalf("update impact %q", card.Plans[0].Impact)
	}
	_, _ = w.st.Approve(ctx, id, admin, "")
	waitState(t, w.st, id, Applied)
	if got := c.fleets.Fleets("dev-1"); got[0].Name != "DB" || len(got[0].Nodes) != 2 {
		t.Fatalf("updated %+v", got[0])
	}
	// automation.params: values and a node's, never the ceiling.
	id, err = w.st.Propose(ctx, proposal(Action{Kind: KindAutomationParams, Args: map[string]any{"fleet": "db", "values": map[string]any{"SWAPPINESS": "10"}, "nodes": map[string]any{"db-0": map[string]any{"HUGEPAGES": "512"}}}}))
	if err != nil {
		t.Fatal(err)
	}
	card, _ = w.st.Get(ctx, id)
	if !strings.Contains(strings.Join(card.Plans[0].Impact, "; "), `SWAPPINESS: "60" → "10"`) {
		t.Fatalf("params impact %q", card.Plans[0].Impact)
	}
	_, _ = w.st.Approve(ctx, id, admin, "")
	waitState(t, w.st, id, Applied)
	if v := c.params.vars["db"]; v.Values["SWAPPINESS"] != "10" || v.Nodes["db-0"]["HUGEPAGES"] != "512" {
		t.Fatalf("params %+v", v)
	}
	// Its audit record names a node's changes too (cards-cut-3).
	if log := w.audit.String(); !strings.Contains(log, `parameters set: SWAPPINESS: \"60\" → \"10\", node db-0: sets HUGEPAGES = \"512\"`) {
		t.Fatalf("the automation.params record: %s", log)
	}
	if _, err := w.st.Propose(ctx, proposal(Action{Kind: KindAutomationParams, Args: map[string]any{"fleet": "db", "ceiling": "full"}})); !errors.Is(err, ErrInvalid) {
		t.Fatalf("raising the ceiling: %v", err)
	}
	if log := w.audit.String(); !strings.Contains(log, `"host.add"`) || !strings.Contains(log, `"host.remove"`) || !strings.Contains(log, `"fleets.update"`) || !strings.Contains(log, `"automation.params"`) {
		t.Fatalf("audit: %s", log)
	}
}

// Another console record is added one type at a time, with its own card
// shape.
func TestARecordTypeIsAddedOneByOne(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	p := proposal(Action{Kind: KindRecord, Args: map[string]any{"type": "owner", "service": "shop", "owner": "team-a"}})
	if _, err := w.st.Propose(ctx, p); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown record: %v", err)
	}
	owners := map[string]string{}
	w.st.RegisterRecord(Record{Type: "owner", Label: "Service owner",
		Check: func(args map[string]any) error {
			if args["service"] == nil || args["owner"] == nil {
				return ErrInvalid
			}
			return nil
		},
		Describe: func(_ context.Context, _ string, args map[string]any) (Plan, error) {
			s := args["service"].(string)
			return Plan{Summary: "Owner of " + s, Impact: []string{s + " → " + args["owner"].(string)}, Fingerprint: "was:" + owners[s]}, nil
		},
		Apply: func(_ context.Context, _ Card, args map[string]any, _ Approver) (Result, error) {
			owners[args["service"].(string)] = args["owner"].(string)
			return Result{OK: true, Summary: "owner set"}, nil
		},
	})
	id, err := w.st.Propose(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.Approve(ctx, id, person("pat"), ""); err != nil {
		t.Fatal(err)
	}
	waitState(t, w.st, id, Applied)
	if owners["shop"] != "team-a" {
		t.Fatalf("owners %v", owners)
	}
}

// fakeMembers are the nodes of a cluster with their labels.
type fakeMembers struct {
	mu    sync.Mutex
	nodes []fleets.Node
}

func (f *fakeMembers) Members(_ context.Context, _ string, x fleets.Fleet) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, n := range f.nodes {
		if x.Takes(n) {
			out = append(out, n.Name)
		}
	}
	return out, nil
}

// A new fleet's plan says its members now, the list capped (KN-30); none
// is a warning, which Check again says too when a fleet proposed with
// members has none left. Its members are not what Check again compares:
// the card still holds.
func TestAFleetPlanSaysItsMembersKN30(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	m := &fakeMembers{}
	for _, name := range []string{"rke2cp3", "rke2cp1", "rke2cp2"} {
		m.nodes = append(m.nodes, fleets.Node{Name: name, Labels: map[string]string{"node-role.kubernetes.io/control-plane": "true"}})
	}
	for i := 1; i <= 7; i++ {
		m.nodes = append(m.nodes, fleets.Node{Name: fmt.Sprintf("web-%d", i), Labels: map[string]string{"role": "web"}})
	}
	w.st.RegisterConsole(Console{Fleets: &fakeFleets{list: map[string][]fleets.Fleet{}}, Members: m, Audit: w.st.opts.Audit})
	id, err := w.st.Propose(ctx, proposal(
		Action{Kind: KindFleetCreate, Args: map[string]any{"name": "Masters", "labels": []any{"node-role.kubernetes.io/control-plane=true"}}},
		Action{Kind: KindFleetCreate, Args: map[string]any{"name": "Web", "labels": []any{"role=web"}}},
	))
	if err != nil {
		t.Fatal(err)
	}
	card, _ := w.st.Get(ctx, id)
	if got := strings.Join(card.Plans[0].Impact, " "); !strings.Contains(got, "3 nodes now: rke2cp1, rke2cp2, rke2cp3.") || card.Plans[0].Warning != "" {
		t.Fatalf("the first plan: %+v", card.Plans[0])
	}
	if got := strings.Join(card.Plans[1].Impact, " "); !strings.Contains(got, "7 nodes now: web-1, web-2, web-3, web-4, web-5 +2 more.") {
		t.Fatalf("the second plan: %+v", card.Plans[1])
	}
	// The web nodes lose their label: Check again holds, with a warning.
	m.mu.Lock()
	m.nodes = m.nodes[:3]
	m.mu.Unlock()
	card, err = w.st.Recheck(ctx, id, Approver{Person: Person{Key: "pat", Name: "Pat"}}, true)
	if err != nil || !card.Recheck.OK || len(card.Recheck.Warnings) != 1 || card.Recheck.Warnings[0] != "Action 2 (Create fleet Web): No node or host has its labels now: the fleet would be empty." {
		t.Fatalf("the recheck: %+v %v", card.Recheck, err)
	}
	// A fleet proposed with none says so in its plan.
	id, _ = w.st.Propose(ctx, proposal(Action{Kind: KindFleetCreate, Args: map[string]any{"name": "Burst", "labels": []any{"pool=burst"}}}))
	card, _ = w.st.Get(ctx, id)
	if !strings.Contains(strings.Join(card.Plans[0].Impact, " "), "0 nodes now.") || card.Plans[0].Warning == "" {
		t.Fatalf("an empty fleet's plan: %+v", card.Plans[0])
	}
}

// Mycroft's drift check proposes a record of each difference, its type
// named "record", in the shape knowledge/drift.go sends: each becomes a
// card, which records the difference when approved and changes nothing
// (KN-19, cards#6).
func TestADriftDifferenceBecomesACard(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	for _, args := range []map[string]any{
		{"record": "host", "name": "db-3", "cluster": "local", "field": "address", "document": "10.0.0.7", "console": "10.0.0.8"},
		{"record": "host", "name": "web-1", "cluster": "local", "field": "answering", "document": "listed", "console": "not answering"},
		{"record": "host", "name": "old-2", "cluster": "local", "field": "documented", "document": "not named", "console": "known"},
	} {
		p := Proposal{Agent: "mycroft", Source: Source{Kind: SourceKnowledge, ID: "drift", Label: "Drift check against the console"}, Cluster: "dev-1", Title: args["name"].(string) + " differs",
			Reasoning: "a document and the console differ", Actions: []Action{{Kind: KindRecord, Args: args, Impact: "Records the difference for a person to settle: in the document, or in the console.", Risk: "low"}},
			Condition: Condition{Kind: "none", Args: map[string]any{}}, DedupKey: "drift:" + args["field"].(string) + ":" + args["name"].(string)}
		id, err := w.st.Propose(ctx, p)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		c, _ := w.st.Get(ctx, id)
		if c.Plans[0].Fingerprint == "" || !strings.Contains(c.Plans[0].Summary, args["name"].(string)) {
			t.Fatalf("its plan: %+v", c.Plans[0])
		}
		if _, err := w.st.Approve(ctx, id, person("pat"), ""); err != nil {
			t.Fatal(err)
		}
		if done := waitState(t, w.st, id, Applied); !strings.HasPrefix(done.Results[0].Summary, "recorded") {
			t.Fatalf("its result: %+v", done.Results)
		}
	}
	bad := proposal(Action{Kind: KindRecord, Args: map[string]any{"record": "host", "name": "db-3", "field": "address", "secretly": "x"}})
	if _, err := w.st.Propose(ctx, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an argument it does not take: %v", err)
	}
}

// readByApply is Automation's store that runs on right after a card that
// is applied has read the variables.
type readByApply struct {
	*automation.Store
	on func()
}

func (b *readByApply) Variables(ctx context.Context, cluster string) (map[string]automation.FleetVariables, error) {
	v, err := b.Store.Variables(ctx, cluster)
	if b.on != nil && strings.Contains(string(debug.Stack()), "cards.params.Apply(") {
		on := b.on
		b.on = nil
		on()
	}
	return v, err
}

// A card sets what it changes over the variables as they are then
// (check-14): a value of the fleet, or of another node, saved since the
// card read them stays, and one it would set that moved fails it.
func TestAParametersCardDoesNotUndoWhatWasSavedMeanwhile(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	c := withConsole(w)
	st := automation.NewStore(&kv.Memory{}, nil)
	set := func(fp automation.FleetVariables) {
		t.Helper()
		if err := st.SetVariables(ctx, "dev-1", "db", fp); err != nil {
			t.Fatal(err)
		}
	}
	set(automation.FleetVariables{Values: map[string]string{"SWAPPINESS": "60", "ZONE": "a"}})
	b := &readByApply{Store: st}
	w.st.RegisterConsole(Console{Hosts: c.hosts, Fleets: c.fleets, Params: b, LoginUser: func() string { return "ops" }, Audit: w.st.opts.Audit})
	apply := func(value, want string) {
		t.Helper()
		id, err := w.st.Propose(ctx, proposal(Action{Kind: KindAutomationParams, Args: map[string]any{"fleet": "db", "values": map[string]any{"SWAPPINESS": value}, "nodes": map[string]any{"db-0": map[string]any{"HUGEPAGES": value}}}}))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.st.Approve(ctx, id, admin, ""); err != nil {
			t.Fatal(err)
		}
		waitState(t, w.st, id, want)
		if b.on != nil {
			t.Fatal("the card's read was not held")
		}
	}
	b.on = func() {
		set(automation.FleetVariables{Values: map[string]string{"SWAPPINESS": "60", "ZONE": "b"}, Nodes: map[string]map[string]string{"db-1": {"HUGEPAGES": "7"}}})
	}
	apply("10", Applied)
	vars, err := st.Variables(ctx, "dev-1")
	got := automation.View(vars, "db", []string{"db-0", "db-1"})
	if err != nil || got.Values["SWAPPINESS"] != "10" || got.Values["ZONE"] != "b" || got.Nodes["db-0"]["HUGEPAGES"] != "10" || got.Nodes["db-1"]["HUGEPAGES"] != "7" {
		t.Fatalf("after the card: %+v %v", got, err)
	}
	b.on = func() { set(automation.FleetVariables{Values: map[string]string{"SWAPPINESS": "99", "ZONE": "b"}}) }
	apply("20", Failed)
	if vars, _ := st.Variables(ctx, "dev-1"); vars["db"].Values["SWAPPINESS"] != "99" {
		t.Fatalf("after the refused card: %+v", vars["db"])
	}
}
