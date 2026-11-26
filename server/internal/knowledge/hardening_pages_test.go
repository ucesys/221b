package knowledge

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
)

// holdOn has the fixture's Mycroft wait, on a request that holds a
// text, until release is closed; started is closed when it begins.
func holdOn(f *fixture, text string) (started, release chan struct{}) {
	started, release = make(chan struct{}), make(chan struct{})
	plain := &model{}
	var once bool
	f.model.mu.Lock()
	f.model.reply = func(t string) string {
		if strings.Contains(t, text) && !once {
			once = true
			close(started)
			<-release
		}
		out, _ := plain.CompleteAs(ctx, MycroftID, audit.Who{}, "", "", syncPrompt, t)
		return out
	}
	f.model.mu.Unlock()
	return started, release
}

func wait(t *testing.T, c chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not happen", what)
	}
}

// knowledge#1: a SuperAdmin's removal and trust change made while Mycroft
// drafts a page asked for stay: the page request's manifest keeps them,
// and adds only the pages it drafted.
func TestAPageRequestKeepsWhatChangedWhileItDrafted(t *testing.T) {
	f := newFixture(t)
	for _, d := range []struct{ name, text string }{
		{"target.md", "# Target\n\nHow the shop's queue drains."},
		{"vendor.md", "# Vendor\n\nThe vendor's appliance, restarted twice."},
		{"plan.md", "# Plan\n\nThe migration plan of the shop."},
	} {
		if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: d.name, Data: []byte(d.text)}); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
	}
	started, release := holdOn(f, "added:target.md")
	done := make(chan PageRequestResult, 1)
	go func() {
		out, err := f.s.WritePage(ctx, admin, AddedSourceID, "target.md")
		if err != nil {
			t.Error(err)
		}
		done <- out
	}()
	wait(t, started, "the page request's draft")
	if _, err := f.s.RemoveUpload(ctx, admin, AddedSourceID, "vendor.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetDocumentTrust(ctx, admin, AddedSourceID, "plan.md", TrustLow); err != nil {
		t.Fatal(err)
	}
	close(release)
	var out PageRequestResult
	select {
	case out = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the page request did not end")
	}
	if out.Pages != 1 {
		t.Fatalf("the page request: %+v", out)
	}
	f.s.mu.RLock()
	defer f.s.mu.RUnlock()
	m := f.s.manifest
	if st := m.Items[itemKey(AddedSourceID, "vendor.md")]; st == nil || !st.Gone {
		t.Fatalf("the removed document is back: %+v", st)
	}
	if st := m.Items[itemKey(AddedSourceID, "plan.md")]; st == nil || st.Trust != TrustLow {
		t.Fatalf("the trust set while Mycroft drafted is undone: %+v", st)
	}
	if st := m.Items[itemKey(AddedSourceID, "target.md")]; st == nil || len(st.Pages) != 1 {
		t.Fatalf("the page drafted is not recorded: %+v", st)
	}
}

// ctxModel is the fixture's Mycroft answering as a provider's stream does:
// a request whose context ends fails.
type ctxModel struct{ *model }

func (m ctxModel) CompleteMeasured(ctx context.Context, agent string, who audit.Who, cluster, label, system, text string) (Completion, error) {
	c, err := m.model.CompleteMeasured(ctx, agent, who, cluster, label, system, text)
	if ctx.Err() != nil {
		return Completion{Model: c.Model, In: c.In, CostUSD: c.CostUSD}, ctx.Err()
	}
	return c, err
}

// knowledge#11: a page request goes on when the browser or a proxy goes
// away (its request's context ends): the tokens spent are not lost, and
// its run waits for review.
func TestAPageRequestOutlivesItsRequest(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: []byte("# Guide\n\nHow the shop's queue drains.")}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	f.s.o.Model = ctxModel{f.model}
	waiting, _ := f.s.Waiting(ctx, admin)
	started, release := holdOn(f, "added:guide.md")
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan PageRequestResult, 1)
	go func() {
		out, _ := f.s.WritePage(rctx, admin, AddedSourceID, "guide.md")
		done <- out
	}()
	wait(t, started, "the page request's draft")
	cancel()
	close(release)
	var out PageRequestResult
	select {
	case out = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the page request did not end")
	}
	if out.Pages != 1 || out.Run == "" {
		t.Fatalf("a page request whose browser went away: %+v", out)
	}
	if n, _ := f.s.Waiting(ctx, admin); n != waiting+1 {
		t.Fatalf("%d runs wait for review, %d before", n, waiting)
	}
}

