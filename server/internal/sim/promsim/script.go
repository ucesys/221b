package promsim

import (
	"bufio"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

// A script, as the scenarios are written:
//
//	# A comment.
//	history 2h        how long before the zero the first sample is (0 unless set)
//	retention 3d      what the store keeps, if less than it keeps already
//	started 2h        the store started this long before the zero, and holds
//	                  nothing older; "started now" is a store that has just
//	                  started whenever it is asked: it holds its newest scrape
//	                  alone and says it started moments before it
//	meta fabric_connection_drops_total counter Connections to peers dropped.
//	alert FabricDrop for=1m severity=warning summary="A fabric connection dropped." : increase(fabric_connection_drops_total[2m]) > 0
//	release analytics/engine revision=41 at=-8h50m chart=engine version=4.1.0
//	load 30s
//	  fabric_connection_drops_total{namespace="analytics", pod="executor-3"} 0x239 1x60
//
// The load block is the syntax of Prometheus's own tests: one series a
// line, its values in steps of the load's interval, "_" for no sample,
// "stale" for a staleness marker, "a+bxn" for n steps from a by b. The
// first value is at the zero less the history. A script that says when the
// store started needs no load block. An alert's key=value pairs
// are its labels, except summary, description and runbook_url, which are
// its annotations; its expression follows the colon.

//go:embed scenarios/*.txt
var scenarioFiles embed.FS

// script is a parsed script, and where it runs.
type script struct {
	name      string
	zero      time.Time
	about     string
	history   time.Duration
	retention time.Duration
	// started is how long before the zero the store started, or
	// startedNow a store that has just started whenever it is asked.
	started    time.Duration
	startedNow bool
	interval   time.Duration
	meta       map[string]Metadata
	rules      []rule
	lines      []seriesLine
	// releases are its Helm releases (releases.go).
	releases []releaseLine
}

// ScenarioPods are the pods a running scenario's kube_pod_info series
// name, each as its labels, in the order the script lists them, each once:
// the simulator gives its cluster those of the scenarios running when it
// starts (sim.New).
func (p *Prometheus) ScenarioPods(name string) []map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	sc := p.loaded[name]
	if sc == nil {
		return nil
	}
	var out []map[string]string
	seen := map[string]bool{}
	for _, l := range sc.lines {
		if l.lset.Get(labels.MetricName) != "kube_pod_info" {
			continue
		}
		m := l.lset.Map()
		k := m["namespace"] + "/" + m["pod"]
		if m["namespace"] == "" || m["pod"] == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, m)
	}
	return out
}

type seriesLine struct {
	lset   labels.Labels
	values []parser.SequenceValue
}

// rule is an alerting rule of a script.
type rule struct {
	name        string
	expr        string
	parsed      parser.Expr
	hold        time.Duration
	labels      map[string]string
	annotations map[string]string
}

var annotationKeys = map[string]bool{"summary": true, "description": true, "runbook_url": true}

func parseScript(p parser.Parser, src string) (*script, error) {
	sc := &script{meta: map[string]Metadata{}}
	scan := bufio.NewScanner(strings.NewReader(src))
	scan.Buffer(make([]byte, 64*1024), 4*1024*1024)
	n := 0
	loading := false
	for scan.Scan() {
		n++
		raw := scan.Text()
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if sc.about == "" && !loading {
				sc.about = strings.TrimSpace(strings.TrimPrefix(line, "#"))
			}
			continue
		}
		fail := func(err error) error { return fmt.Errorf("line %d: %w", n, err) }
		if loading {
			if raw == line {
				return nil, fail(errors.New("a series of the load block is indented"))
			}
			lset, vals, err := p.ParseSeriesDesc(line)
			if err != nil {
				return nil, fail(err)
			}
			for _, v := range vals {
				if v.Histogram != nil {
					return nil, fail(errors.New("histograms are not supported"))
				}
			}
			sc.lines = append(sc.lines, seriesLine{lset: lset, values: vals})
			continue
		}
		word, rest, _ := strings.Cut(line, " ")
		rest = strings.TrimSpace(rest)
		switch word {
		case "history", "retention":
			d, err := model.ParseDuration(rest)
			if err != nil {
				return nil, fail(err)
			}
			if word == "history" {
				sc.history = time.Duration(d)
			} else {
				sc.retention = time.Duration(d)
			}
		case "started":
			if rest == "now" {
				sc.startedNow = true
				break
			}
			d, err := model.ParseDuration(rest)
			if err != nil || d <= 0 {
				return nil, fail(fmt.Errorf("started is how long before the zero the store started, or now: %q", rest))
			}
			sc.started = time.Duration(d)
		case "meta":
			f := strings.Fields(rest)
			if len(f) < 3 {
				return nil, fail(errors.New("meta needs a metric, a type and its help"))
			}
			sc.meta[f[0]] = Metadata{Type: f[1], Help: strings.Join(f[2:], " ")}
		case "alert":
			r, err := parseRule(p, rest)
			if err != nil {
				return nil, fail(err)
			}
			sc.rules = append(sc.rules, r)
		case "release":
			r, err := parseRelease(rest)
			if err != nil {
				return nil, fail(err)
			}
			sc.releases = append(sc.releases, r)
		case "load":
			d, err := model.ParseDuration(rest)
			if err != nil || d <= 0 {
				return nil, fail(fmt.Errorf("load needs an interval: %q", rest))
			}
			sc.interval = time.Duration(d)
			loading = true
		default:
			return nil, fail(fmt.Errorf("unknown line %q", word))
		}
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	if !loading && sc.started == 0 && !sc.startedNow {
		return nil, errors.New("no load block")
	}
	return sc, nil
}

