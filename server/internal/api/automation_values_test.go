package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/roles"
)

// --- Run values on production, weighed and approved (FU-04, FU-05) ---

// valuesScript reads MODE and ZONE on the cluster; neither is in a
// condition, so only a sensitive mark makes a change need approval.
const valuesScript = "#!/bin/sh\n# 221b:describe x\n# 221b:privilege none\n# 221b:target kubernetes\n# 221b:dry-run yes\n# 221b:k8s get pods\n# 221b:param MODE optional m\n# 221b:param ZONE optional z\nkubectl get pods -A\n"

// valuesSetup is a production cluster where All nodes set MODE, marked
// sensitive, and ZONE and OTHER, which are not.
func valuesSetup(t *testing.T) autoEnv {
	t.Helper()
	e := autoSetup(t, "ops@corp.example", clusters.EnvProduction)
	approved(t, e.store, "reads", valuesScript)
	if err := e.store.SetVariables(context.Background(), clusters.LocalID, allNodes, automation.FleetVariables{Values: map[string]string{"MODE": "keep", "ZONE": "eu", "OTHER": "us"}, Sensitive: []string{"MODE"}}); err != nil {
		t.Fatal(err)
	}
	return e
}

func doAs(t *testing.T, c *http.Client, e autoEnv, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "221b")
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

func runBody(params string) string {
	return `{"script":"reads","fleet":"_cluster","params":` + params + `,"rollout":{"mode":"all"}}`
}

func TestOnProductionValuesThatNeedNoApprovalStartAtOnce(t *testing.T) {
	e := valuesSetup(t)
	// ZONE is not sensitive and no condition reads it; binding it to OTHER
	// is a change, which the rule alone rates passed through. Sherlock did
	// not weigh it (it is off), so on production it waits all the same
	// (the review of November 24, 2026, finding 15).
	code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"ZONE":"var:OTHER"}`))
	if code != http.StatusAccepted || !strings.Contains(body, "Sherlock did not weigh it") {
		t.Fatalf("%d %s", code, body)
	}
	// The same value every node inherits changes nothing.
	if code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"keep"}`)); code != http.StatusOK || !strings.Contains(body, "change nothing a node inherits") {
		t.Fatalf("%d %s", code, body)
	}
	// A dry run is as before: never weighed.
	if code, body := e.do(t, "POST", "/api/v1/automation/runs", `{"script":"reads","fleet":"_cluster","dryRun":true,"params":{"MODE":"wipe"},"rollout":{"mode":"all"}}`); code != http.StatusOK {
		t.Fatalf("a dry run: %d %s", code, body)
	}
}

