package sherlock

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/fakeclaude"
)

// --- Sherlock answers with a chart (Phase 14; MX-09, MX-15) ---

// chartTools answers query_metrics with a chart named by its input's n,
// and fails it when the input says so; get_pod has none.
type chartTools struct{}

func (chartTools) Defs() []ToolDef {
	return []ToolDef{
		{Name: "query_metrics", Description: "a query", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "get_pod", Description: "a pod", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
}
func (chartTools) Label(name string, _ json.RawMessage) string { return "Query the metrics" }
func (chartTools) Run(_ context.Context, name string, in json.RawMessage) ToolResult {
	var v struct {
		N    string `json:"n"`
		Fail bool   `json:"fail"`
	}
	_ = json.Unmarshal(in, &v)
	if name != "query_metrics" {
		return ToolResult{Text: `{"status":"Running"}`}
	}
	return ToolResult{Text: `{"series":[]}`, Error: v.Fail, Chart: madeChart(v.N)}
}

// madeChart is a chart as query_metrics makes one: the query asked, and
// as it ran narrowed to a person of web.
func madeChart(n string) *ChartRef {
	start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	return &ChartRef{Title: "shop_orders_total " + n, Query: `rate(shop_orders_total{pod="` + n + `"}[5m])`, Run: `rate(shop_orders_total{namespace=~"web",pod="` + n + `"}[5m])`,
		Start: start, End: start.Add(6 * time.Hour), StepSeconds: 90, Unit: "per-s", Object: &Ref{Kind: "Pod", Namespace: "web", Name: n}}
}

// An answer keeps the chart of each of its tools' calls that has one, the
// first four, and counts the rest; a failed call's is not kept. The
// browser's view has no query as it ran; the conversation finds a chart
// by its answer and its place, and nothing else.
func TestAnAnswerKeepsTheChartsOfItsQueries(t *testing.T) {
	fake := fakeclaude.New()
	fake.Delay = 0
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s := New(Options{Client: &Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-0123456789" }}})
	k := Key{Session: "s1", Cluster: "local"}
	q := `Show me [[query_metrics {"n":"a"}]] [[get_pod {}]] [[query_metrics {"n":"b","fail":true}]] [[query_metrics {"n":"c"}]] [[query_metrics {"n":"d"}]] [[query_metrics {"n":"e"}]] [[query_metrics {"n":"f"}]] [[query_metrics {"n":"g"}]]`
	c, err := s.Ask(Question{Key: k, Text: q, Cluster: "prod", Tools: chartTools{}})
	if err != nil {
		t.Fatal(err)
	}
	s.Wait()
	v := c.View()
	if len(v.Messages) != 2 || v.Messages[1].Status != "done" {
		t.Fatalf("the conversation: %+v", v.Messages)
	}
	a := v.Messages[1]
	var titles []string
	for _, ch := range a.Charts {
		titles = append(titles, ch.Title)
		if ch.Run != "" {
			t.Errorf("the browser's view has the query as it ran: %+v", ch)
		}
	}
	if strings.Join(titles, ",") != "shop_orders_total a,shop_orders_total c,shop_orders_total d,shop_orders_total e" || a.ChartsLeft != 2 {
		t.Fatalf("the charts kept: %v, %d left", titles, a.ChartsLeft)
	}
	if got := a.Charts[0]; got.Query != `rate(shop_orders_total{pod="a"}[5m])` || got.StepSeconds != 90 || got.Unit != "per-s" || got.Object == nil || got.Object.Name != "a" || got.End.Sub(got.Start) != 6*time.Hour {
		t.Errorf("the first chart: %+v", got)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), `"run"`) || strings.Contains(string(raw), `namespace=~`) {
		t.Errorf("the view sent to a browser names what the asker may see: %s", raw)
	}
	// The conversation holds each chart with the query as it ran.
	got, err := c.Chart(a.ID, 1)
	if err != nil || got.Run != `rate(shop_orders_total{namespace=~"web",pod="c"}[5m])` || got.Title != "shop_orders_total c" {
		t.Fatalf("chart 1 of the answer: %+v %v", got, err)
	}
	for _, at := range [][2]int{{a.ID, 4}, {a.ID, -1}, {v.Messages[0].ID, 0}, {a.ID + 1, 0}} {
		if _, err := c.Chart(at[0], at[1]); !errors.Is(err, ErrNoChart) {
			t.Errorf("answer %d chart %d: %v", at[0], at[1], err)
		}
	}
	// The next answer starts with none.
	c, _ = s.Ask(Question{Key: k, Text: "Show me [[get_pod {}]]", Cluster: "prod", Tools: chartTools{}})
	s.Wait()
	if last := c.View().Messages[3]; len(last.Charts) != 0 || last.ChartsLeft != 0 {
		t.Errorf("the next answer: %+v", last)
	}
	// Started over, the answers and their charts are gone.
	s.Reset(k)
	if _, err := c.Chart(a.ID, 0); !errors.Is(err, ErrNoChart) {
		t.Errorf("after New chat: %v", err)
	}
}

// chartMsgs is a question and an answer with two charts and one more left.
func chartMsgs() []*Msg {
	at := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	done := at.Add(20 * time.Second)
	return []*Msg{
		{ID: 1, Role: "user", Text: "Show me the shop's orders", At: at, Asker: "Pat"},
		{ID: 2, Role: "sherlock", Text: "The orders doubled at noon.", Status: "done", At: at, DoneAt: &done,
			Charts: []ChartRef{*madeChart("a"), *madeChart("b")}, ChartsLeft: 1},
	}
}

// A kept conversation (a case's, a proposed change's) keeps its answers'
// charts, each with the query as it ran, so that a reader after a restart
// or on another leader is still drawn its chart as themselves; kept as a
// ConfigMap's JSON keeps it and in the message tables' parts.
func TestAKeptConversationKeepsItsCharts(t *testing.T) {
	k := Key{Session: "case:C-14", Cluster: "local"}
	check := func(t *testing.T, kp Keeper) {
		s := New(Options{Keeper: kp})
		c := s.Conversation(k)
		c.mu.Lock()
		c.msgs = chartMsgs()
		c.mu.Unlock()
		s.keep(c, k)
		s2 := New(Options{Keeper: kp})
		c2 := s2.Conversation(k)
		v := c2.View()
		if len(v.Messages) != 2 || len(v.Messages[1].Charts) != 2 || v.Messages[1].ChartsLeft != 1 {
			t.Fatalf("read back %+v", v.Messages)
		}
		want := *madeChart("b")
		want.Run = ""
		if got := v.Messages[1].Charts[1]; got.Title != want.Title || got.Query != want.Query || !got.Start.Equal(want.Start) || !got.End.Equal(want.End) || got.StepSeconds != 90 || got.Unit != "per-s" || got.Object == nil || *got.Object != *want.Object || got.Run != "" {
			t.Errorf("chart 1 read back as %+v", got)
		}
		got, err := c2.Chart(2, 1)
		if err != nil || got.Run != madeChart("b").Run {
			t.Errorf("the query as it ran, read back: %+v %v", got, err)
		}
	}
	t.Run("memory", func(t *testing.T) { check(t, &jsonKeeper{saved: map[string][]byte{}}) })
	t.Run("database", func(t *testing.T) {
		d := dbtest.Open(t)
		id := db.NewID()
		if _, err := d.Pool().Exec(context.Background(), "INSERT INTO cases (case_id, object_name, case_number) VALUES ($1, '14', 14)", id); err != nil {
			t.Fatal(err)
		}
		check(t, pgKeeper{d: d, caseID: id})
		var parts string
		if err := d.Pool().QueryRow(context.Background(), `SELECT m.parts::text FROM chat_messages m JOIN chats c USING (chat_id) WHERE c.case_id = $1 AND m.position = 1`, id).Scan(&parts); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(parts, `"charts"`) || !strings.Contains(parts, `"run"`) || !strings.Contains(parts, `"chartsLeft":1`) {
			t.Errorf("the answer's parts: %s", parts)
		}
	})
}