func parseRule(p parser.Parser, s string) (rule, error) {
	head, expr, ok := strings.Cut(s, " : ")
	if !ok {
		return rule{}, errors.New("an alert needs its expression after \" : \"")
	}
	words, err := splitQuoted(head)
	if err != nil {
		return rule{}, err
	}
	if len(words) == 0 {
		return rule{}, errors.New("an alert needs a name")
	}
	r := rule{name: words[0], expr: strings.TrimSpace(expr), labels: map[string]string{}, annotations: map[string]string{}}
	for _, w := range words[1:] {
		k, v, ok := strings.Cut(w, "=")
		if !ok {
			return rule{}, fmt.Errorf("%q is not key=value", w)
		}
		switch {
		case k == "for":
			d, err := model.ParseDuration(v)
			if err != nil {
				return rule{}, err
			}
			r.hold = time.Duration(d)
		case annotationKeys[k]:
			r.annotations[k] = v
		default:
			r.labels[k] = v
		}
	}
	if r.parsed, err = p.ParseExpr(r.expr); err != nil {
		return rule{}, err
	}
	return r, nil
}

// splitQuoted splits on spaces, keeping a "quoted value" whole.
func splitQuoted(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			// Find the closing quote, minding escapes.
			j := i + 1
			for ; j < len(s); j++ {
				if s[j] == '\\' {
					j++
					continue
				}
				if s[j] == '"' {
					break
				}
			}
			if j >= len(s) {
				return nil, errors.New("an unclosed quote")
			}
			v, err := strconv.Unquote(s[i : j+1])
			if err != nil {
				return nil, err
			}
			cur.WriteString(v)
			i = j
			inQuote = true
		case unicode.IsSpace(rune(c)):
			if cur.Len() > 0 || inQuote {
				out = append(out, cur.String())
				cur.Reset()
				inQuote = false
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 || inQuote {
		out = append(out, cur.String())
	}
	return out, nil
}

// build makes the script's series, anchored at its zero.
func (sc *script) build(p *Prometheus) []*series {
	start := sc.zero.Add(-sc.history).UnixMilli()
	step := sc.interval.Milliseconds()
	out := make([]*series, 0, len(sc.lines))
	for _, l := range sc.lines {
		s := &series{lset: p.withCluster(l.lset), owner: sc.name}
		for i, v := range l.values {
			if v.Omitted {
				continue
			}
			s.ts = append(s.ts, start+int64(i)*step)
			s.vs = append(s.vs, v.Value)
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return labels.Compare(out[i].lset, out[j].lset) < 0 })
	return out
}

// ScenarioNames lists the built-in scenarios.
func ScenarioNames() []string {
	ents, _ := fs.ReadDir(scenarioFiles, "scenarios")
	var out []string
	for _, e := range ents {
		out = append(out, strings.TrimSuffix(e.Name(), ".txt"))
	}
	sort.Strings(out)
	return out
}

// SeriesScenarios are the scenarios that add series and leave the store
// itself as it is: the built-in ones less those that say when the store
// started, which make every other series young too. They are what
// -prometheus-scenarios all starts.
func SeriesScenarios() []string {
	var out []string
	for _, n := range ScenarioNames() {
		src, _ := scenarioSource(n)
		if sc, err := parseScript(parser.NewParser(parser.Options{}), src); err == nil && sc.started == 0 && !sc.startedNow {
			out = append(out, n)
		}
	}
	return out
}

// ScenarioAbout is a scenario's first comment line: what it is.
func ScenarioAbout(name string) string {
	src, ok := scenarioSource(name)
	if !ok {
		return ""
	}
	for _, l := range strings.Split(src, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "#") {
			return strings.TrimSpace(strings.TrimPrefix(l, "#"))
		}
	}
	return ""
}

func scenarioSource(name string) (string, bool) {
	if name == "" || strings.ContainsAny(name, "/\\.") {
		return "", false
	}
	b, err := scenarioFiles.ReadFile(path.Join("scenarios", name+".txt"))
	if err != nil {
		return "", false
	}
	return string(b), true
}
