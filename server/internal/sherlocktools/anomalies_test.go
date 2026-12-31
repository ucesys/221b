package sherlocktools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/auth"
)

// The watch's findings as the page has them (PT-23): the highest risk
// first, the low ones only when asked for or named, each with its address,
// and what was left out said.
func TestSherlockListsWhatTheWatchFound(t *testing.T) {
	asked := ""
	rows := []string{
		`{"number":7,"anomalyId":"ah-7","type":"anomaly","metric":"container_threads","sentence":"web: threads moved.","objects":[{"kind":"Pod","namespace":"shop","name":"web-1"}],"began":"2026-12-30T06:00:00Z","active":true,"needsAttention":false,"risk":{"level":"low","reason":"Small."}}`,
		`{"number":6,"anomalyId":"ah-6","type":"trend","sentence":"db: fills in 4 hours.","objects":[{"kind":"Pod","namespace":"shop","name":"db-0"}],"workload":{"kind":"StatefulSet","namespace":"shop","name":"db"},"began":"2026-12-30T05:00:00Z","active":true,"needsAttention":true,"risk":{"level":"medium","reason":"Hours left."},"triage":{"verdict":"watch","reason":"Not full yet."}}`,
		`{"number":5,"anomalyId":"ah-5","type":"anomaly","sentence":"api: restarts.","objects":[{"kind":"Pod","namespace":"web","name":"api-0"}],"began":"2026-12-30T04:00:00Z","ended":"2026-12-30T05:30:00Z","active":false,"needsAttention":true,"risk":{"level":"high","reason":"It was killed."},"case":{"id":"C-12"}}`,
		`{"earlyWarningId":"ew-1","type":"early-warning","sentence":"n1: disk.","objects":[{"kind":"Node","name":"n1"}],"began":"2026-12-30T03:00:00Z","active":true,"needsAttention":true,"risk":{"level":"high","reason":"Its signature."}}`,
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.String()
		_, _ = io.WriteString(w, `{"clusters":[{}],"anomalies":[`+strings.Join(rows, ",")+`]}`)
	})
	ask := func(cluster string, in map[string]any) (out struct {
		Total     int            `json:"total"`
		Note      string         `json:"note"`
		Anomalies []anomalyEntry `json:"anomalies"`
	}, order string) {
		t.Helper()
		text, failed := call(t, New(Console{API: api}, cluster, auth.Session{}, false), "list_anomalies", in)
		if err := json.Unmarshal([]byte(text), &out); err != nil || failed {
			t.Fatalf("%v: %s", err, text)
		}
		for _, a := range out.Anomalies {
			order += " " + a.ID
		}
		return out, strings.TrimSpace(order)
	}
	// With application metrics hidden from AI, an anomaly on open files is
	// listed without its figures, and the others as they are.
	open := `{"number":8,"anomalyId":"ah-8","type":"anomaly","metric":"container_file_descriptors","sentence":"web: 971 open files.","objects":[{"kind":"Pod","namespace":"shop","name":"web-1"}],"began":"2026-12-30T06:00:00Z","active":true,"needsAttention":true,"risk":{"level":"high","reason":"From 200 to 971."},"triage":{"verdict":"real","reason":"971 of 1024."}}`
	for _, hide := range []bool{false, true} {
		one := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"clusters":[{}],"anomalies":[`+open+","+rows[1]+`]}`)
		})
		text, failed := call(t, New(Console{API: one, HideAppMetrics: func(context.Context) bool { return hide }}, "staging", auth.Session{}, false), "list_anomalies", nil)
		if failed || strings.Contains(text, "971") == hide || !strings.Contains(text, "ah-8") || !strings.Contains(text, "fills in 4 hours") {
			t.Errorf("hidden %v: %s", hide, text)
		}
	}
	got, order := ask("staging", nil)
	if order != "ah-5 ew-1 ah-6" || !strings.Contains(got.Note, "1 of low risk left out") || asked != "http://221b.internal/api/v1/observability/anomalies?cluster=staging" {
		t.Fatalf("%s; %q; asked %s", order, got.Note, asked)
	}
	if a := got.Anomalies[0]; a.Number != "A-5" || a.Case != "C-12" || a.Active || a.Ended != "2026-12-30T05:30:00Z" || a.Objects[0] != "web/Pod/api-0" || a.Address != "#/c/staging/observability/timeline/ah-5" {
		t.Errorf("%+v", a)
	}
	if a := got.Anomalies[1]; a.Number != "" || a.Address != "#/c/staging/observability/anomalies/ew-1" || a.Objects[0] != "Node/n1" {
		t.Errorf("%+v", a)
	}
	if a := got.Anomalies[2]; a.Wiggins != "watch" || a.WigginsWhy != "Not full yet." || a.Workload != "shop/StatefulSet/db" {
		t.Errorf("%+v", a)
	}
	for _, c := range []struct {
		in   map[string]any
		want string
	}{
		{map[string]any{"low": true}, "ah-5 ew-1 ah-6 ah-7"},
		{map[string]any{"query": "a-7"}, "ah-7"},
		{map[string]any{"namespace": "shop"}, "ah-6"},
		{map[string]any{"query": "nothing of the kind"}, ""},
	} {
		if _, order := ask("", c.in); order != c.want {
			t.Errorf("%v: %q, want %q", c.in, order, c.want)
		}
	}
	if !strings.Contains(asked, "cluster=local") {
		t.Errorf("the local cluster is asked as %s", asked)
	}
	ask("", map[string]any{"ended": true})
	if !strings.Contains(asked, "all=1") || !strings.Contains(asked, "dismissed=1") {
		t.Errorf("those that ended are asked as %s", asked)
	}
	// Thirty at most, and how many there are.
	rows = nil
	for i := range 34 {
		rows = append(rows, fmt.Sprintf(`{"number":%d,"anomalyId":"x%d","type":"anomaly","sentence":"s","objects":[],"began":"2026-12-30T03:00:00Z","risk":{"level":"medium"}}`, i+1, i))
	}
	if got, _ := ask("", nil); len(got.Anomalies) != 30 || got.Total != 34 || !strings.Contains(got.Note, "first 30 of 34") {
		t.Errorf("%d of %d: %s", len(got.Anomalies), got.Total, got.Note)
	}
}