var shownPage = regexp.MustCompile(`(?s)<page path="pages/runbook/backups\.md" title="[^"]*">\n(.*?)\n</page>`)

// knowledge#9: a page Mycroft drafts from a long document's sections,
// which go in several requests, keeps what every request added: each
// later one is shown the page as this run proposed it, not as published.
func TestAPageFromALongDocumentKeepsEveryBatch(t *testing.T) {
	f := newFixture(t)
	f.model.mu.Lock()
	f.model.reply = func(text string) string {
		body := ""
		if m := shownPage.FindStringSubmatch(text); m != nil {
			body = m[1]
		}
		var keys []string
		for _, m := range sourceTag.FindAllStringSubmatch(text, -1) {
			keys = append(keys, m[1])
			body += "\n- what " + m[1] + " says"
		}
		b, _ := json.Marshal(map[string]any{"pages": []map[string]any{{"path": "pages/runbook/backups.md", "title": "Backups", "sources": keys, "body": strings.TrimSpace(body)}}})
		return string(b)
	}
	f.model.mu.Unlock()
	long := "# Runbook\n\n## Schedule\n\n" + prose("schedule", 20<<10) + "## Copies\n\n" + prose("copies", 20<<10) + "## Retention\n\n" + prose("retention", 20<<10)
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "backups.md", Data: []byte(long)}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	if n := len(f.model.calls()); n < 3 {
		t.Fatalf("the sections went in %d requests", n)
	}
	runs, _ := f.s.Runs(ctx, false)
	if len(runs) != 1 || len(runs[0].Pages) != 1 {
		t.Fatalf("the run: %+v", runs)
	}
	diff := runs[0].Pages[0].Diff
	for _, sec := range []string{"schedule", "copies", "retention"} {
		if !strings.Contains(diff, "#runbook/"+sec+" says") {
			t.Fatalf("the page lost what the %s section's request drafted:\n%s", sec, diff)
		}
	}
}

// knowledge#8: the pages Mycroft wrote from an item keep following it
// when its source's or document's trust is no longer high (web sites and
// buckets are normal since 0.14.0): a change of the item is given to
// Mycroft for those pages, whatever its trust.
func TestPagesFollowTheirItemWhateverItsTrust(t *testing.T) {
	f := newFixture(t)
	add := func(text string) {
		t.Helper()
		if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "etcd.md", Data: []byte(text)}); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
	}
	add("# Etcd restore\n\nRestore etcd from the snapshot of the night.")
	if it := uploadOf(t, f, "etcd.md"); len(it.Pages) != 1 {
		t.Fatalf("the page drafted: %+v", it)
	}
	if _, err := f.s.SetDocumentTrust(ctx, admin, AddedSourceID, "etcd.md", TrustNormal); err != nil {
		t.Fatal(err)
	}
	before := len(f.model.calls())
	add("# Etcd restore\n\nRestore etcd from the snapshot of the hour, then check the members.")
	calls := f.model.calls()
	if len(calls) != before+1 || !strings.Contains(calls[len(calls)-1], "snapshot of the hour") {
		t.Fatalf("the change of an item a page draws on did not reach Mycroft: %d calls, %d before", len(calls), before)
	}
}