func TestOnProductionValuesThatNeedApprovalWaitForASecondAdmin(t *testing.T) {
	e := valuesSetup(t)
	// The preview says it would wait, and records nothing.
	code, body := e.do(t, "POST", "/api/v1/automation/runs/weigh", runBody(`{"MODE":"wipe"}`))
	if code != http.StatusOK || !strings.Contains(body, `"needsApproval":true`) || !strings.Contains(body, "MODE is marked sensitive") {
		t.Fatalf("preview: %d %s", code, body)
	}
	if list, _ := e.store.WaitingRuns(context.Background(), ""); len(list) != 0 {
		t.Fatalf("a preview kept %+v", list)
	}
	code, body = e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"wipe"}`))
	if code != http.StatusAccepted || !strings.Contains(body, `"waiting":{"id":1,`) || !strings.Contains(body, `"changed":["MODE"]`) {
		t.Fatalf("%d %s", code, body)
	}
	if runs, _ := e.engine.Runs(context.Background()); len(runs) != 0 {
		t.Fatalf("it started: %+v", runs)
	}
	if !strings.Contains(e.audit.String(), "run request 1 waits for approval") {
		t.Fatal("the request is not in the audit log")
	}
	// It waits on Approvals, for the person to withdraw and for others.
	if _, body := e.do(t, "GET", "/api/v1/admin/approvals", ""); !strings.Contains(body, `"kind":"run","state":"pending"`) || !strings.Contains(body, `"own":true`) {
		t.Fatalf("approvals: %s", body)
	}
	// Whoever asked cannot approve it.
	if code, body := e.do(t, "POST", "/api/v1/automation/waiting-runs/1/approve", ""); code != http.StatusForbidden {
		t.Fatalf("own approval: %d %s", code, body)
	}
	other := signIn(t, e.srv, "ops2@corp.example")
	code, body = doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/1/approve", "")
	if code != http.StatusOK {
		t.Fatalf("approval: %d %s", code, body)
	}
	var ans struct {
		Waiting automation.WaitingRun `json:"waiting"`
		Run     automation.Run        `json:"run"`
	}
	if err := json.Unmarshal([]byte(body), &ans); err != nil {
		t.Fatal(err)
	}
	// It starts as the person who asked, with the values they gave. MODE
	// is sensitive: the request, the run and the node record its digest,
	// the same one, never the value (DB-71).
	if ans.Waiting.State != automation.ChangeApproved || ans.Waiting.Run != ans.Run.ID || ans.Run.By.Name != "Ops" || ans.Run.ValuesApproved == nil || ans.Run.ValuesApproved.By.Name != "Ops Two" ||
		!automation.IsHidden(ans.Run.Overrides["MODE"]) || ans.Run.Overrides["MODE"] != ans.Waiting.Params["MODE"] || ans.Run.Nodes[0].Values["MODE"] != ans.Run.Overrides["MODE"] ||
		strings.Contains(body, "wipe") || !strings.Contains(ans.Run.Basis, "approved by Ops Two (run request 1)") {
		t.Fatalf("%+v", ans)
	}
	if !strings.Contains(e.audit.String(), "run request 1 approved: run 1 started as Ops") {
		t.Fatal("the approval is not in the audit log")
	}
	// Decided, it is not approved again.
	if code, _ := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/1/approve", ""); code != http.StatusBadRequest {
		t.Fatalf("approved twice: %d", code)
	}
}

func TestAWaitingRunIsRejectedWithAReason(t *testing.T) {
	e := valuesSetup(t)
	if code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"wipe"}`)); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, body)
	}
	other := signIn(t, e.srv, "ops2@corp.example")
	if code, _ := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/1/reject", `{"comment":""}`); code != http.StatusBadRequest {
		t.Fatalf("a rejection without a reason: %d", code)
	}
	code, body := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/1/reject", `{"comment":"not this week"}`)
	if code != http.StatusOK || !strings.Contains(body, `"state":"rejected"`) {
		t.Fatalf("%d %s", code, body)
	}
	if runs, _ := e.engine.Runs(context.Background()); len(runs) != 0 {
		t.Fatalf("a rejected run started: %+v", runs)
	}
	if !strings.Contains(e.audit.String(), "run request 1 rejected") {
		t.Fatal("the rejection is not in the audit log")
	}
	if _, body := e.do(t, "GET", "/api/v1/admin/approvals", ""); !strings.Contains(body, `"kind":"run","state":"rejected"`) || !strings.Contains(body, `"comment":"not this week"`) {
		t.Fatalf("approvals: %s", body)
	}
}

