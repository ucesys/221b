package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/sim"
)

const (
	waitingValue = "planted-value-1"
	waitingWrong = "planted-value-2"
)

// databaseText is every row of every table, as JSON.
func databaseText(t *testing.T, cfg db.Config) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dsn := fmt.Sprintf("host=%s port=%d user=%s dbname=%s sslmode=disable", cfg.Host, cfg.Port, cfg.User, cfg.Name)
	if cfg.PasswordFile != "" {
		b, _ := os.ReadFile(cfg.PasswordFile)
		dsn += " password=" + strings.TrimSpace(string(b))
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var all strings.Builder
	for name := range tables(t, cfg) {
		var text string
		if err := conn.QueryRow(ctx, `SELECT coalesce(string_agg(row_to_json(x)::text, E'\n'), '') FROM `+pgx.Identifier{name}.Sanitize()+` x`).Scan(&text); err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		all.WriteString(text + "\n")
	}
	return all.String()
}

// do sends a request as the browser.
func (c *console) do(b *http.Client, method, path, body string) (int, string) {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.url+path, strings.NewReader(body))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// waitingCard is what the test reads of a card.
type waitingCard struct {
	ID, Status, Reason string
	Created, Expires   time.Time
	Plan               *struct{ Ready bool }
	Lines              []struct{ T string }
}

func (c *console) card(b *http.Client, id string, ok func(waitingCard) bool) waitingCard {
	c.t.Helper()
	var it waitingCard
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		it = waitingCard{}
		if _, body, _ := c.get(b, "/api/v1/watson/commands/"+id); json.Unmarshal([]byte(body), &it) == nil && ok(it) {
			return it
		}
	}
	c.t.Fatalf("the card never got there: %+v; the console's log:\n%s", it, c.logs.String())
	return it
}

