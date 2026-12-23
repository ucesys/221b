package profiles

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/stats"
)

// --- How a pass shares its places and its time (MX-43) ---
//
// Two limits end a pass early: the cap of profiles a cluster, and the
// pass's time. Under a fixed order either would leave out the same last
// namespaces night after night. So the cap is dealt to the namespaces in
// turns, and the parts a pass did not reach go first in the next.

// PartKey names a part of a pass on a cluster: what its profiles are
// watched for, the catalogue's item or the signature's metric, and the
// namespace.
type PartKey struct {
	// WatchedFor is one of stats' Watched constants.
	WatchedFor string
	// CatalogueKey is the item's ("" for the others), Metric a signature's
	// name or selector ("" for the others).
	CatalogueKey string
	Metric       string
	// Namespace is the one the part asks; "" for a node's item, and for a
	// signature that applies to every namespace.
	Namespace string
}

func (t *task) key() PartKey {
	switch {
	case t.item != nil:
		return PartKey{WatchedFor: stats.WatchedCatalogue, CatalogueKey: t.item.Key, Namespace: t.namespace}
	case t.signature != nil:
		return PartKey{WatchedFor: stats.WatchedSignature, Metric: t.signature.Metric, Namespace: t.signature.Namespace}
	}
	return PartKey{WatchedFor: stats.WatchedNamespace, Namespace: t.namespace}
}

// missed says the part gave no answer in this pass, whether it was not
// reached or could not be read: its profiles are as they were.
func (t *task) missed() bool { return t.unreached || t.err != nil }

// inTurn is the order a pass asks its parts in: the least recently asked
// first, one never asked before any other, and the cap's order among
// those asked in the same pass. A part that failed was asked: one that
// always fails waits its turn and never keeps the others from theirs.
func inTurn(tasks []*task, asked map[PartKey]time.Time) []*task {
	out := slices.Clone(tasks)
	slices.SortStableFunc(out, func(a, b *task) int { return asked[a.key()].Compare(asked[b.key()]) })
	return out
}

// askedAfter is when each part was last asked, once the pass that began
// at now has ended. A part the budget cut short was not asked, and goes
// first in the next pass, where it has the whole budget; cut again there,
// it was asked, so that parts too large for any budget let the others
// have their turn.
func askedAfter(tasks []*task, asked map[PartKey]time.Time, now time.Time) map[PartKey]time.Time {
	out := make(map[PartKey]time.Time, len(tasks))
	for _, t := range tasks {
		switch {
		case !t.unreached, t.wholeBudget:
			out[t.key()] = now
		default:
			if at, ok := asked[t.key()]; ok {
				out[t.key()] = at
			}
		}
	}
	return out
}

// Kept is a profile a cluster has: what it is of, and its row.
type Kept struct {
	// ID is series_profile_id.
	ID string
	// WatchedFor, CatalogueKey, Metric, ObjectKind, Namespace and Name are
	// the profile's.
	WatchedFor, CatalogueKey, Metric, ObjectKind, Namespace, Name string
}

func (k Kept) key(cluster string) profileKey {
	return profileKey{cluster, k.CatalogueKey, k.Metric, k.ObjectKind, k.Namespace, k.Name}
}

// holders finds the part that renews a profile already kept, among those
// that gave no answer in this pass.
type holders struct {
	byItem, byNamespace map[[2]string]*task
	byMetric            map[string][]*task
}

func holdersOf(tasks []*task) holders {
	h := holders{byItem: map[[2]string]*task{}, byNamespace: map[[2]string]*task{}, byMetric: map[string][]*task{}}
	for _, t := range tasks {
		if !t.missed() {
			continue
		}
		switch {
		case t.item != nil:
			h.byItem[[2]string{t.item.Key, t.namespace}] = t
		case t.signature != nil:
			if _, name, err := selectorOf(*t.signature); err == nil {
				h.byMetric[name] = append(h.byMetric[name], t)
			}
		default:
			h.byNamespace[[2]string{"", t.namespace}] = t
		}
	}
	return h
}

func (h holders) of(k Kept) *task {
	switch k.WatchedFor {
	case stats.WatchedCatalogue:
		// A node's item has no namespace, nor has its profile.
		return h.byItem[[2]string{k.CatalogueKey, k.Namespace}]
	case stats.WatchedSignature:
		for _, t := range h.byMetric[k.Metric] {
			if t.signature.Namespace == "" || t.signature.Namespace == k.Namespace {
				return t
			}
		}
		return nil
	}
	return h.byNamespace[[2]string{"", k.Namespace}]
}

// place is one profile that wants a place under the cap: one just worked
// out, or one kept from before whose part gave no answer tonight.
type place struct {
	key     profileKey
	profile *stats.Profile // nil for one kept from before
	id      string         // its row's, for one kept from before
}

// shared is what a pass keeps.
type shared struct {
	// write are the profiles worked out that have a place; capped counts
	// those that have none.
	write  []stats.Profile
	capped int
	// notRenewed are the rows this pass passed over: of an object, a
	// signature or a namespace no longer there, or beyond the cap. One
	// whose part gave no answer is not among them.
	notRenewed []string
}

