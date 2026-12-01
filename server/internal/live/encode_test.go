package live

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// What json.Marshal would write, byte for byte: what the browsers read
// does not change, whatever is in a row, a key or a list.
func TestAChangeIsEncodedAsJSONMarshalWould(t *testing.T) {
	marshal := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	odd := "a\"b\\c<d>&é\u2028\n\x01\xff"
	row := json.RawMessage(marshal(map[string]any{"key": odd, "n": 1.5, "list": []string{odd, ""}}))
	for name, c := range map[string]struct {
		ev    Rows
		usage []keyedUsage
	}{
		"nothing":       {ev: Rows{View: "nodes", Version: 3}},
		"rows":          {ev: Rows{View: "nodes", Version: 1<<63 + 1, Upserts: []json.RawMessage{row, json.RawMessage(`{}`)}}},
		"removes":       {ev: Rows{View: odd, Removes: []string{odd, "b"}}},
		"usage":         {ev: Rows{View: "pods"}, usage: []keyedUsage{{odd, []byte(`{"cpuMilli":1}`)}, {"b/c", []byte(`{}`)}}},
		"usage removes": {ev: Rows{View: "pods", UsageRemoves: []string{odd}}},
		"all": {
			ev:    Rows{View: "ns:web", Version: 2, Upserts: []json.RawMessage{row}, Removes: []string{"x"}, UsageRemoves: []string{"y", "z"}},
			usage: []keyedUsage{{"a/b", []byte(`{"cpuMilli":1,"memoryBytes":2}`)}},
		},
	} {
		c.ev.At = time.Date(2026, 12, 1, 15, 4, 5, 123456789, time.UTC)
		want := c.ev
		for _, u := range c.usage {
			if want.Usage == nil {
				want.Usage = map[string]json.RawMessage{}
			}
			want.Usage[u.key] = u.json
		}
		if got := encodeRows(c.ev, c.usage); string(got) != string(marshal(want)) {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, marshal(want))
		}
	}
}

func bigChange(rows, usages int) (Rows, []keyedUsage) {
	ev := Rows{View: ViewPods, Version: 9}
	for i := range rows {
		ev.Upserts = append(ev.Upserts, json.RawMessage(fmt.Sprintf(`{"name":"worker-%05d","labels":{%s}}`, i, strings.TrimSuffix(strings.Repeat(`"a.example.com/b":"cccccccccccc",`, 50), ","))))
	}
	var usage []keyedUsage
	for i := range usages {
		usage = append(usage, keyedUsage{fmt.Sprintf("team-%03d/web-%06d-abcde", i%500, i), []byte(fmt.Sprintf(`{"cpuMilli":%d,"memoryBytes":%d}`, i%1000, 1<<28+i))})
	}
	return ev, usage
}

func BenchmarkEncodeRows(b *testing.B) {
	for name, n := range map[string][2]int{"15000-node-rows": {15000, 0}, "150000-pod-usages": {0, 150000}} {
		b.Run(name, func(b *testing.B) {
			ev, usage := bigChange(n[0], n[1])
			b.ReportAllocs()
			for b.Loop() {
				b.SetBytes(int64(len(encodeRows(ev, usage))))
			}
		})
	}
}
