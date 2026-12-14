package metrics

import (
	"context"
	"testing"
	"time"
)

// The store's start, blocks and head are read as one snapshot: a start
// a source's test left in the cache is not put with blocks read after the
// store restarted, which made a store started 20 s ago say it started two
// minutes ago (the browser run in WebKit, where the test of the source
// ran just before the store restarted).
func TestTheReachIsOneSnapshot(t *testing.T) {
	st := &statusStore{asked: map[string]int{}, paths: map[string]string{
		"/api/v1/status/runtimeinfo": `{"status":"success","data":{"startTime":"2026-12-04T14:08:00Z","storageRetention":"15d"}}`,
		"/api/v1/status/tsdb/blocks": `{"status":"success","data":{"blocks":[{"minTime":1796220600000}]}}`,
	}}
	srv := st.serve(t)
	tr, _ := NewDirectTransport(Source{Kind: KindDirect, Address: srv.URL}, nil, 0)
	c := NewClient(tr, Limits{}, nil, nil, func() time.Time { return reachNow })
	// A source's test reads the runtime information fresh, and keeps it.
	if _, err := c.Fresh().runtimeInfo(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The store restarts with nothing kept: started 20 s ago, its head from 10 s ago.
	st.mu.Lock()
	st.paths["/api/v1/status/runtimeinfo"] = `{"status":"success","data":{"startTime":"2026-12-04T14:09:40Z","storageRetention":"15d"}}`
	st.paths["/api/v1/status/tsdb/blocks"] = `{"status":"success","data":{"blocks":[]}}`
	st.paths["/api/v1/status/tsdb"] = `{"status":"success","data":{"headStats":{"numSeries":3,"minTime":1796393390000,"maxTime":1796393400000}}}`
	st.mu.Unlock()
	r := c.Reach(context.Background(), nil)
	if r == nil || r.Started == nil || !r.Started.Equal(time.Date(2026, 12, 4, 14, 9, 40, 0, time.UTC)) {
		t.Fatalf("the reach %+v", r)
	}
}