// share deals the cluster's places out (MX-43): the nodes' first; then
// the claims' and workloads', to each namespace in turn; then the metrics
// signatures name, to each signature in turn; then the watched
// namespaces' constant series, to each namespace in turn. A profile whose
// part gave no answer holds its place as it is.
func share(cluster string, tasks []*task, kept []Kept, limit int) shared {
	held := map[*task][]Kept{}
	h := holdersOf(tasks)
	for _, k := range kept {
		if t := h.of(k); t != nil {
			held[t] = append(held[t], k)
		}
	}
	var nodes []place
	var objects, signed, constant deal
	for i, t := range tasks {
		var mine []place
		if t.missed() {
			for _, k := range held[t] {
				mine = append(mine, place{key: k.key(cluster), id: k.ID})
			}
		} else {
			for j := range t.out {
				p := &t.out[j]
				p.Object.Cluster = cluster
				mine = append(mine, place{key: keyOf(*p), profile: p})
			}
		}
		switch {
		case t.item != nil && !t.item.Namespaced():
			nodes = append(nodes, mine...)
		case t.item != nil:
			objects.add(t.namespace, mine)
		case t.signature != nil:
			signed.add(fmt.Sprint(i), mine)
		default:
			constant.add(t.namespace, mine)
		}
	}
	var out shared
	taken := map[profileKey]int{} // its index in out.write; -1 for one held
	renewed := map[profileKey]bool{}
	for _, p := range slices.Concat(nodes, objects.inTurns(), signed.inTurns(), constant.inTurns()) {
		at, again := taken[p.key]
		switch {
		case again && p.profile != nil && at >= 0:
			// The same metric on the same object, for another reason: the
			// later one is kept, on the one place it has.
			out.write[at] = *p.profile
		case again && p.profile != nil:
			taken[p.key] = len(out.write)
			out.write = append(out.write, *p.profile)
		case again:
		case len(taken) >= limit:
			if p.profile != nil {
				out.capped++
			}
		case p.profile != nil:
			taken[p.key] = len(out.write)
			out.write = append(out.write, *p.profile)
		default:
			taken[p.key] = -1
		}
	}
	for k := range taken {
		renewed[k] = true
	}
	for _, k := range kept {
		if !renewed[k.key(cluster)] {
			out.notRenewed = append(out.notRenewed, k.ID)
		}
	}
	return out
}

// deal is what each of some takers has, dealt one at a time.
type deal struct {
	order []string
	by    map[string][]place
}

func (d *deal) add(taker string, list []place) {
	if d.by == nil {
		d.by = map[string][]place{}
	}
	if _, ok := d.by[taker]; !ok {
		d.order = append(d.order, taker)
	}
	d.by[taker] = append(d.by[taker], list...)
}

// inTurns is the first of each taker, then the second of each, and so on.
func (d *deal) inTurns() []place {
	var out []place
	for i := 0; ; i++ {
		n := len(out)
		for _, t := range d.order {
			if list := d.by[t]; i < len(list) {
				out = append(out, list[i])
			}
		}
		if len(out) == n {
			return out
		}
	}
}

// partsSaid is how many parts that could not be read a pass names; the
// rest are counted.
const partsSaid = 5

// whyPartial says why a pass was not whole: the parts its time did not
// reach, those that could not be read, and the answers that stayed cut.
func whyPartial(tasks []*task, shorts []Short, budget time.Duration) string {
	unreached := 0
	var failed []string
	for _, t := range tasks {
		switch {
		case t.unreached:
			unreached++
		case t.err != nil:
			failed = append(failed, t.name()+": "+t.err.Error())
		}
	}
	var out []string
	if unreached > 0 {
		out = append(out, fmt.Sprintf("the time budget of %s ended: %d of %d parts were not reached, and the next pass begins with them", budgetText(budget), unreached, len(tasks)))
	}
	if more := len(failed) - partsSaid; more > 0 {
		failed = append(failed[:partsSaid], fmt.Sprintf("and %d more of %d parts could not be read", more, len(tasks)))
	}
	out = append(out, failed...)
	for i, s := range shorts {
		if i == partsSaid {
			out = append(out, fmt.Sprintf("and %d more answers of the store were cut", len(shorts)-i))
			break
		}
		out = append(out, s.String())
	}
	return strings.Join(out, "; ")
}

// String says it for people.
func (s Short) String() string {
	where := "in " + s.Namespace
	if s.Namespace == "" {
		where = "on the cluster"
	}
	return fmt.Sprintf("%s %s of %s series of %s could be read: one name there has more of them than an answer of the store keeps, and what they are of is left out",
		where, thousands(s.Kept), thousands(s.Of), s.Metric)
}

// thousands writes a count as people read it: 12,345.
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func budgetText(d time.Duration) string {
	if m := int(d / time.Minute); m > 0 && d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", m)
	}
	return d.String()
}
