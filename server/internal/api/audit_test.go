package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
)

// The Audit log page (asked October 30, 2026): the kept events, newest
// first, searched by words, narrowed by action, for a SuperAdmin alone.
func TestTheAuditLogPageListsAndFilters(t *testing.T) {
	st := &audit.MemoryStore{}
	var log *audit.Log
	srv, c, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Audit.SetStore(st)
		log = o.Audit
	})
	log.Record(audit.Event{Action: audit.ActionSettings, Who: audit.Who{Email: "ops@corp.example"}, Target: "settings", Detail: "refresh 9s"})
	log.Record(audit.Event{Action: audit.ActionClusterAdd, Who: audit.Who{Email: "ops@corp.example"}, Target: "staging", Outcome: audit.OutcomeFailed})
	read := func(query string) auditPage {
		resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/admin/audit"+query, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s %s", query, resp.Status, body)
		}
		var p auditPage
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := read("")
	if !p.Stored || p.Total != 2 || len(p.Events) != 2 || p.Events[0].Action != audit.ActionClusterAdd || len(p.Actions) != 2 {
		t.Fatalf("the page: %+v", p)
	}
	if p := read("?q=refresh+9s"); len(p.Events) != 1 || p.Events[0].Detail != "refresh 9s" {
		t.Fatalf("searching: %+v", p.Events)
	}
	if p := read("?q=nothing+like+it"); len(p.Events) != 0 || p.Total != 0 || p.Kept != 2 {
		t.Fatalf("a search with no match: %+v", p)
	}
	if p := read("?action=cluster"); len(p.Events) != 1 || p.Events[0].Target != "staging" {
		t.Fatalf("by action: %+v", p.Events)
	}
	if p := read("?outcome=failed&limit=1"); len(p.Events) != 1 || p.Events[0].Outcome != audit.OutcomeFailed {
		t.Fatalf("by outcome: %+v", p.Events)
	}
	v := signIn(t, srv, "viewer@corp.example")
	if resp, _ := send(t, v, http.MethodGet, srv.URL+"/api/v1/admin/audit", ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer read the audit log: %s", resp.Status)
	}
}

// owner-4: the audit log is paged on the server. ?limit=&offset= give a
// page of the events the filters keep, newest first in one order, and
// total counts them all, so a pager can reach every kept event (the page
// showed the newest 500 of the 2,000 kept). A client that sends no offset
// reads the newest, as before.
func TestTheAuditLogIsPagedOnTheServer(t *testing.T) {
	st := &audit.MemoryStore{}
	var log *audit.Log
	srv, c, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Audit.SetStore(st)
		log = o.Audit
	})
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	for i := range 7 {
		outcome := audit.OutcomeOK
		if i%2 == 1 {
			outcome = audit.OutcomeFailed
		}
		log.Record(audit.Event{Time: at.Add(time.Duration(i) * time.Minute), Action: audit.ActionSettings, Target: fmt.Sprintf("t%d", i), Outcome: outcome})
	}
	read := func(query string) auditPage {
		resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/admin/audit"+query, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s %s", query, resp.Status, body)
		}
		var p auditPage
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	targets := func(p auditPage) string {
		var out []string
		for _, e := range p.Events {
			out = append(out, e.Target)
		}
		return strings.Join(out, ",")
	}
	var pages []string
	for _, off := range []int{0, 3, 6} {
		p := read(fmt.Sprintf("?limit=3&offset=%d", off))
		if p.Total != 7 || p.Kept != 7 {
			t.Fatalf("offset %d: total %d, kept %d", off, p.Total, p.Kept)
		}
		pages = append(pages, targets(p))
	}
	if got := strings.Join(pages, "|"); got != "t6,t5,t4|t3,t2,t1|t0" {
		t.Fatalf("the pages: %s", got)
	}
	// The filters run before the page: total counts what they keep.
	if p := read("?outcome=failed&limit=2&offset=2"); p.Total != 3 || p.Kept != 7 || targets(p) != "t1" {
		t.Fatalf("failed, second page: total %d, %s", p.Total, targets(p))
	}
	// Past the end: no events, an empty list.
	if resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/admin/audit?offset=50", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"events":[]`) || !strings.Contains(body, `"total":7`) {
		t.Fatalf("past the end: %s %s", resp.Status, body)
	}
	// An old client: no offset, its limit.
	if p := read("?limit=2"); targets(p) != "t6,t5" || p.Total != 7 {
		t.Fatalf("an old client: %s", targets(p))
	}
	// A bad offset reads from the first event.
	if p := read("?limit=1&offset=-4"); targets(p) != "t6" {
		t.Fatalf("a bad offset: %s", targets(p))
	}
}
