package profiles

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// --- A part larger than one answer, read in pieces (MX-48) ---
//
// The store's client keeps 1,000 series and 250,000 points of an answer,
// two weeks of some 60 pods, and reads none of one past 32 MiB, two weeks
// of some 300. A part that fits is asked in one query. One
// that does not is read object by object set (a shard), every pod of an
// object in the same one; and a shard from its first moment to its last,
// a slice of time after another, every series of the shard held at once
// for that slice. A workload's value at a moment is the median of its
// pods' then, so each slice is pooled and dropped, and what comes out is
// what the whole would have given. Nothing is worked out from some of an
// object's series.

const (
	// piecePoints and pieceSeries are what one query of a piece is planned
	// to answer: a little under what the store's client keeps.
	piecePoints = 240_000
	pieceSeries = 900
	// maxPooled is the most points of its objects' pooled series a shard
	// may come to. With the slice being read they stay within maxPoints.
	maxPooled = 3 * piecePoints
	// maxQuery is the longest query asked, as its URL carries it: the
	// client refuses a request of 8 KiB, and narrows the query itself.
	maxQuery = 6 << 10
	// maxSplits bounds how often the names of an answer are split.
	maxSplits = 16
)

// cutShort says how the store's caps cut an answer; "" when they did not.
// Native histograms left out are said by the same list, and cut nothing
// that narrower questions would bring.
func cutShort(res metrics.Result) string {
	var out []string
	for _, c := range res.Cut {
		if !strings.Contains(c, "native histogram") {
			out = append(out, c)
		}
	}
	return strings.Join(out, "; ")
}

// narrow adds matchers to every selector of a query; none leaves it as it
// is written.
func narrow(query string, ms ...*labels.Matcher) (string, error) {
	if len(ms) == 0 {
		return query, nil
	}
	expr, err := promParser.ParseExpr(query)
	if err != nil {
		return "", fmt.Errorf("the query %q is not PromQL: %w", query, err)
	}
	parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
		if vs, ok := n.(*parser.VectorSelector); ok {
			vs.LabelMatchers = append(vs.LabelMatchers, ms...)
		}
		return nil
	})
	return expr.String(), nil
}

// askWhole asks a query at a moment and gives its whole answer to fold,
// in as many pieces as the store's caps need: an answer they cut is asked
// again by parts of the label's values, whose names need not be known.
// Where one value alone has more series than an answer keeps, its answer
// is given as short, and kept and of count its series.
func askWhole(ctx context.Context, q firetest.Querier, query, label string, at time.Time, fold func(list []metrics.Series, short bool)) (kept, of int, err error) {
	return askParts(ctx, q, query, label, at, func(text string) (metrics.Result, error) { return q.Query(ctx, text, at) }, fold)
}

