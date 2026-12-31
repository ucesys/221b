package sherlocktools

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// list_anomalies (PT-23): what the watch found, from the list the page
// Observability › Anomalies reads, as the person asking may see it.

type anomalyEntry struct {
	Number     string   `json:"number,omitempty"`
	ID         string   `json:"id"`
	Type       string   `json:"type"`
	Objects    []string `json:"objects"`
	Workload   string   `json:"workload,omitempty"`
	Metric     string   `json:"metric,omitempty"`
	Sentence   string   `json:"sentence"`
	Began      string   `json:"began"`
	Active     bool     `json:"active"`
	Ended      string   `json:"ended,omitempty"`
	Risk       string   `json:"risk,omitempty"`
	RiskWhy    string   `json:"riskWhy,omitempty"`
	Attention  bool     `json:"needsAttention"`
	Wiggins    string   `json:"wiggins,omitempty"`
	WigginsWhy string   `json:"wigginsWhy,omitempty"`
	Dismissed  string   `json:"dismissed,omitempty"`
	Case       string   `json:"case,omitempty"`
	Address    string   `json:"address"`
}

// anomalyAnswer is what is read of the API's answer.
type anomalyAnswer struct {
	Anomalies []struct {
		Number         int64  `json:"number"`
		EarlyWarningID string `json:"earlyWarningId"`
		AnomalyID      string `json:"anomalyId"`
		Type           string `json:"type"`
		Metric         string `json:"metric"`
		Sentence       string `json:"sentence"`
		Objects        []struct {
			Kind      string `json:"kind"`
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"objects"`
		Workload *struct {
			Kind      string `json:"kind"`
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"workload"`
		Began          time.Time  `json:"began"`
		Ended          *time.Time `json:"ended"`
		Active         bool       `json:"active"`
		NeedsAttention bool       `json:"needsAttention"`
		Risk           *struct {
			Level  string `json:"level"`
			Reason string `json:"reason"`
		} `json:"risk"`
		Triage *struct {
			Verdict string `json:"verdict"`
			Reason  string `json:"reason"`
		} `json:"triage"`
		Dismissed *struct {
			By     string `json:"by"`
			Reason string `json:"reason"`
		} `json:"dismissed"`
		Case *struct {
			ID string `json:"id"`
		} `json:"case"`
	} `json:"anomalies"`
	Unread   string `json:"unread"`
	Clusters []struct {
		Error string `json:"error"`
	} `json:"clusters"`
}

const anomalyObjects = 5

var riskRank = map[string]int{"high": 0, "medium": 1, "": 2, "low": 3}

func resourceText(kind, ns, name string) string {
	if ns == "" {
		return kind + "/" + name
	}
	return ns + "/" + kind + "/" + name
}

func (tb *Toolbox) anomalies(ctx context.Context, in map[string]any) sherlock.ToolResult {
	cluster := tb.cluster
	if cluster == "" {
		cluster = clusters.LocalID
	}
	q := url.Values{"cluster": {cluster}}
	if flag(in, "ended") {
		q.Set("all", "1")
		q.Set("dismissed", "1")
	}
	var got anomalyAnswer
	if r, ok := tb.getJSON(ctx, "/observability/anomalies", q, &got, "The anomalies"); !ok {
		return r
	}
	ns, text := str(in, "namespace"), strings.ToLower(str(in, "query"))
	prefix := "#/observability/"
	if cluster != clusters.LocalID {
		prefix = "#/c/" + url.PathEscape(cluster) + "/observability/"
	}
	list, low := []anomalyEntry{}, 0
	hide := tb.hideApps(ctx)
	for _, a := range got.Anomalies {
		if hide && appMetricOf(a.Metric) != "" {
			// Its figures may be the application's own (process_open_fds).
			a.Sentence = "Its figures are not given: " + ErrAppMetricsHidden.Error() + "."
			if a.Risk != nil {
				a.Risk.Reason = ""
			}
			if a.Triage != nil {
				a.Triage.Reason = ""
			}
		}
		e := anomalyEntry{ID: a.AnomalyID, Type: a.Type, Metric: a.Metric, Sentence: a.Sentence, Began: a.Began.UTC().Format(time.RFC3339), Active: a.Active, Attention: a.NeedsAttention}
		if a.Number > 0 {
			e.Number = fmt.Sprintf("A-%d", a.Number)
		}
		// An anomaly's or a trend's Timeline; an early warning has its page.
		if e.ID != "" {
			e.Address = prefix + "timeline/" + url.PathEscape(e.ID)
		} else {
			e.ID = a.EarlyWarningID
			e.Address = prefix + "anomalies/" + url.PathEscape(e.ID)
		}
		here := ns == ""
		for _, o := range a.Objects {
			here = here || o.Namespace == ns
			e.Objects = append(e.Objects, resourceText(o.Kind, o.Namespace, o.Name))
		}
		if w := a.Workload; w != nil {
			here = here || w.Namespace == ns
			e.Workload = resourceText(w.Kind, w.Namespace, w.Name)
		}
		words := strings.ToLower(strings.Join(append([]string{e.Number, e.ID, e.Metric, e.Sentence, e.Workload}, e.Objects...), "\n"))
		if !here || !strings.Contains(words, text) {
			continue
		}
		if a.Risk != nil {
			e.Risk, e.RiskWhy = a.Risk.Level, a.Risk.Reason
		}
		// One asked for by its number is given whatever its risk.
		if e.Risk == "low" && !flag(in, "low") && !strings.EqualFold(text, e.Number) {
			low++
			continue
		}
		if n := len(e.Objects) - anomalyObjects; n > 0 {
			e.Objects = append(e.Objects[:anomalyObjects], fmt.Sprintf("and %d more", n))
		}
		if a.Ended != nil {
			e.Ended = a.Ended.UTC().Format(time.RFC3339)
		}
		if a.Triage != nil {
			e.Wiggins, e.WigginsWhy = a.Triage.Verdict, a.Triage.Reason
		}
		if d := a.Dismissed; d != nil {
			e.Dismissed = strings.TrimSuffix("by "+d.By+": "+d.Reason, ": ")
		}
		if a.Case != nil {
			e.Case = a.Case.ID
		}
		list = append(list, e)
	}
	// The API gives them newest first, which stays so within a risk.
	slices.SortStableFunc(list, func(a, b anomalyEntry) int { return riskRank[a.Risk] - riskRank[b.Risk] })
	out := map[string]any{"total": len(list)}
	var notes []string
	if limit := num(in, "limit", 30, 1, 100); len(list) > limit {
		notes = append(notes, fmt.Sprintf("Only the first %d of %d are shown; narrow the request.", limit, len(list)))
		list = list[:limit]
	}
	out["anomalies"] = list
	if len(list) == 0 {
		notes = append(notes, "None: the watch found nothing that matches, or the person may not see any.")
	}
	if low > 0 {
		notes = append(notes, fmt.Sprintf("%d of low risk left out: ask with low to have them.", low))
	}
	for _, c := range got.Clusters {
		if c.Error != "" {
			notes = append(notes, "This cluster could not be read whole: "+c.Error)
		}
	}
	if got.Unread != "" {
		notes = append(notes, got.Unread)
	}
	if len(notes) > 0 {
		out["note"] = strings.Join(notes, " ")
	}
	return jsonResult(out)
}
