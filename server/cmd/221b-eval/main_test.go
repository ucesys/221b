package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// TestEveryAnswerFinishesUnderRequireAnswers: with -require-answers (the
// fake API's run in CI, MIN=0), a case or a UI task whose conversation
// ended in an error, or not done, fails the run; a wrong answer that
// finished does not (workflows#15).
func TestEveryAnswerFinishesUnderRequireAnswers(t *testing.T) {
	done := result{evalCase: evalCase{ID: "crashloop"}, Status: "done"}
	missing := result{evalCase: evalCase{ID: "pending"}, Status: "done", Missing: []string{"Pending"}}
	if got := unanswered([]result{done, missing}, []uiResult{{ID: "ui-nodes", Status: "done"}}); len(got) != 0 {
		t.Fatalf("finished answers, right or wrong, are answers: %v", got)
	}
	failed := result{evalCase: evalCase{ID: "oom"}, Status: "error", Error: "the Claude API answered 400"}
	ask := result{evalCase: evalCase{ID: "image"}, Error: "POST /api/v1/sherlock/ask: 403"}
	ui := uiResult{ID: "ui-alerts", Status: "error", AnswerError: "the Claude API answered 400"}
	timedOut := uiResult{ID: "ui-pods", Error: "timed out"}
	got := unanswered([]result{done, failed, ask}, []uiResult{ui, timedOut})
	if len(got) != 4 {
		t.Fatalf("want the four that did not finish, got %v", got)
	}
	for i, want := range []string{"oom", "image", "ui-alerts", "ui-pods"} {
		if !strings.Contains(got[i], want) {
			t.Errorf("line %d is %q, want it to name %s", i, got[i], want)
		}
	}
	if !strings.Contains(got[0], "400") || !strings.Contains(got[2], "400") {
		t.Errorf("the lines say why: %v", got)
	}
}

