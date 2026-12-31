package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/ai/prompttest"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/watson"
)

// saysAPI is a Messages API that answers every request with one text, and
// keeps what the last request held.
type saysAPI struct {
	mu   sync.Mutex
	text string
	last string
}

func (f *saysAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.last = string(b)
	text := f.text
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	ev := func(name, data string) { fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data) }
	ev("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1}}}`)
	ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
	ev("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, text))
	ev("content_block_stop", `{"type":"content_block_stop","index":0}`)
	ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":20}}`)
	ev("message_stop", `{"type":"message_stop"}`)
}

func (f *saysAPI) sent() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// sherlockSays is a console with Automation on a cluster of the kind env,
// whose model answers every request with answer.
func sherlockSays(t *testing.T, env, answer string) (autoEnv, *saysAPI, *kv.Memory) {
	t.Helper()
	model := &saysAPI{text: answer}
	api := httptest.NewServer(model)
	t.Cleanup(api.Close)
	cluster := httptest.NewServer(sim.New(sim.Options{Nodes: 6, Pods: 60, Seed: 7}))
	t.Cleanup(cluster.Close)
	kept := &kv.Memory{}
	st := automation.NewStore(kept, nil)
	eng := automation.NewEngine(automation.Options{Store: st, Exec: noExec{}})
	keys := sherlock.NewKeys(nil, "", nil)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, cl, m, aud, local, store := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Watson = watson.New(watson.Options{Audit: o.Audit, Logger: quiet})
		o.Automation, o.AutomationStore = eng, st
		o.Sherlock = sherlock.New(sherlock.Options{Client: &sherlock.Client{BaseURL: api.URL, Key: keys.Key},
			Settings: func() sherlock.Settings { return sherlock.Settings{Model: "claude-opus-5-5"} }, Audit: o.Audit, Logger: quiet})
		o.SherlockKeys = keys
	})
	if err := keys.Set(context.Background(), "sk-ant-test-key-0123456789", "test"); err != nil {
		t.Fatal(err)
	}
	local.restCfg = &rest.Config{Host: cluster.URL}
	if err := m.SetLocal(context.Background(), clusters.Spec{Name: "Here", Env: env, Mode: clusters.ModeWrite}, local, store); err != nil {
		t.Fatal(err)
	}
	enableSherlock(t, srv, cl, `{"clusters":{"local":true},"model":"claude-opus-5-5","dailyUSD":20,"monthlyUSD":200}`)
	return autoEnv{srv: srv, c: cl, store: st, engine: eng, audit: aud, local: local}, model, kept
}

// On production a changed value waits for a person unless Sherlock said,
// in a form the console can read, that it is safe: an answer in prose,
// cut, empty or about a script it does not name counts as no answer
// (PT-01; AU-20, FU-05). The question says the value before and after.
func TestAValueNobodyCouldWeighWaitsOnProductionPT01(t *testing.T) {
	for _, c := range []struct {
		name, answer string
		env          string
		want         int
	}{
		{"it needs approval", `{"scripts":[{"script":"reads v1","why":"another region is another target","decision":"approval"}]}`, clusters.EnvProduction, http.StatusAccepted},
		{"it is safe", `{"scripts":[{"script":"reads v1","why":"only named in the output","decision":"safe"}]}`, clusters.EnvProduction, http.StatusOK},
		{"in prose", "The script reads needs a person's approval: ZONE picks the region it works on.", clusters.EnvProduction, http.StatusAccepted},
		{"without the version", `{"scripts":[{"script":"reads","why":"another region is another target","decision":"approval"}]}`, clusters.EnvProduction, http.StatusAccepted},
		{"a word it was not given", `{"scripts":[{"script":"reads v1","why":"x","decision":"probably fine"}]}`, clusters.EnvProduction, http.StatusAccepted},
		{"no script at all", `{"scripts":[]}`, clusters.EnvProduction, http.StatusAccepted},
		{"cut", `{"scripts":[{"script":"reads v1"`, clusters.EnvProduction, http.StatusAccepted},
		{"in prose, off production", "It needs a person's approval.", clusters.EnvDevelopment, http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, model, _ := sherlockSays(t, c.env, c.answer)
			st := e.store
			approved(t, st, "reads", valuesScript)
			if err := st.SetVariables(context.Background(), clusters.LocalID, allNodes, automation.FleetVariables{Values: map[string]string{"ZONE": "eu"}}); err != nil {
				t.Fatal(err)
			}
			code, body := e.do(t, "PUT", "/api/v1/automation/fleets/_all/variables", `{"values":{"ZONE":"asia"}}`)
			vars, err := st.Variables(context.Background(), clusters.LocalID)
			if err != nil {
				t.Fatal(err)
			}
			now := map[int]string{http.StatusOK: "asia", http.StatusAccepted: "eu"}[c.want]
			if code != c.want || vars[allNodes].Values["ZONE"] != now {
				t.Errorf("answered %d with ZONE %q, want %d with %q: %.300s", code, vars[allNodes].Values["ZONE"], c.want, now, body)
			}
			if q := model.sent(); !strings.Contains(q, `ZONE: \"eu\" -\u003e \"asia\"`) {
				t.Errorf("the question does not say the value before and after: %.400s", q)
			}
		})
	}
}