// The whole console, its real database and its options (owner-45): while a
// Secret's values and a host's credential wait in memory, and after they
// were used, nothing of them is in the database, the console's own
// Secrets and ConfigMaps, a backup, the logs or the audit log; what waits
// goes with the console, which says so; and the option says how long new
// cards wait.
func TestWaitingValuesAreInMemoryAlone(t *testing.T) {
	direct := dbtest.Config(t)
	c := newSimCluster(t)
	host, err := sim.NewSSHHost()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go host.Serve(ln)
	toolbox := filepath.Join(t.TempDir(), "toolbox.json")
	if err := os.WriteFile(toolbox, []byte(`{"enabled":true,"ssh":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	made, err := http.Post(c.url+"/api/v1/namespaces/default/secrets", "application/json", strings.NewReader(`{"metadata":{"name":"db"},"data":{"password":"YmVmb3Jl"}}`))
	if err != nil || made.StatusCode != http.StatusCreated {
		t.Fatalf("seeding the Secret: %v %v", made, err)
	}
	made.Body.Close()
	start := func() (*console, *http.Client) {
		con := c.start(t, consoleOptions{database: &direct, args: []string{"-local-mode", "write", "-toolbox-config", toolbox}})
		b := browser()
		con.signIn(b)
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
			if code, _, _ := con.get(b, "/api/v1/objects/secrets/default/db"); code == http.StatusOK {
				return con, b
			}
			if time.Now().After(deadline) {
				t.Fatalf("the Secret never showed; the console's log:\n%s", con.logs.String())
			}
		}
	}
	con, b := start()
	var outs []string
	must := func(method, path, body string, want int) string {
		t.Helper()
		code, out := con.do(b, method, path, body)
		if code != want {
			t.Fatalf("%s %s: %d %s; the console's log:\n%s", method, path, code, out, con.logs.String())
		}
		outs = append(outs, out)
		return out
	}
	ask := func(method, path, body string) waitingCard {
		t.Helper()
		var it waitingCard
		if err := json.Unmarshal([]byte(must(method, path, body, http.StatusAccepted)), &it); err != nil || it.ID == "" {
			t.Fatalf("no card: %v", err)
		}
		return con.card(b, it.ID, func(it waitingCard) bool { return it.Plan != nil && it.Plan.Ready })
	}
	nowhere := func(when string) {
		t.Helper()
		_, zipped := con.do(b, http.MethodGet, "/api/v1/admin/backup", "")
		backup := zipped
		if zr, err := gzip.NewReader(bytes.NewReader([]byte(zipped))); err == nil {
			plain, _ := io.ReadAll(zr)
			backup = string(plain)
		}
		if !strings.Contains(backup, "{") {
			t.Fatalf("no backup: %.200s", backup)
		}
		places := map[string]string{"the database": databaseText(t, direct), "a backup": backup, "the log": con.logs.String(), "the audit log": con.audit.String(), "an answer": strings.Join(outs, "\n")}
		if !strings.Contains(places["the database"], "secret.update") {
			t.Fatal("the database was not read: it has no audit record")
		}
		for name, rec := range c.records(t) {
			places[name] = rec
		}
		for place, text := range places {
			for _, v := range []string{waitingValue, waitingWrong, sim.HostPassword} {
				for _, bad := range []string{v, strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(v)), "="), fmt.Sprintf("%x", v)} {
					if strings.Contains(text, bad) {
						t.Fatalf("%s: %s holds a value (%s)", when, place, bad)
					}
				}
			}
		}
	}

	// The option, 30 minutes until it is set, within its range.
	const option = "watson.secret_card_minutes"
	if out := must(http.MethodGet, "/api/v1/admin/options", "", http.StatusOK); !strings.Contains(out, option) {
		t.Fatalf("All options does not have it: %.300s", out)
	}
	edit := ask(http.MethodPut, "/api/v1/secrets/default/db", `{"set":{"password":"`+waitingValue+`"}}`)
	if d := edit.Expires.Sub(edit.Created); d != 30*time.Minute {
		t.Errorf("by default: %s", d)
	}
	for _, m := range []string{"4", "121"} {
		if code, out := con.do(b, http.MethodPut, "/api/v1/admin/options/"+option, `{"values":{"`+option+`":`+m+`},"versions":{"`+option+`":0}}`); code != http.StatusBadRequest {
			t.Errorf("%s minutes: %d %s", m, code, out)
		}
	}
	must(http.MethodPut, "/api/v1/admin/options/"+option, `{"values":{"`+option+`":45},"versions":{"`+option+`":0}}`, http.StatusOK)

	must(http.MethodPost, "/api/v1/hosts", fmt.Sprintf(`{"name":"fake-host","address":"127.0.0.1","port":%d,"loginUser":"root"}`, ln.Addr().(*net.TCPAddr).Port), http.StatusCreated)
	var offer struct{ Fingerprint string }
	if err := json.Unmarshal([]byte(must(http.MethodPost, "/api/v1/hosts/fake-host/scan", `{}`, http.StatusOK)), &offer); err != nil || offer.Fingerprint != host.Fingerprint() {
		t.Fatalf("the key: %+v %v", offer, err)
	}
	trust := ask(http.MethodPost, "/api/v1/hosts/fake-host/trust", `{"fingerprint":"`+offer.Fingerprint+`"}`)
	must(http.MethodPost, "/api/v1/watson/commands/"+trust.ID+"/approve", "", http.StatusOK)
	if got := con.card(b, trust.ID, func(it waitingCard) bool { return it.Status != "pending" && it.Status != "running" }); got.Status != "done" {
		t.Fatalf("trusting its key: %+v", got)
	}
	wrong := ask(http.MethodPost, "/api/v1/hosts/pair", `{"hosts":["fake-host"],"user":"`+sim.HostUser+`","password":"`+waitingWrong+`"}`)
	if d := wrong.Expires.Sub(wrong.Created); d != 45*time.Minute {
		t.Errorf("once it is set: %s", d)
	}
	if d := con.card(b, edit.ID, func(waitingCard) bool { return true }); d.Expires.Sub(d.Created) != 30*time.Minute {
		t.Errorf("a card there already: %s", d.Expires.Sub(d.Created))
	}
	pair := ask(http.MethodPost, "/api/v1/hosts/fake-host/pair", `{"user":"`+sim.HostUser+`","password":"`+sim.HostPassword+`"}`)
	must(http.MethodPut, "/api/v1/secrets/default/none", `{"set":{"password":"`+waitingValue+`"}}`, http.StatusNotFound)
	if n := con.w.watsonSvc.Held(); n != 3 {
		t.Fatalf("%d cards hold values", n)
	}
	nowhere("while they wait")

	approve := func(it waitingCard, status, says string) {
		t.Helper()
		must(http.MethodPost, "/api/v1/watson/commands/"+it.ID+"/approve", "", http.StatusOK)
		got := con.card(b, it.ID, func(it waitingCard) bool { return it.Status != "pending" && it.Status != "running" })
		if got.Status != status || !strings.Contains(fmt.Sprint(got.Lines), says) {
			t.Fatalf("approved: %+v", got)
		}
	}
	approve(edit, "done", "configured")
	sec, err := c.cs.CoreV1().Secrets("default").Get(ctx, "db", metav1.GetOptions{})
	if err != nil || string(sec.Data["password"]) != waitingValue {
		t.Fatalf("the Secret: %q %v", sec.Data["password"], err)
	}
	approve(wrong, "failed", "refused "+sim.HostUser+"'s password")
	// Nothing of the host changed, so its other card holds.
	approve(pair, "done", "fake-host: paired")
	if n := con.w.watsonSvc.Held(); n != 0 {
		t.Fatalf("%d cards hold values once they were used", n)
	}
	nowhere("once they were used")

	// What waits goes with the console, and the next one has no such card.
	last := ask(http.MethodPut, "/api/v1/secrets/default/db", `{"set":{"password":"`+waitingWrong+`"}}`)
	if err := con.stop(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(con.audit.String(), "The console stopped, so this card is gone.") || con.w.watsonSvc.Held() != 0 {
		t.Errorf("its end is not in the audit log, or %d cards hold values", con.w.watsonSvc.Held())
	}
	stopped := con
	con, b = start()
	if code, _ := con.do(b, http.MethodPost, "/api/v1/watson/commands/"+last.ID+"/approve", ""); code != http.StatusNotFound {
		t.Errorf("the card after a restart: %d", code)
	}
	nowhere("after a restart")
	noSecretIn(t, stopped, waitingValue, waitingWrong, sim.HostPassword)
	if sec, err = c.cs.CoreV1().Secrets("default").Get(ctx, "db", metav1.GetOptions{}); err != nil || string(sec.Data["password"]) != waitingValue {
		t.Errorf("the Secret after a restart: %q %v", sec.Data["password"], err)
	}
}
