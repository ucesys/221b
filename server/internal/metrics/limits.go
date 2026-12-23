package metrics

import (
	"container/list"
	"context"
	"sync"
	"time"
)

// gate is a cluster's limit on requests in flight (MX-07): one over it
// waits for a turn, up to a time, then gives up.
type gate struct{ slots chan struct{} }

func newGate(n int) *gate {
	if n < 1 {
		n = 1
	}
	return &gate{slots: make(chan struct{}, n)}
}

// enter waits for a turn, at most wait; release gives it back.
func (g *gate) enter(ctx context.Context, wait time.Duration) (release func(), err error) {
	select {
	case g.slots <- struct{}{}:
		return g.leave, nil
	default:
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case g.slots <- struct{}{}:
		return g.leave, nil
	case <-t.C:
		return nil, &BusyError{Waited: wait}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (g *gate) leave() { <-g.slots }

// cache keeps a cluster's recent answers for a short while (MX-07), the
// least recently used going first when it is full. A key is the store and
// the whole request, its query as narrowed for its asker, so an answer is
// reused only for the same question asked within the same rights.
type cache struct {
	mu         sync.Mutex
	max, bytes int
	size       int
	order      *list.List
	items      map[string]*list.Element
}

type cached struct {
	key     string
	body    []byte
	expires time.Time
}

func newCache(entries, bytes int) *cache {
	return &cache{max: entries, bytes: bytes, order: list.New(), items: map[string]*list.Element{}}
}

func (c *cache) get(key string, now time.Time) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		return nil, false
	}
	it := e.Value.(*cached)
	if !now.Before(it.expires) {
		c.remove(e)
		return nil, false
	}
	c.order.MoveToFront(e)
	return it.body, true
}

func (c *cache) put(key string, body []byte, expires time.Time) {
	if c.max <= 0 || len(body) > c.bytes/4 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.remove(e)
	}
	c.items[key] = c.order.PushFront(&cached{key: key, body: body, expires: expires})
	c.size += len(body)
	for c.order.Len() > c.max || c.size > c.bytes {
		c.remove(c.order.Back())
	}
}

func (c *cache) remove(e *list.Element) {
	it := e.Value.(*cached)
	c.order.Remove(e)
	delete(c.items, it.key)
	c.size -= len(it.body)
}