// A run's cost is all it spent, as the console's limits count it: the
// agents Sherlock handed work to, theirs in turn, Auto's picks, and the UI
// tasks, not Sherlock's own requests alone.
func TestARunsCostHasTheAgentsHandedTo(t *testing.T) {
	const conv = `{"busy":false,"messages":[{"role":"user","text":"why?"},{"role":"assistant","text":"db","status":"done","costUSD":0.1,"pickCostUSD":0.01,
		"hands":[{"to":"troubleshooter","costUSD":0.2,"pickCostUSD":0.02,"hands":[{"to":"hostDoctor","costUSD":0.4}]}]}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(conv))
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	r := run(&client{base: srv.URL, http: srv.Client()}, evalCase{ID: "crash-loop", Question: "why?"}, 10*time.Second)
	if r.Error != "" || r.CostUSD < 0.7299 || r.CostUSD > 0.7301 {
		t.Fatalf("the case cost $%.4f (%s), want $0.7300", r.CostUSD, r.Error)
	}
	path := t.TempDir() + "/eval.md"
	if err := write(path, []result{r}, []uiResult{{ID: "ui-nodes", Pass: true, CostUSD: 0.05}}, "Done."); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "The run cost $0.7800") {
		t.Errorf("the report's total leaves something out (%v):\n%s", err, b)
	}
}

// Each metric tool has a question (MX-15), graded by the facts the answer
// names and by the tool it called: a right answer that did not read the
// metrics does not pass, nor one that read them and missed a fact. The
// design's two questions of the leak are graded by facts alone (Phase 14
// M3), and each case names the scenario it asks about.
func TestEachMetricToolHasAQuestionGradedByFacts(t *testing.T) {
	asked := map[string]bool{}
	byFacts := 0
	for _, k := range metricCases() {
		if len(k.Must) == 0 || len(k.Tools) > 1 || k.Question == "" || k.Scenario == "" {
			t.Errorf("%s is not graded by facts and at most one tool, on a scenario: %+v", k.ID, k)
		}
		if len(k.Tools) == 0 {
			byFacts++
			continue
		}
		if asked[k.Tools[0]] {
			t.Errorf("%s asks of %s again", k.ID, k.Tools[0])
		}
		asked[k.Tools[0]] = true
	}
	for _, tool := range []string{"list_metrics", "query_metrics", "describe_metric", "find_changes", "compare_peers", "correlate_metrics", "backtest_signature", "incident_timeline"} {
		if !asked[tool] {
			t.Errorf("no question asks of %s", tool)
		}
	}
	if len(asked) != 8 || byFacts != 2 {
		t.Errorf("the tools asked of: %v; %d by facts alone", asked, byFacts)
	}
	for _, q := range []string{"what happened to the executors yesterday afternoon", "is anything in analytics on course to run out of memory"} {
		if !slices.ContainsFunc(metricCases(), func(k evalCase) bool { return strings.Contains(strings.ToLower(k.Question), q) }) {
			t.Errorf("the design's question %q is not asked", q)
		}
	}
	k := metricCases()[1]
	for _, c := range []struct {
		answer string
		tools  []string
		pass   bool
	}{
		{"executor-3 dropped one fabric connection at 14:30.", []string{"query_metrics"}, true},
		{"executor-3 dropped 1 connection.", []string{"list_metrics", "query_metrics"}, true},
		{"executor-3 dropped one fabric connection at 14:30.", []string{"list_pods"}, false},
		{"No executor dropped a connection.", []string{"query_metrics"}, false},
		{"executor-3 dropped connections.", []string{"query_metrics"}, false},
	} {
		r := result{evalCase: k, Tools: c.tools}
		grade(&r, c.answer)
		if got := len(r.Missing) == 0; got != c.pass {
			t.Errorf("%q with %v: missing %v", c.answer, c.tools, r.Missing)
		}
	}
	r := result{evalCase: k, Tools: []string{"list_pods"}}
	grade(&r, "")
	if !slices.Contains(r.Missing, "a call of query_metrics") {
		t.Errorf("the missing tool is not said: %v", r.Missing)
	}
	// A tool the Troubleshooter called, handed the work, counts.
	var v view
	if err := json.Unmarshal([]byte(`{"messages":[{"steps":[{"tool":"hand_over"}],"hands":[{"to":"troubleshooter","steps":[{"tool":"find_changes"}],"hands":[{"to":"auditor","steps":[{"tool":"compare_peers"}]}]}]}]}`), &v); err != nil {
		t.Fatal(err)
	}
	if got := handTools(v.Messages[0].Hands); strings.Join(got, ",") != "find_changes,compare_peers" {
		t.Errorf("the tools of the hand-overs: %v", got)
	}
	// Only the running scenarios' cases are asked, and {zero} is said.
	start := time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC)
	got := casesOf(metricCases(), []string{"fabric-drop", "leak-day"}, start)
	for _, k := range got {
		if k.Scenario == "switch-failure" || strings.Contains(k.Question, "{zero}") {
			t.Errorf("%s: %s on %s", k.ID, k.Question, k.Scenario)
		}
	}
	if !slices.ContainsFunc(got, func(k evalCase) bool { return strings.Contains(k.Question, "ended at 09:30 UTC") }) {
		t.Error("no question says when yesterday afternoon ended")
	}
}

// Each metrics case asks about an object the simulated cluster has, as
// hack/sherlock-eval.sh starts it (-nodes 10 -pods 200 -problems -planted
// -prometheus -prometheus-scenarios fabric-drop,switch-failure,leak-day):
// the scenario's series name analytics/executor-3, and Sherlock, which
// looks the pod up first, said it does not exist when the cluster had only
// dremio-executor-0..3.
func TestEachMetricsCaseAsksAboutAnObjectTheClusterHas(t *testing.T) {
	now := time.Now()
	prom, err := promsim.New(promsim.Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	started := map[string]bool{}
	for _, k := range metricCases() {
		if started[k.Scenario] || !slices.Contains(promsim.ScenarioNames(), k.Scenario) {
			continue
		}
		started[k.Scenario] = true
		if err := prom.Start(k.Scenario, now); err != nil {
			t.Fatal(err)
		}
	}
	s := sim.New(sim.Options{Nodes: 10, Pods: 200, Problems: true, Planted: true, Prometheus: prom, Now: func() time.Time { return now }})
	srv := httptest.NewServer(s)
	defer srv.Close()
	pods := func(ns string) []string {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/namespaces/"+ns+"/pods", nil)
		req.Header.Set("Authorization", "Bearer sim")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var list struct {
			Items []struct {
				Metadata struct{ Name string } `json:"metadata"`
			} `json:"items"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range list.Items {
			out = append(out, it.Metadata.Name)
		}
		return out
	}
	for _, k := range metricCases() {
		if !slices.Contains(promsim.ScenarioNames(), k.Scenario) {
			t.Errorf("%s asks about the scenario %s, which the simulated Prometheus does not have", k.ID, k.Scenario)
			continue
		}
		if !strings.Contains(k.Object, "/") {
			continue // a signature, not an object of the cluster
		}
		ns, name, ok := strings.Cut(k.Object, "/")
		if !ok {
			t.Fatalf("%s: the object %q names no namespace", k.ID, k.Object)
		}
		have := pods(ns)
		found := slices.Contains(have, name)
		if prefix, wild := strings.CutSuffix(name, "*"); wild {
			found = slices.ContainsFunc(have, func(p string) bool { return strings.HasPrefix(p, prefix) })
		}
		if !found {
			t.Errorf("%s asks about %s, which the simulated cluster does not have: %v", k.ID, k.Object, have)
		}
	}
}