func TestAnApprovedRunIsCheckedAgainWhenItStarts(t *testing.T) {
	e := valuesSetup(t)
	if code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"wipe"}`)); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, body)
	}
	// The version is revoked meanwhile: the approval cannot start it, and
	// it keeps waiting.
	if _, err := e.store.Revoke(context.Background(), "reads", 1, automation.Who{Name: "Sam", User: "sam"}); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, e.srv, "ops2@corp.example")
	code, body := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/1/approve", "")
	if code < 400 || !strings.Contains(body, "Run request 1 can't start now, so it still waits") {
		t.Fatalf("%d %s", code, body)
	}
	if list, _ := e.store.WaitingRuns(context.Background(), clusters.LocalID); list[0].State != automation.ChangeWaiting {
		t.Fatalf("%+v", list[0])
	}
}

func TestABindingNoTargetHasIsRefused(t *testing.T) {
	e := valuesSetup(t)
	for _, body := range []string{runBody(`{"ZONE":"var:NOWHERE"}`), `{"script":"reads","fleet":"_cluster","dryRun":true,"params":{"ZONE":"var:NOWHERE"},"rollout":{"mode":"all"}}`} {
		code, answer := e.do(t, "POST", "/api/v1/automation/runs", body)
		if code != http.StatusBadRequest || !strings.Contains(answer, "ZONE is bound to variable NOWHERE, which no node of this run has") {
			t.Fatalf("%d %s", code, answer)
		}
	}
	if code, answer := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"ZONE":"var:lower"}`)); code != http.StatusBadRequest || !strings.Contains(answer, `write \\var:`) {
		t.Fatalf("%d %s", code, answer)
	}
	// The preview says so too, and records nothing.
	if code, answer := e.do(t, "POST", "/api/v1/automation/runs/weigh", runBody(`{"ZONE":"var:NOWHERE"}`)); code != http.StatusOK || !strings.Contains(answer, `"refused":"ZONE is bound`) {
		t.Fatalf("%d %s", code, answer)
	}
}

func TestARequiredParameterBoundToAMissingVariableIsRefused(t *testing.T) {
	e := autoSetup(t, "ops@corp.example", clusters.EnvOther)
	approved(t, e.store, "reads", strings.Replace(valuesScript, "MODE optional", "MODE required", 1))
	code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"var:NOWHERE"}`))
	if code != http.StatusBadRequest || !strings.Contains(body, "which no node of this run has") {
		t.Fatalf("%d %s", code, body)
	}
	// A constant that starts like a binding is the text.
	code, body = e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"\\var:NOWHERE"}`))
	if code != http.StatusOK || !strings.Contains(body, `"MODE":"var:NOWHERE"`) {
		t.Fatalf("%d %s", code, body)
	}
}

// --- Waiting runs expire, and the asker is checked again (FU-05a) ---

// A run request nobody decided within Settings › Watson's wait (an hour
// by default) expires: it cannot be approved, the answer says to ask
// again, Approvals and the run requests list it as expired, and the audit
// log has it. The wait is set from 5 minutes to 7 days, and audited.
func TestAWaitingRunExpires(t *testing.T) {
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	later := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	e := autoSetupClock(t, "ops@corp.example", clusters.EnvProduction, nil, clock)
	approved(t, e.store, "reads", valuesScript)
	if err := e.store.SetVariables(context.Background(), clusters.LocalID, allNodes, automation.FleetVariables{Values: map[string]string{"MODE": "keep"}, Sensitive: []string{"MODE"}}); err != nil {
		t.Fatal(err)
	}
	if code, body := e.do(t, "GET", "/api/v1/watson/config", ""); code != http.StatusOK || !strings.Contains(body, `"waitingRunMinutes":60`) {
		t.Fatalf("the default: %d %s", code, body)
	}
	if code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"wipe"}`)); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, body)
	}
	if list, _ := e.store.WaitingRuns(context.Background(), ""); len(list) != 1 || list[0].Method != "local" {
		t.Fatalf("how the asker signed in is not kept: %+v", list)
	}
	later(61 * time.Minute)
	other := signIn(t, e.srv, "ops2@corp.example")
	code, body := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/1/approve", "")
	if code != http.StatusBadRequest || !strings.Contains(body, "run request 1 expired after 1 hour; ask again") {
		t.Fatalf("approving an expired one: %d %s", code, body)
	}
	if runs, _ := e.engine.Runs(context.Background()); len(runs) != 0 {
		t.Fatalf("an expired run started: %+v", runs)
	}
	if !strings.Contains(e.audit.String(), "run request 1 expired after 1 hour without a decision") {
		t.Fatalf("the expiry is not in the audit log: %s", e.audit.String())
	}
	if _, body := e.do(t, "GET", "/api/v1/admin/approvals", ""); !strings.Contains(body, `"kind":"run","state":"expired"`) {
		t.Fatalf("approvals: %s", body)
	}
	if _, body := e.do(t, "GET", "/api/v1/automation/waiting-runs", ""); !strings.Contains(body, `"state":"expired"`) {
		t.Fatalf("waiting runs: %s", body)
	}
	// The wait is 5 minutes to 7 days.
	for _, m := range []string{"4", "10081"} {
		if code, body := e.do(t, "PUT", "/api/v1/watson/config", `{"twoPerson":false,"waitingRunMinutes":`+m+`}`); code != http.StatusBadRequest {
			t.Fatalf("%s minutes: %d %s", m, code, body)
		}
	}
	if code, body := e.do(t, "PUT", "/api/v1/watson/config", `{"twoPerson":false,"waitingRunMinutes":120}`); code != http.StatusOK || !strings.Contains(body, `"waitingRunMinutes":120`) {
		t.Fatalf("two hours: %d %s", code, body)
	}
	if !strings.Contains(e.audit.String(), "Automation runs waiting for approval expire after 2 hours") {
		t.Fatalf("the change is not in the audit log: %s", e.audit.String())
	}
	if code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"wipe2"}`)); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, body)
	}
	later(90 * time.Minute)
	if code, body := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/2/approve", ""); code != http.StatusOK {
		t.Fatalf("within two hours: %d %s", code, body)
	}
}