// boundAPI answers as the current Claude models do: a thinking block sent
// back behind other instructions or other tools than it was made with is
// refused.
type boundAPI struct {
	next http.Handler
	mu   sync.Mutex
	// made is what stood before each reply: its instructions and tools.
	made    map[int][sha256.Size]byte
	refused int
}

func (b *boundAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	var req struct {
		System   json.RawMessage
		Tools    json.RawMessage
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
	}
	if json.Unmarshal(body, &req) != nil || len(req.Messages) == 0 {
		b.next.ServeHTTP(w, r)
		return
	}
	before := sha256.Sum256(append(append([]byte(nil), req.System...), req.Tools...))
	b.mu.Lock()
	n, bad := 0, false
	for _, m := range req.Messages {
		if m.Role != "assistant" {
			continue
		}
		if was, ok := b.made[n]; ok && was != before && bytes.Contains(m.Content, []byte(`"thinking"`)) {
			bad = true
		}
		n++
	}
	if bad {
		b.refused++
	} else {
		b.made[n] = before
	}
	b.mu.Unlock()
	if bad {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid signature in thinking block. The block is bound to a different conversation."}}`)
		return
	}
	b.next.ServeHTTP(w, r)
}

// A conversation goes on when the person moves into AIOps, whose guide
// joins Sherlock's instructions, and back: the thinking of the replies
// before is let go of, which the API would refuse behind instructions it
// was not made with (PT-06).
func TestMovingIntoAIOpsKeepsTheConversationPT06(t *testing.T) {
	b := &boundAPI{made: map[int][sha256.Size]byte{}}
	srv, ops, _, _, svc, _ := aiSetupWith(t, func(h http.Handler) http.Handler { b.next = h; return b })
	enableSherlock(t, srv, ops, `{"clusters":{"local":true},"model":"claude-opus-5-5","dailyUSD":20,"monthlyUSD":200}`)
	pods, inbox := `{"cluster":"local","view":"tabs","tab":"pods"}`, `{"cluster":"local","view":"aiops","path":["inbox"]}`
	for i, q := range []struct{ text, view string }{
		{"How many nodes are there?", pods}, {"And how many pods?", pods},
		{"What waits for me here?", inbox}, {"And the case above?", inbox}, {"Any pod failing?", pods},
	} {
		body, _ := json.Marshal(map[string]any{"question": q.text, "window": testWindow, "view": q.view})
		if r, text := send(t, ops, http.MethodPost, srv.URL+"/api/v1/sherlock/ask", string(body)); r.StatusCode != http.StatusAccepted {
			t.Fatalf("%s: %d %s", q.text, r.StatusCode, text)
		}
		svc.Wait()
		v := conversation(t, srv, ops)
		if m := v.Messages[len(v.Messages)-1]; m.Status != "done" {
			t.Fatalf("question %d, %q: %s %s", i+1, q.text, m.Status, m.Error)
		}
	}
	if b.refused != 0 {
		t.Fatalf("the API refused %d requests", b.refused)
	}
}

