package metrics

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// --- An application's own metrics, beside the catalogue (MX-09) ---
//
// A pod's or a workload's metrics are the source's series of its pods less
// the catalogue's (the kubelet's, kube-state-metrics', node exporter's and
// the scrape's own): listed with their type and help text, read from the
// store's metadata, and charted when asked: a counter as a rate, a gauge
// as it is, a histogram of either kind as its p50, p90 and p99, a
// summary by its own quantiles.

// AppMetric is one metric an application publishes.
type AppMetric struct {
	Name string `json:"name"`
	// Type is the store's (counter, gauge, histogram, summary…), or what
	// the names say when it has no metadata: a classic histogram's
	// _bucket, a counter's _total.
	Type string `json:"type"`
	Help string `json:"help,omitempty"`
	Unit string `json:"unit,omitempty"`
	// Series counts its series on the object.
	Series int `json:"series"`
}

// AppMetrics is a page of an object's application metrics.
type AppMetrics struct {
	Total   int         `json:"total"`
	Offset  int         `json:"offset"`
	Metrics []AppMetric `json:"metrics"`
	// Cut says what the limits cut from the list.
	Cut []string `json:"cut,omitempty"`
}

// ExporterFamilies are the prefixes of the metrics of the catalogue's
// exporters (docs/observability.md, "Charts"): node exporter's,
// kube-state-metrics', and the kubelet's own and its cAdvisor's. The
// charts read these alone; with application metrics hidden from AI, so
// do the metric tools (sherlocktools.CatalogueFamilies).
var ExporterFamilies = []string{"container_", "kube_", "kubelet_", "machine_", "node_"}

// catalogued are the prefixes of the series that are not the
// application's own: the catalogue's exporters and the scrape's.
var catalogued = append(append([]string(nil), ExporterFamilies...), "scrape_", "up", "ALERTS")

// IsCatalogued says whether a metric is the catalogue's or the scrape's
// rather than an application's.
func IsCatalogued(name string) bool {
	for _, p := range catalogued {
		if name == p || (strings.HasSuffix(p, "_") && strings.HasPrefix(name, p)) || (p == "ALERTS" && strings.HasPrefix(name, "ALERTS")) {
			return true
		}
	}
	return false
}

// appName is a metric name an application's chart may be asked for: no
// recording rule's colon, nothing that is not a name.
var appName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// selectorOf is the series selector of a target's pods.
func selectorOf(t Target) (string, error) {
	if !nameRE.MatchString(t.Namespace) || !nameRE.MatchString(t.Name) {
		return "", fmt.Errorf("%w: give its namespace and name", ErrTarget)
	}
	switch t.Kind {
	case ChartPod:
		return fmt.Sprintf(`namespace=%s,pod=%s`, q(t.Namespace), q(t.Name)), nil
	case ChartWorkload:
		re, ok := workloadPattern(t)
		if !ok {
			return "", fmt.Errorf("%w: %q is not a kind of workload", ErrTarget, t.WorkloadKind)
		}
		return fmt.Sprintf(`namespace=%s,pod=~%s`, q(t.Namespace), q(re)), nil
	}
	return "", fmt.Errorf("%w: only pods and workloads publish metrics of their own", ErrTarget)
}

// seriesLister is what ListAppMetrics asks: the Client.
type seriesLister interface {
	Series(ctx context.Context, s Scoper, match []string, start, end time.Time) ([]map[string]string, []string, error)
	Metadata(ctx context.Context, s Scoper, metric string) ([]Metadata, error)
}

