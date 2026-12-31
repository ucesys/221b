package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/twoperson"
)

// A request for approval is told to whoever may approve it within a few
// seconds (IN-13): the live stream, which every page of the console holds
// open, says that what waits changed, and the page reads its Inbox's
// lists again. The event carries nothing of what waits: the lists answer
// that, for this person, with the rights they always have.

const (
	// waitSettle gathers what changes together into one look.
	waitSettle = 250 * time.Millisecond
	// waitEvery is how often a console without a database looks: with one,
	// the database's notices say when.
	waitEvery = 3 * time.Second
	waitTime  = 10 * time.Second
)

// waitSource is one kind of thing that waits: what waits now, each with
// what tells it from the same thing asked again, and the topic of the
// database's notices about it ("" for one that is looked at every time).
type waitSource struct {
	name  string
	topic string
	read  func(ctx context.Context) ([]string, error)
}

// waitFeed looks at what waits when it may have changed, while a page is
// open for someone who may approve, and tells the pages when it did.
type waitFeed struct {
	sources []waitSource
	// moved starts following the changes no notice tells of; it returns
	// their channel and how to stop.
	moved  func() (<-chan string, func())
	settle time.Duration
	// every is how often everything is looked at; 0: only when told.
	every time.Duration
	log   *slog.Logger

	mu   sync.Mutex
	subs map[chan struct{}]struct{}
	due  map[string]bool
	// kick wakes the looking; each start has its own, so that one that is
	// stopping takes no notice meant for the next.
	kick chan struct{}
	stop context.CancelFunc
}

// newWaitFeed is the feed of what the server's services keep.
func (s *Server) newWaitFeed() *waitFeed {
	f := &waitFeed{settle: waitSettle, log: s.opts.Logger, subs: map[chan struct{}]struct{}{}, due: map[string]bool{}}
	add := func(name, topic string, read func(context.Context) ([]string, error)) {
		f.sources = append(f.sources, waitSource{name: name, topic: topic, read: read})
	}
	if st := s.opts.Cards; st != nil {
		add("proposed changes", "doc/"+cards.CardsKey, func(ctx context.Context) ([]string, error) {
			list, err := st.List(ctx, cards.Filter{State: cards.Queued})
			var out []string
			for _, c := range list {
				// One of two approvals given: it waits for others now.
				out = append(out, fmt.Sprintf("%s/%d", c.ID, len(c.Approvals)))
			}
			return out, err
		})
	}
	if st := s.opts.AutomationStore; st != nil {
		add("scripts", "doc/"+automation.ScriptsKey, func(ctx context.Context) ([]string, error) {
			list, err := st.Scripts(ctx)
			var out []string
			for _, sc := range list {
				for _, v := range sc.Versions {
					if v.State != automation.StateReview {
						continue
					}
					at := time.Time{}
					if v.Submitted != nil {
						at = v.Submitted.At
					}
					out = append(out, fmt.Sprintf("%s/%d/%d", sc.Name, v.N, at.UnixMilli()))
				}
			}
			return out, err
		})
		add("variable changes and runs", "doc/"+automation.ChangesKey, func(ctx context.Context) ([]string, error) {
			changes, err := st.AllChanges(ctx)
			if err != nil {
				return nil, err
			}
			var out []string
			for _, c := range changes {
				if c.State == automation.ChangeWaiting {
					out = append(out, fmt.Sprintf("change/%d", c.ID))
				}
			}
			runs, err := st.WaitingRuns(ctx, "")
			for _, q := range runs {
				if q.State == automation.ChangeWaiting {
					out = append(out, fmt.Sprintf("run/%s/%d", q.Cluster, q.ID))
				}
			}
			return out, err
		})
	}
	if st := s.opts.TwoPerson; st != nil {
		add("console changes", "doc/"+twoperson.Key, func(ctx context.Context) ([]string, error) {
			list, err := st.List(ctx)
			var out []string
			for _, q := range list {
				if q.State == twoperson.Waiting {
					out = append(out, fmt.Sprint(q.ID))
				}
			}
			return out, err
		})
	}
	if ws := s.opts.Watson; ws != nil {
		add("Watson's commands", "", func(context.Context) ([]string, error) { return ws.Waiting(), nil })
		f.moved = func() (<-chan string, func()) {
			sub := ws.Subscribe("")
			return sub.C, func() { ws.Unsubscribe(sub) }
		}
	}
	if s.opts.OnNotice == nil {
		f.every = waitEvery
		return f
	}
	for _, src := range f.sources {
		if src.topic != "" {
			s.opts.OnNotice(src.topic, func() { f.noticed(src.name) })
		}
	}
	return f
}

// noticed says a source may have changed. While no page listens nothing
// is looked at, so nothing is noted.
func (f *waitFeed) noticed(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stop == nil {
		return
	}
	f.due[name] = true
	select {
	case f.kick <- struct{}{}:
	default:
	}
}

// subscribe tells the channel it returns each time what waits changes;
// the looking starts with the first listener and stops with the last.
func (f *waitFeed) subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs[ch] = struct{}{}
	if f.stop == nil {
		ctx, cancel := context.WithCancel(context.Background())
		f.stop, f.kick, f.due = cancel, make(chan struct{}, 1), map[string]bool{}
		go f.run(ctx, f.kick)
	}
	return ch
}

func (f *waitFeed) unsubscribe(ch chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.subs, ch)
	if len(f.subs) == 0 && f.stop != nil {
		f.stop()
		f.stop = nil
	}
}

func (f *waitFeed) run(ctx context.Context, kick <-chan struct{}) {
	var moved <-chan string
	if f.moved != nil {
		ch, stop := f.moved()
		defer stop()
		moved = ch
	}
	var tick <-chan time.Time
	if f.every > 0 {
		t := time.NewTicker(f.every)
		defer t.Stop()
		tick = t.C
	}
	last := map[string]string{}
	f.look(ctx, last, true)
	for {
		all := false
		select {
		case <-ctx.Done():
			return
		case <-kick:
		case <-moved:
		case <-tick:
			all = true
		}
		// A command's output moves it with each line: what comes within
		// the pause is one look.
		pause := time.After(f.settle)
	settling:
		for {
			select {
			case <-ctx.Done():
				return
			case <-moved:
			case <-pause:
				break settling
			}
		}
		if f.look(ctx, last, all) {
			f.tell()
		}
	}
}

// look reads the sources that may have changed, or all, and says whether
// what waits did. One that cannot be read now is due again at the next.
func (f *waitFeed) look(ctx context.Context, last map[string]string, all bool) bool {
	f.mu.Lock()
	due := f.due
	f.due = map[string]bool{}
	f.mu.Unlock()
	changed := false
	for _, src := range f.sources {
		_, known := last[src.name]
		if !all && src.topic != "" && !due[src.name] && known {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, waitTime)
		ids, err := src.read(rctx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				f.log.Debug("what waits for approval could not be read", "what", src.name, "err", err)
			}
			delete(last, src.name)
			continue
		}
		now := strings.Join(ids, "\n")
		if !known || last[src.name] != now {
			changed = true
		}
		last[src.name] = now
	}
	return changed
}

func (f *waitFeed) tell() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// followWaits subscribes a stream of someone who may approve; for anyone
// else the channel is nil, which never says anything.
func (s *Server) followWaits(r *http.Request) (<-chan struct{}, func()) {
	if !s.isSuperAdmin(r) && (s.opts.Cards == nil || !s.mayApproveCards(r)) {
		return nil, func() {}
	}
	ch := s.waits.subscribe()
	return ch, func() { s.waits.unsubscribe(ch) }
}
