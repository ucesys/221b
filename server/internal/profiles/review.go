package profiles

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- What a person reviews of the profiles (MX-43) ---

// Reviewer is what Administration › Observability › Profiles reads; the
// repository implements it.
type Reviewer interface {
	Reader
	// Passes are a cluster's last n passes, however they went, the newest
	// first.
	Passes(ctx context.Context, cluster string, n int) ([]Pass, error)
	// Review counts a cluster's profiles and lists, at most limit of each,
	// those whose kind changed and those first made at or after since (the
	// last pass's start; a zero since lists neither), and those with too
	// little history.
	Review(ctx context.Context, cluster string, since time.Time, limit int) (Review, error)
	// Plain are every profile of a cluster, in List's order, without their
	// exclusions.
	Plain(ctx context.Context, cluster string) ([]stats.Profile, error)
}

// Review is a cluster's profiles as a person reviews them.
type Review struct {
	// Profiles is how many there are; Kinds counts them by the object's
	// kind and the profile's, in order.
	Profiles int
	Kinds    []KindCount
	// Changed are those whose kind changed, New those first made, and
	// TooLittle those not really watched yet; each by its object and its
	// metric, with how many there are in all.
	Changed, New, TooLittle                []Reviewed
	ChangedCount, NewCount, TooLittleCount int
}

// KindCount is how many profiles of one kind the objects of one kind have.
type KindCount struct {
	ObjectKind, Kind string
	Count            int
}

// Reviewed is one profile in a review.
type Reviewed struct {
	Object       firetest.Object
	WatchedFor   string
	CatalogueKey string
	Metric       string
	// Kind is its kind now, KindBefore the one it had before it last
	// changed; "" when it never did.
	Kind, KindBefore string
	// HistoryStart and HistoryEnd are the history it was worked out from,
	// Excluded how much of it was left out as abnormal.
	HistoryStart, HistoryEnd time.Time
	Excluded                 time.Duration
	ProfiledAt               time.Time
}

// mark is what a store in memory keeps beside a profile: when it was first
// made (zero for one made before this was kept), its kind before and when
// it changed, and how many passes in a row passed it over.
type mark struct {
	first      time.Time
	kindBefore string
	changed    time.Time
	passedOver int
}

func compareReviewed(a, b Reviewed) int {
	return cmp.Or(cmp.Compare(a.Object.Namespace, b.Object.Namespace), cmp.Compare(a.Object.Kind, b.Object.Kind), cmp.Compare(a.Object.Name, b.Object.Name),
		cmp.Compare(a.Metric, b.Metric), cmp.Compare(a.CatalogueKey, b.CatalogueKey))
}

func (m *Memory) Review(_ context.Context, cluster string, since time.Time, limit int) (Review, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out Review
	counts := map[KindCount]int{}
	for k, p := range m.profiles {
		if p.Object.Cluster != cluster {
			continue
		}
		mk := m.marks[k]
		out.Profiles++
		counts[KindCount{ObjectKind: p.Object.Kind, Kind: p.Kind}]++
		r := Reviewed{Object: p.Object, WatchedFor: p.WatchedFor, CatalogueKey: p.CatalogueKey, Metric: p.Metric, Kind: p.Kind, KindBefore: mk.kindBefore,
			HistoryStart: p.HistoryStart, HistoryEnd: p.HistoryEnd, Excluded: p.Excluded, ProfiledAt: p.ProfiledAt}
		if !since.IsZero() && !mk.changed.IsZero() && !mk.changed.Before(since) {
			out.Changed = append(out.Changed, r)
		}
		if !since.IsZero() && !mk.first.IsZero() && !mk.first.Before(since) {
			out.New = append(out.New, r)
		}
		if p.Kind == stats.ProfileTooLittleHistory {
			out.TooLittle = append(out.TooLittle, r)
		}
	}
	for k, n := range counts {
		k.Count = n
		out.Kinds = append(out.Kinds, k)
	}
	slices.SortFunc(out.Kinds, func(a, b KindCount) int {
		return cmp.Or(cmp.Compare(a.ObjectKind, b.ObjectKind), cmp.Compare(a.Kind, b.Kind))
	})
	cut := func(list []Reviewed) ([]Reviewed, int) {
		slices.SortFunc(list, compareReviewed)
		return list[:min(limit, len(list))], len(list)
	}
	out.Changed, out.ChangedCount = cut(out.Changed)
	out.New, out.NewCount = cut(out.New)
	out.TooLittle, out.TooLittleCount = cut(out.TooLittle)
	return out, nil
}

func (m *Memory) Plain(ctx context.Context, cluster string) ([]stats.Profile, error) {
	list, err := m.List(ctx, cluster)
	for i := range list {
		list[i].Exclusions = nil
	}
	return list, err
}