// ListAppMetrics lists a target's application metrics over the window,
// those whose name holds the search, a page of limit from offset, each of
// the page with its metadata.
func ListAppMetrics(ctx context.Context, c seriesLister, s Scoper, t Target, w Window, search string, offset, limit int) (AppMetrics, error) {
	sel, err := selectorOf(t)
	if err != nil {
		return AppMetrics{}, err
	}
	sets, warn, err := c.Series(ctx, s, []string{"{" + sel + "}"}, w.Start, w.End)
	if err != nil {
		return AppMetrics{}, err
	}
	counts := map[string]int{}
	quantiles := map[string]bool{}
	for _, ls := range sets {
		n := ls["__name__"]
		if n == "" || IsCatalogued(n) {
			continue
		}
		counts[n]++
		if ls["quantile"] != "" {
			quantiles[n] = true
		}
	}
	// A classic histogram's or summary's parts are one metric.
	byBase := map[string]*AppMetric{}
	for n, k := range counts {
		base, kind := n, ""
		switch {
		case strings.HasSuffix(n, "_bucket"):
			base, kind = strings.TrimSuffix(n, "_bucket"), "histogram"
		case strings.HasSuffix(n, "_sum") || strings.HasSuffix(n, "_count"):
			b := strings.TrimSuffix(strings.TrimSuffix(n, "_sum"), "_count")
			if counts[b+"_bucket"] > 0 || quantiles[b] {
				base = b
			}
		case quantiles[n]:
			kind = "summary"
		case strings.HasSuffix(n, "_total"):
			kind = "counter"
		}
		m := byBase[base]
		if m == nil {
			m = &AppMetric{Name: base}
			byBase[base] = m
		}
		if kind != "" && (m.Type == "" || kind == "histogram" || kind == "summary") {
			m.Type = kind
		}
		if base == n || strings.HasSuffix(n, "_bucket") {
			m.Series += k
		}
	}
	var all []AppMetric
	for _, m := range byBase {
		if search == "" || strings.Contains(strings.ToLower(m.Name), strings.ToLower(search)) {
			all = append(all, *m)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	out := AppMetrics{Total: len(all), Offset: offset, Metrics: []AppMetric{}, Cut: warn}
	if offset < 0 || offset > len(all) {
		out.Offset = 0
	}
	page := all[out.Offset:min(len(all), out.Offset+max(limit, 1))]
	var wg sync.WaitGroup
	for i := range page {
		wg.Add(1)
		go func(m *AppMetric) {
			defer wg.Done()
			md, err := c.Metadata(ctx, s, m.Name)
			if err != nil || len(md) == 0 {
				if m.Type == "" {
					m.Type = "gauge"
				}
				return
			}
			m.Help, m.Unit = md[0].Help, md[0].Unit
			if md[0].Type != "" && md[0].Type != "unknown" {
				m.Type = md[0].Type
			}
		}(&page[i])
	}
	wg.Wait()
	out.Metrics = append(out.Metrics, page...)
	return out, nil
}

// AppChart is the chart of one application metric of a target: a counter
// as a rate, a gauge as it is, a histogram as its p50, p90 and p99 (of
// either kind: classic buckets or native), a summary by its quantiles.
func AppChart(t Target, w Window, metric, kind string) (Chart, error) {
	if !appName.MatchString(metric) || IsCatalogued(metric) {
		return Chart{}, fmt.Errorf("%w: %q is not an application's metric", ErrTarget, metric)
	}
	sel, err := selectorOf(t)
	if err != nil {
		return Chart{}, err
	}
	rate := dur(w.Rate)
	by := ""
	if t.Kind == ChartWorkload {
		by = "pod"
	}
	sumBy := "sum"
	if by != "" {
		sumBy = "sum by (" + by + ")"
	}
	c := Chart{Key: "app:" + metric, Title: metric, Wide: true}
	unit := UnitCount
	switch {
	case strings.HasSuffix(metric, "_bytes") || strings.HasSuffix(metric, "_bytes_total"):
		unit = UnitBytes
	case strings.HasSuffix(metric, "_seconds") || strings.HasSuffix(metric, "_seconds_total"):
		unit = UnitSeconds
	case strings.HasSuffix(metric, "_ratio"):
		unit = UnitRatio
	}
	switch kind {
	case "counter":
		c.Subtitle = "counter · a second, the series added"
		c.Unit = UnitPerSec
		switch unit {
		case UnitBytes:
			c.Unit = UnitBytesPerSec
		case UnitSeconds:
			c.Unit = UnitVCPU
		}
		c.Lines = []Line{{Key: "rate", Name: "a second", Role: RoleUse, Main: true, By: by,
			Query: fmt.Sprintf(`%s (rate(%s{%s}[%s]))`, sumBy, metric, sel, rate)}}
	case "histogram":
		c.Subtitle = "histogram · p50, p90 and p99"
		c.Unit = unit
		for _, p := range []struct{ key, q string }{{"p50", "0.5"}, {"p90", "0.9"}, {"p99", "0.99"}} {
			classic := fmt.Sprintf(`histogram_quantile(%s, sum by (le) (rate(%s_bucket{%s}[%s])))`, p.q, metric, sel, rate)
			native := fmt.Sprintf(`histogram_quantile(%s, sum(rate(%s{%s}[%s])))`, p.q, metric, sel, rate)
			c.Lines = append(c.Lines, Line{Key: p.key, Name: p.key, Role: RoleUse, Main: true, Query: classic + " or " + native})
		}
	case "summary":
		c.Subtitle = "summary · its quantiles"
		c.Unit = unit
		c.Lines = []Line{{Key: "quantile", Name: "quantile", Role: RoleUse, Main: true, By: "quantile",
			Query: fmt.Sprintf(`max by (quantile) (%s{%s,quantile=~"0.5|0.9|0.99"})`, metric, sel)}}
	default:
		c.Subtitle = "gauge · each series as it is"
		c.Unit = unit
		c.Lines = []Line{{Key: "value", Name: "value", Role: RoleUse, Main: true, By: BySeries, Query: fmt.Sprintf(`%s{%s}`, metric, sel)}}
	}
	return c, nil
}

// BySeries tells a line's series apart by the labels in which they differ.
const BySeries = "*"

// seriesNames are the names of series in a legend: the labels in which
// they differ, "value" for one alone.
func seriesNames(series []Series) []string {
	shared := map[string]string{}
	differ := map[string]bool{}
	for i, s := range series {
		for k, v := range s.Labels {
			if i == 0 {
				shared[k] = v
			} else if shared[k] != v {
				differ[k] = true
			}
		}
		if i > 0 {
			for k := range shared {
				if _, ok := s.Labels[k]; !ok {
					differ[k] = true
				}
			}
		}
	}
	out := make([]string, len(series))
	for i, s := range series {
		var parts []string
		for k, v := range s.Labels {
			if differ[k] && k != "__name__" {
				parts = append(parts, k+"="+v)
			}
		}
		sort.Strings(parts)
		out[i] = strings.Join(parts, ", ")
		if out[i] == "" {
			out[i] = "value"
		}
	}
	return out
}