// Approving starts the run only while a local account that asked for it
// is still an enabled SuperAdmin.
func TestAnApprovalChecksTheLocalAskerAgain(t *testing.T) {
	e := valuesSetup(t)
	gone := automation.Who{Name: "Gone", User: "gone@corp.example"}
	wr, err := e.store.NewWaitingRun(context.Background(), automation.WaitingRun{Cluster: clusters.LocalID, Script: "reads", Version: 1, Fleet: "_cluster",
		Params: map[string]string{"MODE": "wipe"}, Rollout: automation.Rollout{Mode: "all"}, By: gone, Method: "local"})
	if err != nil {
		t.Fatal(err)
	}
	other := signIn(t, e.srv, "ops2@corp.example")
	code, body := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/"+strconv.Itoa(wr.ID)+"/approve", "")
	if code != http.StatusConflict || !strings.Contains(body, "Gone is no longer an enabled SuperAdmin") {
		t.Fatalf("%d %s", code, body)
	}
	if runs, _ := e.engine.Runs(context.Background()); len(runs) != 0 {
		t.Fatalf("it started: %+v", runs)
	}
	if !strings.Contains(e.audit.String(), "not approved: run request 1 cannot start") {
		t.Fatalf("the refusal is not in the audit log: %s", e.audit.String())
	}
}

// approvalDir is a directory of one person, lena, for the run requests.
type approvalDir struct {
	mu     sync.Mutex
	groups []string
	gone   bool
	down   bool
}

func (d *approvalDir) set(f func(*approvalDir)) { d.mu.Lock(); defer d.mu.Unlock(); f(d) }

func (d *approvalDir) URL() string { return "ldaps://ldap.example:636" }

func (d *approvalDir) Person(context.Context, string) (auth.Person, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.down:
		return auth.Person{}, auth.ErrDirectoryDown
	case d.gone:
		return auth.Person{}, auth.ErrNoPerson
	}
	return auth.Person{Ref: "uid=lena,dc=corp", Username: "lena", Name: "Lena", Groups: slices.Clone(d.groups)}, nil
}

func (d *approvalDir) Authenticate(ctx context.Context, login, _ string) (auth.Person, error) {
	if login != "lena" {
		return auth.Person{}, auth.ErrBadCredentials
	}
	return d.Person(ctx, "")
}