// The question gives each changed value before and after, node by node, but
// for the parameters that hold a secret, which are named only: one any
// fleet of the cluster marks sensitive, one a script declares secret and
// one whose name looks like a secret's (PT-01; DB-71).
func TestAChangedSecretIsNamedOnlyPT01(t *testing.T) {
	const script = "#!/bin/sh\n# 221b:describe says the site\n# 221b:privilege nobody\n# 221b:dry-run yes\n" +
		"# 221b:param ZONE optional z\n# 221b:param SITE optional s\n# 221b:param PIN secret p\n# 221b:param DB_PASSWORD optional d\n# 221b:param LIMIT optional l\n" +
		"if [ \"$DRY_RUN\" = 1 ]; then echo dry; exit 0; fi\necho \"$ZONE $LIMIT\"\n"
	e, model, _ := sherlockSays(t, clusters.EnvDevelopment, `{"scripts":[{"script":"reads v1","why":"only named in the output","decision":"safe"}]}`)
	approved(t, e.store, "reads", script)
	set := func(body string) string {
		if code, b := e.do(t, "PUT", "/api/v1/automation/fleets/_all/variables", body); code != http.StatusOK {
			t.Fatalf("%d %.300s", code, b)
		}
		return model.sent()
	}
	set(`{"values":{"ZONE":"eu","SITE":"site-old","PIN":"1234-old","DB_PASSWORD":"old-one"},"nodes":{"w-1":{"LIMIT":"2"}}}`)
	if err := e.store.SetVariables(context.Background(), clusters.LocalID, "gpu", automation.FleetVariables{Values: map[string]string{"SITE": "gpu-one"}, Sensitive: []string{"SITE"}}); err != nil {
		t.Fatal(err)
	}
	got := set(`{"values":{"ZONE":"asia","SITE":"site-new","PIN":"1234-new","DB_PASSWORD":"new-one"},"nodes":{"w-1":{"LIMIT":"9"},"w-2":{"ZONE":"us"}}}`)
	for _, want := range []string{"Changed parameters: DB_PASSWORD, LIMIT, PIN, SITE, ZONE", `LIMIT on w-1: \"2\" -\u003e \"9\"`, `ZONE: \"eu\" -\u003e \"asia\"`, `ZONE on w-2: (none) -\u003e \"us\"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the question lacks %s:\n%.900s", want, got)
		}
	}
	for _, secret := range []string{"1234-old", "1234-new", "old-one", "new-one", "site-old", "site-new"} {
		if strings.Contains(got, secret) {
			t.Errorf("the question holds %q", secret)
		}
	}
}

// The reviewer of a script, which is asked to check it against the nodes
// it may run on, is given them (PT-29).
func TestTheReviewerIsGivenTheNodesPT29(t *testing.T) {
	e, model, kept := sherlockSays(t, clusters.EnvDevelopment, `{"findings":[],"summary":"It lists the pods. Approve as it is."}`)
	approved(t, e.store, "reads", valuesScript)
	review := func() string {
		if code, body := e.do(t, "POST", "/api/v1/automation/scripts/reads/versions/1/review", ""); code != http.StatusOK {
			t.Fatalf("%d %.300s", code, body)
		}
		return model.sent()
	}
	if got := review(); strings.Contains(got, "The nodes it may run on") {
		t.Errorf("no node's facts are read, and it is told of nodes: %.300s", got)
	}
	facts, _ := json.Marshal(map[string]automation.NodeFacts{"local/w-1": {Cluster: clusters.LocalID, Node: "w-1", Facts: map[string]string{"os.name": "Ubuntu 24.04", "os.family": "debian", "pkg.manager": "apt"}}})
	if _, err := kept.SaveKey(context.Background(), automation.FactsKey, facts, ""); err != nil {
		t.Fatal(err)
	}
	if got := review(); !strings.Contains(got, `The nodes it may run on:\n1 × Ubuntu 24.04 (debian, apt)\n\nThe script:\n#!/bin/sh`) {
		t.Errorf("the reviewer is not given the nodes: %.600s", got)
	}
}

