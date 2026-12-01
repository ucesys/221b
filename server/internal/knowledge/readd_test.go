package knowledge

import (
	"testing"
	"time"
)

// A source added under the id of one that was removed is another source:
// all of it is read, whatever was read of the one before, also by a sync
// of the changes alone, and what was kept of that one is not searched
// until it is (check-17).
func TestASourceAddedAgainIsReadAsNew(t *testing.T) {
	f := newFixture(t)
	f.space(t, map[string]string{"Shop": "<p>The shop runs on web and db.</p>", "Guide": "<h2>Alpha</h2><p>" + prose("alpha", 25<<10) + "</p><h2>Beta</h2><p>" + prose("beta", 25<<10) + "</p>"})
	first, err := f.s.Sync(ctx, true)
	if err != nil || first.Read < 2 {
		t.Fatalf("the first sync: %+v %v", first, err)
	}
	given := len(f.model.calls())
	f.clock.add(time.Hour)
	if again, err := f.s.Sync(ctx, true); err != nil || again.Read != 0 || len(f.model.calls()) != given {
		t.Fatalf("unchanged: %+v %v", again, err)
	}

	tok := "read-token-123456"
	add := func() {
		t.Helper()
		if err := f.s.RemoveSource(ctx, admin, "infra"); err != nil {
			t.Fatal(err)
		}
		f.clock.add(time.Hour)
		if _, err := f.s.SaveSource(ctx, admin, Source{ID: "infra", Name: "Infra", Kind: SourceConfluence, BaseURL: f.conf.URL, Flavor: "datacenter", Space: "INFRA"}, &tok, true); err != nil {
			t.Fatal(err)
		}
	}
	excerpts := func() int {
		t.Helper()
		files, err := f.store.Pull(ctx)
		if err != nil {
			t.Fatal(err)
		}
		set, err := f.s.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		bySource := map[string]Source{}
		for _, x := range set.Sources {
			bySource[x.ID] = x
		}
		n := 0
		for _, d := range docsOf(files, parseManifest(files[ManifestPath].Body), bySource) {
			if d.kind == "excerpt" && d.source == "infra" {
				n++
			}
		}
		return n
	}
	kept := excerpts()
	for _, full := range []bool{true, false} {
		add()
		if n := excerpts(); n != 0 {
			t.Errorf("before it is read, %d excerpts of the one before are searched", n)
		}
		if st, err := f.s.Status(ctx); err != nil || !st.Sources["infra"].LastRead.IsZero() || st.Last == nil {
			t.Errorf("before it is read: %+v %v", st.Sources["infra"], err)
		}
		f.clock.add(time.Minute)
		given := len(f.model.calls())
		res, err := f.s.Sync(ctx, full)
		if err != nil || res.Read != first.Read || len(f.model.calls()) == given {
			t.Errorf("added again, full %v: %d items read, want %d, %d requests to Mycroft, %v", full, res.Read, first.Read, len(f.model.calls())-given, err)
		}
		if n := excerpts(); n != kept || kept == 0 {
			t.Errorf("once it is read, %d excerpts are searched, want %d", n, kept)
		}
		if st, _ := f.s.Status(ctx); st.Sources["infra"].LastFull.IsZero() {
			t.Error("its first read was not a full one")
		}
		// And then only what changes.
		f.clock.add(time.Hour)
		if again, err := f.s.Sync(ctx, true); err != nil || again.Read != 0 {
			t.Errorf("unchanged since: %d read, %v", again.Read, err)
		}
	}

	// Changed or switched off and on, it is the same source.
	set, _ := f.s.Settings(ctx)
	x, _ := set.source("infra")
	x.Name = "Infra again"
	if _, err := f.s.SaveSource(ctx, admin, x, nil, false); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{false, true} {
		if err := f.s.SetSourceOn(ctx, admin, "infra", on); err != nil {
			t.Fatal(err)
		}
	}
	f.clock.add(time.Hour)
	if res, err := f.s.Sync(ctx, true); err != nil || res.Read != 0 || excerpts() != kept {
		t.Errorf("the same source: %d read, %d excerpts, %v", res.Read, excerpts(), err)
	}
}