func (d *approvalDir) Groups(ctx context.Context, _ string) ([]string, error) {
	p, err := d.Person(ctx, "")
	return p.Groups, err
}

func (d *approvalDir) Members(context.Context, []string) ([]auth.Person, error) { return nil, nil }

// Approving starts a directory person's run only while the directory still
// has them as a SuperAdmin, and with the groups they have then. While the
// directory does not answer the request waits, and is approved later.
func TestAnApprovalChecksTheDirectoryAskerAgain(t *testing.T) {
	dir := &approvalDir{groups: []string{"platform-admins", "night-shift"}}
	svc, err := auth.New(auth.Config{Mode: auth.ModeLDAP, Directory: dir,
		Lists:  auth.RoleLists{roles.SuperAdmin: {"platform-admins", "night-shift", "day-shift"}},
		Local:  []auth.LocalUser{{Email: "ops2@corp.example", Name: "Ops Two", PasswordHash: testHash(), Roles: []string{"superAdmin"}}},
		Admins: []string{"ops2@corp.example"}, AccessTTL: time.Hour, SessionIdle: 30 * time.Minute, SessionMax: 2 * time.Hour}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := autoSetupWith(t, "lena", clusters.EnvProduction, nil, time.Now, func(o *Options) { o.Auth = svc })
	approved(t, e.store, "reads", valuesScript)
	ctx := context.Background()
	if err := e.store.SetVariables(ctx, clusters.LocalID, allNodes, automation.FleetVariables{Values: map[string]string{"MODE": "keep"}, Sensitive: []string{"MODE"}}); err != nil {
		t.Fatal(err)
	}
	if code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{"MODE":"wipe"}`)); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, body)
	}
	list, _ := e.store.WaitingRuns(ctx, "")
	if len(list) != 1 || list[0].Method != "ldap" || list[0].Ref != "uid=lena,dc=corp" {
		t.Fatalf("who asked is not kept: %+v", list)
	}
	other := signIn(t, e.srv, "ops2@corp.example")
	refused := func(what string, change func(*approvalDir), want string) {
		t.Helper()
		dir.set(change)
		code, body := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/1/approve", "")
		if code != http.StatusConflict || !strings.Contains(body, want) {
			t.Fatalf("%s: %d %s", what, code, body)
		}
		if runs, _ := e.engine.Runs(ctx); len(runs) != 0 {
			t.Fatalf("%s: it started: %+v", what, runs)
		}
	}
	refused("out of the group", func(d *approvalDir) { d.groups = []string{"night"} }, "Lena is no longer an enabled SuperAdmin")
	refused("gone", func(d *approvalDir) { d.gone = true }, "Lena is no longer an enabled SuperAdmin")
	refused("away", func(d *approvalDir) { d.down = true }, "the directory did not answer")
	dir.set(func(d *approvalDir) {
		d.down, d.gone, d.groups = false, false, []string{"platform-admins", "day-shift"}
	})
	list, _ = e.store.WaitingRuns(ctx, "")
	console := &Server{opts: Options{Auth: svc, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	person, why := console.askerStands(ctx, list[0])
	if why != "" || !slices.Contains(person.Groups, "221b-ldap:day-shift") || slices.Contains(person.Groups, "221b-ldap:night-shift") {
		t.Fatalf("the run is not started with the groups of now: %+v %q", person, why)
	}
	// One asked for before the console kept where the directory has them.
	list[0].Ref = ""
	if _, why := console.askerStands(ctx, list[0]); !strings.Contains(why, "ask for the run again") {
		t.Fatalf("a request without it: %q", why)
	}
	if code, body := doAs(t, other, e, "POST", "/api/v1/automation/waiting-runs/1/approve", ""); code != http.StatusOK {
		t.Fatalf("a SuperAdmin again: %d %s", code, body)
	}
}