// A review's verdict is kept in a field of its own and answered with the
// version (PT-17); an answer with none, or not in the form, is a review
// without one.
func TestAReviewsVerdictIsKeptPT17(t *testing.T) {
	for _, c := range []struct{ answer, verdict, summary string }{
		{`{"findings":[{"level":"error","line":3,"msg":"no timeout"}],"summary":"It waits for ever.","verdict":"Fix first"}`, automation.VerdictFixFirst, "It waits for ever."},
		{`{"findings":[],"summary":"It lists the pods. Approve as it is."}`, "", "It lists the pods. Approve as it is."},
		{`{"findings":[],"summary":"It lists the pods.","verdict":"maybe"}`, "", "It lists the pods."},
		{`Do not approve it.`, "", "Do not approve it."},
	} {
		e, _, _ := sherlockSays(t, clusters.EnvDevelopment, c.answer)
		approved(t, e.store, "reads", valuesScript)
		code, body := e.do(t, "POST", "/api/v1/automation/scripts/reads/versions/1/review", "")
		if code != http.StatusOK {
			t.Fatalf("%d %.300s", code, body)
		}
		sc, _, err := e.store.Script(context.Background(), "reads")
		if err != nil {
			t.Fatal(err)
		}
		v, _ := sc.Version(1)
		if v.Review == nil || v.Review.Verdict != c.verdict || v.Review.Summary != c.summary || v.State != automation.StateApproved {
			t.Errorf("%s: kept as %+v", c.answer, v.Review)
		}
		if has := strings.Contains(string(body), `"verdict":"`+c.verdict+`"`); has != (c.verdict != "") {
			t.Errorf("%s: answered %.400s", c.answer, body)
		}
	}
}

// The test cases that ship for the question on a changed parameter ask as
// the console does, and the console's own rule lets their scripts through:
// one it stops is never asked about (PT, step 2).
func TestTheShippedCasesOfAChangedParameterAskAsTheConsoleDoes(t *testing.T) {
	for id, c := range map[string]struct{ script, text, name, was, now string }{
		"base-changePlanner-impact-1": {"motd-note", "#!/bin/sh\n# 221b:describe Says in the message of the day where the runbooks are\n# 221b:privilege elevated\n# 221b:dry-run yes\n# 221b:param RUNBOOKS required the path of the runbooks, as people read it\nset -eu\nline=\"Runbooks: $RUNBOOKS\"\nif [ \"${DRY_RUN:-}\" = 1 ]; then echo \"would write: $line\"; exit 0; fi\nprintf '%s\\n' \"$line\" > /etc/motd.d/50-runbooks\n",
			"RUNBOOKS", "/srv/docs/runbooks", "/srv/handbook/runbooks"},
		"base-changePlanner-impact-2": {"registry-login", "#!/bin/sh\n# 221b:describe Points containerd at the registry of the region\n# 221b:privilege elevated\n# 221b:dry-run yes\n# 221b:param REGION required the region\nset -eu\nhost=\"registry.$REGION.example.com\"\nif [ \"${DRY_RUN:-}\" = 1 ]; then echo \"would use $host\"; exit 0; fi\nmkdir -p /etc/containerd/certs.d/_default\nprintf 'server = \"https://%s\"\\n' \"$host\" > /etc/containerd/certs.d/_default/hosts.toml\nsystemctl restart containerd\n",
			"REGION", "eu-west", "us-east"},
	} {
		h, found := automation.ParseHeader(c.text)
		if len(found) != 0 {
			t.Fatalf("%s: %+v", id, found)
		}
		n := map[string]int{"motd-note": 3, "registry-login": 2}[c.script]
		sc := automation.Script{Name: c.script, Versions: []automation.Version{{N: n, State: automation.StateApproved, Text: c.text, Header: h}}}
		items := automation.Impact([]automation.Script{sc}, automation.FleetVariables{}, []string{c.name})
		if len(items) != 1 || items[0].Decision != automation.ImpactSafe {
			t.Fatalf("%s: the console's rule: %+v", id, items)
		}
		told := changedValues(automation.FleetVariables{Values: map[string]string{c.name: c.was}}, automation.FleetVariables{Values: map[string]string{c.name: c.now}}, []string{c.name}, nil)
		prompttest.Case(t, id, automation.ImpactPrompt+"\n\n"+impactQuestion([]string{c.name}, told, items, []automation.Script{sc}))
	}
}