// hostsOnly answers as Mycroft listing a source's hosts and writing no
// page.
func hostsOnly(text string) string {
	type host struct{ Name, Address, Source string }
	var out struct {
		Pages []any  `json:"pages"`
		Hosts []host `json:"hosts"`
	}
	out.Pages = []any{}
	parts := strings.Split(text, "<source ")
	for i, m := range sourceTag.FindAllStringSubmatch(text, -1) {
		for _, h := range hostRow.FindAllStringSubmatch(parts[i+1], -1) {
			out.Hosts = append(out.Hosts, host{Name: h[1], Address: h[2], Source: m[1]})
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// knowledge#15: an item read without Mycroft (of normal or low trust, no
// page drawing on it) no longer keeps the hosts an older draft learned of
// it: neither the inventory nor the drift check use a host the item no
// longer lists.
func TestAnItemReadWithoutMycroftForgetsItsHosts(t *testing.T) {
	f := newFixture(t)
	f.model.mu.Lock()
	f.model.reply = hostsOnly
	f.model.mu.Unlock()
	add := func(text string) {
		t.Helper()
		if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "hosts.md", Data: []byte(text)}); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
	}
	add("# Hosts\n\nweb-1 | 10.0.0.1\ndb-9 | 10.0.0.9\n")
	hosts := func() []HostFact {
		f.s.mu.RLock()
		defer f.s.mu.RUnlock()
		return f.s.manifest.Items[itemKey(AddedSourceID, "hosts.md")].Hosts
	}
	if len(hosts()) != 2 {
		t.Fatalf("the hosts Mycroft listed: %+v", hosts())
	}
	proposed := len(f.props.Proposals())
	if _, err := f.s.SetDocumentTrust(ctx, admin, AddedSourceID, "hosts.md", TrustNormal); err != nil {
		t.Fatal(err)
	}
	add("# Hosts\n\nweb-1 | 10.0.0.1\n")
	if h := hosts(); len(h) != 0 {
		t.Fatalf("an item read without Mycroft keeps the hosts of an older draft: %+v", h)
	}
	for _, p := range f.props.Proposals()[proposed:] {
		if b, _ := json.Marshal(p); strings.Contains(string(b), "db-9") {
			t.Fatalf("a host the item no longer lists is proposed: %+v", p)
		}
	}
}

// jobs#1, jobs#2: the Wiki sync jobs and the drift check work without
// Mycroft, and say so to the jobs.
func TestMycroftsJobsWorkWithoutIt(t *testing.T) {
	f := newFixture(t)
	for _, kind := range []string{SourceGit, SourceConfluence, SourceWeb, SourceS3, SourceUpload} {
		if k := f.s.syncKind(Source{ID: "x", Name: "X", Kind: kind}); k.WithoutAgent == "" {
			t.Errorf("a %s source's Wiki sync needs Mycroft to run", kind)
		}
	}
	if JobDrift.WithoutAgent == "" {
		t.Error("the drift check needs Mycroft to run")
	}
}

// pickedModel is the fixture's Mycroft saying the provider and effort it
// answered at, as Auto picked them.
type pickedModel struct{ *model }

func (m pickedModel) CompleteMeasured(ctx context.Context, agent string, who audit.Who, cluster, label, system, text string) (Completion, error) {
	c, err := m.model.CompleteMeasured(ctx, agent, who, cluster, label, system, text)
	c.Provider, c.Effort, c.PickBy, c.PickWhy = "A5000", "medium", "rules", "one request: the defaults"
	return c, err
}

// jobs#12: a Wiki sync run says the provider Mycroft ran on and its
// effort, as a run of Ask's steps does.
func TestAWikiSyncRunSaysItsProviderAndEffort(t *testing.T) {
	f := newFixture(t)
	js := f.withJobs(t, nil, nil)
	f.s.o.Model = pickedModel{f.model}
	if _, err := f.s.Add(ctx, admin, AddInput{Kind: AddDocument, Name: "guide.md", Data: []byte("# Guide\n\nHow the shop's queue drains.")}); err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	js.Wait()
	runs := runsOf(t, js, SyncJobID(AddedSourceID))
	if len(runs) != 1 || runs[0].Provider != "A5000" || runs[0].Effort != "medium" || runs[0].PickBy != "rules" || runs[0].Model != "claude-test" {
		t.Fatalf("the run: %+v", runs)
	}
}

// knowledge-cut-6: a page asked for from a correction note is the
// correction's: Mycroft is told to rewrite the page it corrects.
func TestAPageRequestFromACorrectionKeepsIt(t *testing.T) {
	f := newFixture(t)
	f.model.reply = redraft
	approvedPage(t, f, backupsPath, "Backups", "Backups are kept 30 days on nas-1.")
	res, err := f.s.Outdated(ctx, bob, backupsPath, "Backups are kept 90 days on nas-2 now.")
	if err != nil {
		t.Fatal(err)
	}
	f.s.Wait()
	if _, err := f.s.WritePage(ctx, admin, AddedSourceID, res.Correction.ID); err != nil {
		t.Fatal(err)
	}
	calls := f.model.calls()
	if last := calls[len(calls)-1]; !strings.Contains(last, "Pages you must change") || !strings.Contains(last, `kind="correction"`) {
		t.Fatalf("the page request from a correction: %s", last)
	}
}