// askParts is askWhole for a question of any form: one asks a text.
func askParts(ctx context.Context, q firetest.Querier, query, label string, at time.Time, one func(text string) (metrics.Result, error), fold func(list []metrics.Series, short bool)) (kept, of int, err error) {
	var ask func(ms []*labels.Matcher, depth int) error
	ask = func(ms []*labels.Matcher, depth int) error {
		text, err := narrow(query, ms...)
		if err != nil {
			return err
		}
		res, err := one(text)
		if err != nil {
			return err
		}
		why := cutShort(res)
		if why == "" {
			fold(res.Series, false)
			return nil
		}
		total, err := q.Query(ctx, "count("+text+")", at)
		if err != nil {
			return err
		}
		n := len(res.Series)
		if len(total.Series) > 0 && len(total.Series[0].Points) > 0 {
			n = max(n, int(total.Series[0].Points[0].V))
		}
		names := map[string]int{}
		for _, s := range res.Series {
			names[s.Labels[label]]++
		}
		parts := split(label, names, n*5/(4*max(len(res.Series), 1))+1)
		if parts == nil {
			fold(res.Series, true)
			kept, of = kept+len(res.Series), of+n
			return nil
		}
		if depth == maxSplits {
			return fmt.Errorf("the store's answer was cut: %s", why)
		}
		for _, p := range parts {
			if err := ask(append(slices.Clone(ms), p), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	err = ask(nil, 0)
	return kept, of, err
}

// maxLook is the most points a lane's look holds of one question: some
// 6,900 pods over a day at 5 minutes.
const maxLook = 2_000_000

// errEnough stops a question whose answers hold maxLook points.
var errEnough = errors.New("enough points")

// Whole asks a query at a moment, and WholeRange over a window, and answer
// every series of it, in as many pieces as the store's caps need, for the
// lanes' looks at a namespace past one answer (MX-48). The label is what
// tells its series apart (pod, instance). short says, in words, what could
// not be read; "" when all was.
func Whole(ctx context.Context, q firetest.Querier, query, label string, at time.Time) (list []metrics.Series, short string, err error) {
	return whole(ctx, q, query, label, at, func(text string) (metrics.Result, error) { return q.Query(ctx, text, at) })
}

// WholeRange is Whole over a window.
func WholeRange(ctx context.Context, q firetest.Querier, query, label string, r metrics.Range) (list []metrics.Series, short string, err error) {
	return whole(ctx, q, query, label, r.End, func(text string) (metrics.Result, error) { return q.QueryRange(ctx, text, r) })
}

func whole(ctx context.Context, q firetest.Querier, query, label string, at time.Time, one func(text string) (metrics.Result, error)) ([]metrics.Series, string, error) {
	var list []metrics.Series
	points := 0
	kept, of, err := askParts(ctx, q, query, label, at, func(text string) (metrics.Result, error) {
		if points >= maxLook {
			return metrics.Result{}, errEnough
		}
		return one(text)
	}, func(some []metrics.Series, _ bool) {
		list = append(list, some...)
		for _, s := range some {
			points += len(s.Points)
		}
	})
	switch {
	case errors.Is(err, errEnough):
		return list, fmt.Sprintf("only the first %d series, %d points, were read", len(list), points), nil
	case err != nil:
		return nil, "", err
	case of > kept:
		return list, fmt.Sprintf("%d of the %d series of one %s are left out", of-kept, of, label), nil
	}
	return list, "", nil
}

// split parts a label's values in up to k, by one character of the value
// counted from its end, where the values seen (each with its series) part
// most evenly: pods' names begin alike and end apart. The last part is
// every value the others are not, so that together they are all of them,
// those not seen included, each once. Nil where the values seen are one.
func split(label string, seen map[string]int, k int) []*labels.Matcher {
	if len(seen) < 2 {
		return nil
	}
	k = max(k, 2)
	total := 0
	names := make(map[string][]rune, len(seen))
	for n, w := range seen {
		names[n] = []rune(n)
		total += w
	}
	var best [][]rune
	least, at := math.MaxInt, 0
	for pos := 0; ; pos++ {
		weight, short, shorter := map[rune]int{}, 0, 0
		for n, w := range seen {
			if r := names[n]; len(r) > pos {
				weight[r[len(r)-1-pos]] += w
			} else {
				short, shorter = short+w, shorter+1
			}
		}
		if shorter == len(seen) {
			break
		}
		if len(weight) < 2 && shorter == 0 {
			continue
		}
		chars := make([]rune, 0, len(weight))
		for c := range weight {
			chars = append(chars, c)
		}
		slices.SortFunc(chars, func(a, b rune) int {
			if weight[a] != weight[b] {
				return weight[b] - weight[a]
			}
			return int(a - b)
		})
		// The first bin is the one the others are not; it has the values
		// too short for the position.
		bins, load := make([][]rune, k), make([]int, k)
		load[0] = short
		for _, c := range chars {
			i := 0
			for j := range load {
				if load[j] < load[i] {
					i = j
				}
			}
			bins[i], load[i] = append(bins[i], c), load[i]+weight[c]
		}
		if most := slices.Max(load); most < least {
			best, least, at = bins, most, pos
		}
		if least*k <= total+total/5 {
			break
		}
	}
	tail := ""
	if at > 0 {
		tail = fmt.Sprintf(".{%d}", at)
	}
	var out []*labels.Matcher
	var all []rune
	for _, bin := range best[1:] {
		if len(bin) > 0 {
			out = append(out, labels.MustNewMatcher(labels.MatchRegexp, label, ".*"+class(bin)+tail))
			all = append(all, bin...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return append(out, labels.MustNewMatcher(labels.MatchNotRegexp, label, ".*"+class(all)+tail))
}

// class is a regular expression of one of some characters.
func class(chars []rune) string {
	chars = slices.Clone(chars)
	slices.Sort(chars)
	var b strings.Builder
	b.WriteByte('[')
	for _, c := range chars {
		if strings.ContainsRune(`\]^-[`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	b.WriteByte(']')
	return b.String()
}

// cover is a regular expression that every name of in matches and none of
// out does, as short as their beginnings allow; "" when out is empty, and
// nothing needs to be narrowed.
func cover(in, out []string) string {
	in, out = uniqueSorted(in), uniqueSorted(out)
	if len(out) == 0 {
		return ""
	}
	var whole, starts []string
	// Every name given begins with the same n bytes.
	var walk func(in, out []string, n int)
	walk = func(in, out []string, n int) {
		if len(in) == 0 {
			return
		}
		if len(out) == 0 {
			starts = append(starts, regexp.QuoteMeta(in[0][:n]))
			return
		}
		if len(in[0]) == n {
			whole = append(whole, regexp.QuoteMeta(in[0]))
			in = in[1:]
		}
		for len(in) > 0 {
			_, w := utf8.DecodeRuneInString(in[0][n:])
			begin := in[0][:n+w]
			i := begins(in, 0, begin)
			from := sort.SearchStrings(out, begin)
			walk(in[:i], out[from:begins(out, from, begin)], n+w)
			in = in[i:]
		}
	}
	walk(in, out, 0)
	if len(starts) > 0 {
		s := strings.Join(starts, "|")
		if len(starts) > 1 {
			s = "(?:" + s + ")"
		}
		whole = append(whole, s+".*")
	}
	return strings.Join(whole, "|")
}

// begins is the end of the sorted names from i on that begin so.
func begins(names []string, i int, so string) int {
	for i < len(names) && strings.HasPrefix(names[i], so) {
		i++
	}
	return i
}

// target is an object to read, and its series' names: a workload's pods,
// a claim, a node's instances.
type target struct {
	key, namespace string
	names          []string
}

// shard is a set of objects read together, with each query's matchers.
type shard struct {
	// objects are those it is of; nil is every one the answers have.
	objects map[string]bool
	// names is how many names its series have; filters what each query is
	// narrowed by, together all of them.
	names   int
	filters [][]*labels.Matcher
}

// everything is a query asked as it is written.
func everything() *shard { return &shard{names: 1, filters: [][]*labels.Matcher{nil}} }

// pooledObject is an object as its series are pooled.
type pooledObject struct {
	obj firetest.Object
	// points are its pooled series; samples how many points its series
	// hold, and series which they are.
	points  []metrics.Point
	samples int
	series  map[string]struct{}
	// first is the least of its series' keys, and address that series'.
	first, address string
	// recent are its series' names that reach into the last day.
	recent []string
}

// part is one part of a pass as it is read.
type part struct {
	r *run
	// by is what its series are labelled by; namespace the one it asks,
	// "" where it asks them all.
	by, namespace string
	// everyPod says any pod of the namespace may have the series: they are
	// then those its owners name, and are not listed from the store again.
	everyPod bool
	// query is its history's, at the pass's step.
	query string
	// fill is the share of the history a name has points in, as the answer
	// that was cut shows.
	fill float64
	// large says it is read in pieces. known are then all the names its
	// answers may have, by namespace, targets its objects by key, and
	// firsts the least series' key of each object that had any.
	large   bool
	known   map[string][]string
	targets map[string]target
	firsts  map[string]string
	// longest is the most points over time one query may ask, once the
	// store did not answer a longer one in time; 0 for any.
	longest int
}

// steps is how many points the history has.
func (r *run) steps() int { return int(r.to.Sub(r.from)/Step) + 1 }

// each reads the part's history and gives its objects to use, pooled: all
// at once where one answer holds them, else a shard at a time.
func (p *part) each(ctx context.Context, use func(sh *shard, objs []*pooledObject) error) error {
	r := p.r
	res, err := r.q.QueryRange(ctx, p.query, metrics.Range{Start: r.from, End: r.to, Step: Step})
	switch {
	case err == nil && len(res.Cut) == 0:
		sh := everything()
		pl := p.pool(sh)
		if err := pl.add(ctx, res.Series); err != nil || len(pl.order) == 0 {
			return err
		}
		p.holding(pl.points() + samples(res.Series))
		return use(sh, pl.order)
	case err == nil && cutShort(res) == "":
		return fmt.Errorf("the store's answer was cut: %s", strings.Join(res.Cut, "; "))
	case err != nil && !bodyTooLarge(err):
		if !p.tooSlow(ctx, err, r.steps()) {
			return err
		}
	}
	p.fill = fillOf(res.Series, r.steps())
	res = metrics.Result{}
	p.large, p.firsts = true, map[string]string{}
	shards, err := p.plan(ctx)
	if err != nil {
		return err
	}
	for _, sh := range shards {
		pl := p.pool(sh)
		if err := p.read(ctx, p.query, sh, maxPoints-len(sh.objects)*r.steps(), func(list []metrics.Series) error {
			err := pl.add(ctx, list)
			p.holding(pl.points() + samples(list))
			return err
		}); err != nil {
			return err
		}
		for _, o := range pl.order {
			p.firsts[keyText(o.obj)] = o.first
		}
		if len(pl.order) > 0 {
			if err := use(sh, pl.order); err != nil {
				return err
			}
		}
	}
	return nil
}

// inOrder puts what came of a part read in pieces in the order the whole
// answer has: by its series' labels.
func inOrder[T any](p *part, out []T, key func(T) string) {
	if p.large {
		slices.SortStableFunc(out, func(a, b T) int { return strings.Compare(p.firsts[key(a)], p.firsts[key(b)]) })
	}
}

// tooSlow says a query over n points was cut off at the store's time limit
// while the pass still has time: one a quarter as long may be answered, and
// none of the part is longer from then on. A part is let off once, so that
// a store that answers nothing does not use up the pass.
func (p *part) tooSlow(ctx context.Context, err error, n int) bool {
	var late *metrics.TimeoutError
	if ctx.Err() != nil || p.longest > 0 || !errors.As(err, &late) {
		return false
	}
	p.longest = max(n/4, 1)
	return true
}

// bodyTooLarge says the client did not read an answer for its size: the
// store sends what the client's caps would have cut.
func bodyTooLarge(err error) bool {
	var refused *metrics.StoreError
	return errors.As(err, &refused) && refused.TooLarge
}

// fillOf is the share of the history a series has points in, from an
// answer that was cut: its last series may be there in part.
func fillOf(list []metrics.Series, steps int) float64 {
	if len(list) > 1 {
		list = list[:len(list)-1]
	}
	if len(list) == 0 {
		return 1
	}
	return min(max(float64(samples(list))/float64(len(list)*steps), 1/float64(steps)), 1)
}

// holding tells the tests how many points the part holds at once.
func (p *part) holding(points int) {
	if f := p.r.p.holding; f != nil {
		f(points)
	}
}

// plan finds the part's objects and their names, and shards them.
func (p *part) plan(ctx context.Context) ([]*shard, error) {
	r := p.r
	type name struct{ namespace, name string }
	var names []name
	nodes := map[string]string{}
	switch {
	case p.everyPod:
		// Every pod the namespace had: those of no workload too, whose
		// series the queries leave out.
		pods, err := r.pods(ctx, p.namespace)
		if err != nil {
			return nil, err
		}
		for _, pod := range pods {
			names = append(names, name{p.namespace, pod})
		}
	default:
		q, err := Over(p.query, "last_over_time", r.to.Sub(r.from)+Step)
		if err != nil {
			return nil, err
		}
		kept, of, err := askWhole(ctx, r.q, q, p.by, r.to, func(list []metrics.Series, _ bool) {
			for _, s := range list {
				names = append(names, name{s.Labels["namespace"], s.Labels[p.by]})
				if p.by == ByInstance {
					names[len(names)-1].namespace = ""
					nodes[s.Labels[p.by]] = s.Labels["node"]
				}
			}
		})
		if err != nil {
			return nil, err
		}
		if of > kept {
			return nil, fmt.Errorf("%d of its %d series could be listed, and not every object's", kept, of)
		}
	}
	p.known, p.targets = map[string][]string{}, map[string]target{}
	for _, n := range names {
		p.known[n.namespace] = append(p.known[n.namespace], n.name)
	}
	for ns, list := range p.known {
		p.known[ns] = uniqueSorted(list)
		for _, n := range p.known[ns] {
			obj, ok, err := r.objectOf(ctx, p.by, map[string]string{"namespace": ns, p.by: n, "node": nodes[n]})
			if err != nil {
				return nil, err
			}
			if ok {
				k := keyText(obj)
				t := p.targets[k]
				t.key, t.namespace, t.names = k, ns, append(t.names, n)
				p.targets[k] = t
			}
		}
	}
	all := make([]target, 0, len(p.targets))
	for _, t := range p.targets {
		all = append(all, t)
	}
	return p.shards(all), nil
}

// shards puts objects in as few shards as the points they come to allow,
// those of small namespaces together.
func (p *part) shards(list []target) []*shard {
	slices.SortFunc(list, func(a, b target) int {
		if c := strings.Compare(a.namespace, b.namespace); c != 0 {
			return c
		}
		return strings.Compare(a.names[0], b.names[0])
	})
	room := max(1, maxPooled/p.r.steps())
	var out []*shard
	// together are the small namespaces of the last shard.
	var together []string
	for len(list) > 0 {
		ns := list[0].namespace
		n := slices.IndexFunc(list, func(t target) bool { return t.namespace != ns })
		if n < 0 {
			n = len(list)
		}
		here := list[:n]
		list = list[n:]
		if size := len(p.known[ns]); p.namespace == "" && ns != "" && size <= pieceSeries && n <= room {
			nss := append(slices.Clone(together), ns)
			ms := []*labels.Matcher{oneOf("namespace", nss)}
			if len(together) == 0 || out[len(out)-1].names+size > pieceSeries || len(out[len(out)-1].objects)+n > room || !p.fits(ms) {
				nss, ms = []string{ns}, []*labels.Matcher{oneOf("namespace", []string{ns})}
				out = append(out, &shard{objects: map[string]bool{}})
			}
			sh := out[len(out)-1]
			for _, t := range here {
				sh.objects[t.key] = true
			}
			sh.names, sh.filters, together = sh.names+size, [][]*labels.Matcher{ms}, nss
			continue
		}
		together = nil
		for _, some := range chunked(here, room) {
			out = append(out, p.shardsOf(ns, some)...)
		}
	}
	return out
}

// shardsOf is one shard of a namespace's objects, or more where its
// queries would be too long.
func (p *part) shardsOf(ns string, list []target) []*shard {
	sh := &shard{objects: map[string]bool{}}
	var names []string
	for _, t := range list {
		sh.objects[t.key] = true
		names = append(names, t.names...)
	}
	sh.names = len(names)
	sh.filters = p.filters(ns, names, pieceSeries)
	if len(list) > 1 && len(sh.filters) > (len(names)+pieceSeries-1)/pieceSeries {
		half := len(list) / 2
		return append(p.shardsOf(ns, list[:half]), p.shardsOf(ns, list[half:])...)
	}
	return []*shard{sh}
}

// filters narrow the part's query to some names of a namespace, and to no
// other known, as many times as an answer's series and a query's length
// need: at most most names each.
func (p *part) filters(ns string, names []string, most int) [][]*labels.Matcher {
	var out [][]*labels.Matcher
	var add func(some []string)
	add = func(some []string) {
		var ms []*labels.Matcher
		if ns != "" && p.namespace == "" {
			ms = append(ms, labels.MustNewMatcher(labels.MatchEqual, "namespace", ns))
		}
		if c := cover(some, without(p.known[ns], some)); c != "" {
			ms = append(ms, labels.MustNewMatcher(labels.MatchRegexp, p.by, c))
		}
		if len(some) > 1 && !p.fits(ms) {
			add(some[:len(some)/2])
			add(some[len(some)/2:])
			return
		}
		out = append(out, ms)
	}
	for _, some := range chunked(uniqueSorted(names), most) {
		add(some)
	}
	return out
}

// fits says the part's query may be asked with matchers.
func (p *part) fits(ms []*labels.Matcher) bool { return fits(p.query, ms) }

func fits(query string, ms []*labels.Matcher) bool {
	q, err := narrow(query, ms...)
	return err == nil && len(url.QueryEscape(q)) <= maxQuery
}

func oneOf(label string, values []string) *labels.Matcher {
	if len(values) == 1 {
		return labels.MustNewMatcher(labels.MatchEqual, label, values[0])
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = regexp.QuoteMeta(v)
	}
	return labels.MustNewMatcher(labels.MatchRegexp, label, strings.Join(quoted, "|"))
}

// without are the sorted names less some.
func without(names, some []string) []string {
	out := make([]string, 0, len(names))
	gone := make(map[string]bool, len(some))
	for _, n := range some {
		gone[n] = true
	}
	for _, n := range names {
		if !gone[n] {
			out = append(out, n)
		}
	}
	return out
}

// read asks a query over the history for a shard and gives its answers to
// fold a slice of time after another, every series of a slice at once and
// at most room points. How long a slice is follows what the last one
// held; one the store's caps cut, or that holds too much, is asked again
// shorter.
func (p *part) read(ctx context.Context, query string, sh *shard, room int, fold func([]metrics.Series) error) error {
	texts := make([]string, len(sh.filters))
	for i, ms := range sh.filters {
		var err error
		if texts[i], err = narrow(query, ms...); err != nil {
			return err
		}
	}
	total := p.r.steps()
	fill := p.fill
	if fill <= 0 {
		fill = 1
	}
	n := int(float64(min(room, len(texts)*piecePoints)) / max(float64(sh.names)*fill, 1))
	for at := 0; at < total; {
		left := total - at
		n = min(max(n, 1), left)
		if p.longest > 0 {
			n = min(n, p.longest)
		}
		// The rest in slices of one length, so that none is a crumb.
		n = (left + (left+n-1)/n - 1) / ((left + n - 1) / n)
		series, most, err := p.slice(ctx, texts, at, n, room)
		var large *tooLarge
		switch {
		case errors.As(err, &large):
			if n <= max(1, int(minPiece/Step)) {
				return err
			}
			n /= 2
			continue
		case err != nil && p.tooSlow(ctx, err, n):
			continue
		case err != nil:
			return err
		}
		if err := fold(series); err != nil {
			return err
		}
		at += n
		next := 2 * n
		if held := samples(series); held > 0 {
			next = min(next, int(float64(n)*min(float64(room)/float64(held), piecePoints/float64(most))))
		}
		n = next
	}
	return nil
}

// tooLarge is a piece the store's caps cut, or that holds too many points.
type tooLarge struct{ why string }

func (e *tooLarge) Error() string { return "the store's answer was cut: " + e.why }

// slice asks each query over n of the history's points from at on, and
// says how many points the largest answer has.
func (p *part) slice(ctx context.Context, texts []string, at, n, room int) (out []metrics.Series, most int, err error) {
	from := p.r.from.Add(time.Duration(at) * Step)
	to := from.Add(time.Duration(n-1) * Step)
	if n == 1 {
		// A range ends after it begins: this one ends before its second point.
		to = from.Add(Step / 2)
	}
	held := 0
	for _, text := range texts {
		res, err := p.r.q.QueryRange(ctx, text, metrics.Range{Start: from, End: to, Step: Step})
		if bodyTooLarge(err) {
			return nil, 0, &tooLarge{err.Error()}
		}
		if err != nil {
			return nil, 0, err
		}
		if why := cutShort(res); why != "" {
			return nil, 0, &tooLarge{why}
		}
		if len(res.Cut) > 0 {
			return nil, 0, fmt.Errorf("the store's answer was cut: %s", strings.Join(res.Cut, "; "))
		}
		got := samples(res.Series)
		if held += got; held > room {
			return nil, 0, &tooLarge{fmt.Sprintf("its series hold more than %d points at once", room)}
		}
		most = max(most, got)
		out = append(out, res.Series...)
	}
	return out, most, nil
}

// pool is a shard's objects as their slices come in.
type pool struct {
	p     *part
	sh    *shard
	order []*pooledObject
	at    map[string]*pooledObject
}

func (p *part) pool(sh *shard) *pool { return &pool{p: p, sh: sh, at: map[string]*pooledObject{}} }

// points is how many points its objects' pooled series hold so far.
func (pl *pool) points() int {
	n := 0
	for _, o := range pl.order {
		n += len(o.points)
	}
	return n
}

// add pools a slice: all the shard's series over one span after the last.
func (pl *pool) add(ctx context.Context, list []metrics.Series) error {
	groups, err := pl.p.r.group(ctx, pl.p.by, list)
	if err != nil {
		return err
	}
	day := pl.p.r.to.Add(-CycleWindow - 2*Step)
	for _, g := range groups {
		k := keyText(g.obj)
		if pl.sh.objects != nil && !pl.sh.objects[k] {
			continue
		}
		o := pl.at[k]
		if o == nil {
			o = &pooledObject{obj: g.obj, series: map[string]struct{}{}}
			if pl.p.large {
				o.points = make([]metrics.Point, 0, pl.p.r.steps())
			}
			pl.at[k], pl.order = o, append(pl.order, o)
		}
		o.points = append(o.points, Pool(g.series)...)
		for _, s := range g.series {
			sk := seriesKey(s.Labels)
			o.series[sk] = struct{}{}
			if o.first == "" || sk < o.first {
				o.first, o.address = sk, hostOf(s.Labels["instance"])
			}
			o.samples += len(s.Points)
			if n := len(s.Points); n > 0 && !s.Points[n-1].T.Before(day) {
				o.recent = append(o.recent, s.Labels[pl.p.by])
			}
		}
	}
	return nil
}
