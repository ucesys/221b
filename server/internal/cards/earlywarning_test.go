package cards

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/backup"
)

// Early warnings on the notification channels (Phase 14 M2, MX-22, MX-36).

// The store is lestrade.Notifier, by the shape the contract gives it
// (lestrade imports this package, so the interface is written out here).
var _ interface {
	EarlyWarning(ctx context.Context, msg EarlyWarningMessage, channelIDs []string) []Delivery
} = (*Store)(nil)

// warningWorld is a store with three webhook channels, each with a hook:
// ops told of early warnings, approvals of proposed changes only, and
// pager of both.
type warningWorld struct {
	*world
	hooks map[string]*hook
	ids   map[string]string
}

func newWarningWorld(t *testing.T) *warningWorld {
	t.Helper()
	w := &warningWorld{world: newWorld(t), hooks: map[string]*hook{}, ids: map[string]string{}}
	w.st.opts.Secrets = &backup.MemorySecret{}
	in := NotifyInput{Link: "https://221b.example.com"}
	for _, c := range []Channel{{Name: "ops", EarlyWarnings: true}, {Name: "approvals", On: true}, {Name: "pager", On: true, EarlyWarnings: true}} {
		h := &hook{}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		w.hooks[c.Name] = h
		c.Kind = ChannelWebhook
		in.Channels = append(in.Channels, ChannelInput{Channel: c, URL: srv.URL + "/hooks/T000/B000/XXXXSECRETXXXX"})
	}
	v, err := w.st.SaveNotifications(context.Background(), in, Person{Key: "root", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Channels {
		w.ids[c.Name] = c.ID
	}
	return w
}

// fabricDrop is the design's example, with a token in what it says that
// the message must not carry.
func fabricDrop() EarlyWarningMessage {
	return EarlyWarningMessage{Cluster: "prod-1", Check: "engine.fabric-drop", Title: "Fabric connection drop between executors", Severity: "error",
		Sentence: "engine-executor-3: fabric drops went from 0 to 3 at 14:02.",
		Basis:    "Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences. sk-ant-api03-basisSecretValue1234567890",
		Checks:   []string{"Network errors on node w-07", "Other executors on that node", "The coordinator's view of this executor"},
		Objects:  []EarlyWarningObject{{Kind: "Pod", Namespace: "analytics", Name: "engine-executor-3", Node: "w-07"}, {Kind: "Pod", Namespace: "analytics", Name: "engine-executor-5", Node: "w-07"}},
		Began:    time.Date(2026, 12, 4, 14, 2, 0, 0, time.UTC), Path: "#/observability/anomalies/ew-1"}
}

func toldTo(d []Delivery, ids map[string]string) map[string]string {
	names := map[string]string{}
	for n, id := range ids {
		names[id] = n
	}
	out := map[string]string{}
	for _, x := range d {
		n := names[x.ChannelID]
		if n == "" {
			n = x.ChannelID
		}
		out[n] = x.Error
		if x.At.IsZero() {
			out[n] += " (no time)"
		}
	}
	return out
}

// A warning whose signature names no channel is told to every channel
// switched on for early warnings, and to no other: the sentence, what it
// has meant, what to check, the objects and a link, never a sample, a
// query, a secret or an address.
func TestAnEarlyWarningIsToldToTheChannelsSwitchedOnForIt(t *testing.T) {
	w := newWarningWorld(t)
	d := w.st.EarlyWarning(context.Background(), fabricDrop(), nil)
	if got := toldTo(d, w.ids); !reflect.DeepEqual(got, map[string]string{"ops": "", "pager": ""}) {
		t.Fatalf("told %v", got)
	}
	if n := len(w.hooks["approvals"].got()); n != 0 {
		t.Fatalf("the channel of proposed changes only was told %d messages", n)
	}
	for _, name := range []string{"ops", "pager"} {
		bodies := w.hooks[name].got()
		if len(bodies) != 1 {
			t.Fatalf("%s got %d messages", name, len(bodies))
		}
		body := bodies[0]
		for _, never := range []string{"XXXXSECRETXXXX", "basisSecretValue", "hooks/T000"} {
			if strings.Contains(body, never) {
				t.Errorf("%s's message holds %q: %s", name, never, body)
			}
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatal(err)
		}
		if keys := keysOf(m); !reflect.DeepEqual(keys, []string{"earlyWarning", "event", "link", "text"}) {
			t.Errorf("the webhook's fields: %v", keys)
		}
		if m["event"] != "early-warning" || m["link"] != "https://221b.example.com/#/observability/anomalies/ew-1" {
			t.Errorf("event and link: %v %v", m["event"], m["link"])
		}
		ew := m["earlyWarning"].(map[string]any)
		if keys := keysOf(ew); !reflect.DeepEqual(keys, []string{"basis", "began", "check", "checks", "cluster", "clusterName", "objects", "sentence", "severity", "title"}) {
			t.Errorf("the warning's fields: %v", keys)
		}
		// No number but in the sentence a person reads: every value is a
		// text, a list of texts or the objects' names.
		noNumbers(t, ew)
		text := m["text"].(string)
		for _, want := range []string{"Early warning on prod-1 (Error): engine-executor-3: fabric drops went from 0 to 3 at 14:02.", "Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences.",
			"Check first: Network errors on node w-07; Other executors on that node; The coordinator's view of this executor.", "On Pod analytics/engine-executor-3 on node w-07, Pod analytics/engine-executor-5 on node w-07."} {
			if !strings.Contains(text, want) {
				t.Errorf("the text has no %q:\n%s", want, text)
			}
		}
	}
	// The page says how each went, on this replica.
	v, _ := w.st.Notifications(context.Background())
	for _, c := range v.Channels {
		if (c.LastAt != nil) != (c.Name != "approvals") {
			t.Errorf("%s's last message: %v", c.Name, c.LastAt)
		}
	}
}

func keysOf(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// noNumbers fails on any number in v: a message carries no sample.
func noNumbers(t *testing.T, v any) {
	t.Helper()
	switch x := v.(type) {
	case float64:
		t.Errorf("a number in the message: %v", x)
	case map[string]any:
		for _, e := range x {
			noNumbers(t, e)
		}
	case []any:
		for _, e := range x {
			noNumbers(t, e)
		}
	}
}

// A signature that names channels tells those of them switched on for
// early warnings; one it names that is not, or was removed, is told
// nothing and its delivery says why.
func TestASignatureThatNamesChannelsTellsThoseSwitchedOn(t *testing.T) {
	w := newWarningWorld(t)
	d := w.st.EarlyWarning(context.Background(), fabricDrop(), []string{w.ids["ops"], w.ids["approvals"], "n-removed", w.ids["ops"]})
	want := map[string]string{"ops": "", "approvals": "it is not switched on for early warnings", "n-removed": "the channel was removed"}
	if got := toldTo(d, w.ids); !reflect.DeepEqual(got, want) {
		t.Fatalf("told %v, want %v", got, want)
	}
	if len(w.hooks["ops"].got()) != 1 || len(w.hooks["pager"].got()) != 0 || len(w.hooks["approvals"].got()) != 0 {
		t.Fatalf("messages: ops %d, pager %d, approvals %d", len(w.hooks["ops"].got()), len(w.hooks["pager"].got()), len(w.hooks["approvals"].got()))
	}
}

// With no channel switched on for early warnings a warning is told to
// nobody, and nothing falls back to another channel (the M2 contract,
// decision 3).
func TestWithNoChannelAWarningIsToldToNobody(t *testing.T) {
	w := newWarningWorld(t)
	if _, err := w.st.SetEarlyWarnings(context.Background(), map[string]bool{w.ids["ops"]: false, w.ids["pager"]: false}); err != nil {
		t.Fatal(err)
	}
	if d := w.st.EarlyWarning(context.Background(), fabricDrop(), nil); len(d) != 0 {
		t.Fatalf("told %v", d)
	}
	for name, h := range w.hooks {
		if n := len(h.got()); n != 0 {
			t.Errorf("%s got %d messages", name, n)
		}
	}
}

// A channel that refuses says so in its delivery, by its answer's status,
// never by its address.
func TestAWarningNotDeliveredSaysWhy(t *testing.T) {
	w := newWarningWorld(t)
	w.hooks["ops"].code = 500
	d := w.st.EarlyWarning(context.Background(), fabricDrop(), []string{w.ids["ops"]})
	if len(d) != 1 || d[0].Error != "it answered 500" || d[0].At.IsZero() {
		t.Fatalf("delivery %+v", d)
	}
	if strings.Contains(w.audit.String(), "XXXXSECRETXXXX") || !strings.Contains(w.audit.String(), "an early warning of engine.fabric-drop") {
		t.Fatalf("audit %s", w.audit.String())
	}
}

// What each kind of channel is sent of an early warning; a message with
// no console address says where to look instead of a link, and a path
// that is not the console's own page is not linked.
func TestEachChannelGetsTheWarningInItsShape(t *testing.T) {
	st := New(Options{})
	m := st.warningFor(fabricDrop(), "https://x")
	var slack struct{ Text string }
	_ = json.Unmarshal(warningPayload(ChannelSlack, m), &slack)
	if !strings.HasPrefix(slack.Text, "Early warning on prod-1 (Error): engine-executor-3") || !strings.HasSuffix(slack.Text, "\n<https://x/#/observability/anomalies/ew-1|Open in 221B>") {
		t.Errorf("slack %q", slack.Text)
	}
	var teams struct {
		Type        string `json:"type"`
		Attachments []struct {
			Content struct {
				Body    []struct{ Text, Weight string }
				Actions []struct{ URL string }
			}
		}
	}
	_ = json.Unmarshal(warningPayload(ChannelTeams, m), &teams)
	c := teams.Attachments[0].Content
	if teams.Type != "message" || c.Body[0].Weight != "Bolder" || len(c.Body) != 4 || c.Actions[0].URL != "https://x/#/observability/anomalies/ew-1" {
		t.Errorf("teams %+v", teams)
	}
	msg := fabricDrop()
	msg.Path = "https://elsewhere.example.com/"
	msg.Change = "a rollout of analytics/engine"
	none := st.warningFor(msg, "")
	if none.Link != "" || !strings.HasSuffix(none.Text, "During a planned change: a rollout of analytics/engine\nOpen Observability › Anomalies in 221B.") {
		t.Errorf("without the console's address: %+v", none)
	}
	if got := st.warningFor(msg, "https://x").Link; got != "https://x/#/observability/anomalies" {
		t.Errorf("a path elsewhere linked as %q", got)
	}
	// A grouped warning names its first objects and counts the rest.
	msg.Objects = nil
	for i := range 25 {
		msg.Objects = append(msg.Objects, EarlyWarningObject{Kind: "Node", Name: "w-" + string(rune('a'+i))})
	}
	g := st.warningFor(msg, "")
	if len(g.Warning.Objects) != maxWarningObject || g.Warning.More != 5 || !strings.Contains(g.Text, "Node w-t and 5 more.") {
		t.Errorf("grouped: %d objects, %d more\n%s", len(g.Warning.Objects), g.Warning.More, g.Text)
	}
}

// The switch for early warnings is a channel's own, beside On: it needs
// an address, as On does; SetEarlyWarnings changes it alone and says what
// changed; a channel not kept is refused and nothing is saved.
func TestTheSwitchForEarlyWarnings(t *testing.T) {
	ctx := context.Background()
	w := newWarningWorld(t)
	in := NotifyInput{Channels: []ChannelInput{{Channel: Channel{Kind: ChannelWebhook, Name: "new", EarlyWarnings: true}}}}
	if _, err := w.st.SaveNotifications(ctx, in, Person{Name: "Root"}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "give new's address") {
		t.Fatalf("switched on with no address: %v", err)
	}
	changed, err := w.st.SetEarlyWarnings(ctx, map[string]bool{w.ids["approvals"]: true, w.ids["ops"]: true})
	if err != nil || !reflect.DeepEqual(changed, []string{"approvals: on"}) {
		t.Fatalf("changed %v, %v", changed, err)
	}
	v, _ := w.st.Notifications(ctx)
	got := map[string][2]bool{}
	for _, c := range v.Channels {
		got[c.Name] = [2]bool{c.On, c.EarlyWarnings}
		if !c.URLSet {
			t.Errorf("%s lost its address", c.Name)
		}
	}
	if want := map[string][2]bool{"ops": {false, true}, "approvals": {true, true}, "pager": {true, true}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("switches %v", got)
	}
	if _, err := w.st.SetEarlyWarnings(ctx, map[string]bool{w.ids["ops"]: false, "n-gone": true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a channel not kept: %v", err)
	}
	if v, _ := w.st.Notifications(ctx); !v.Channels[0].EarlyWarnings {
		t.Fatal("a refused save changed a switch")
	}
	// A channel with no address cannot be switched on.
	in = NotifyInput{Link: "https://221b.example.com"}
	for _, c := range v.Channels {
		in.Channels = append(in.Channels, ChannelInput{Channel: c.Channel})
	}
	in.Channels = append(in.Channels, ChannelInput{Channel: Channel{Kind: ChannelWebhook, Name: "bare"}})
	v, err = w.st.SaveNotifications(ctx, in, Person{Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.SetEarlyWarnings(ctx, map[string]bool{v.Channels[3].ID: true}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "give bare's address") {
		t.Fatalf("no address: %v", err)
	}
	// The audit log names both switches of each channel saved.
	if !strings.Contains(w.audit.String(), "ops (webhook, on=false, early warnings=true)") {
		t.Fatalf("audit %s", w.audit.String())
	}
}

// A channel's test message says what it is told, and links to where that
// is listed.
func TestATestMessageSaysWhatTheChannelIsTold(t *testing.T) {
	ctx := context.Background()
	w := newWarningWorld(t)
	for name, want := range map[string][2]string{
		"ops":       {"early warnings are told here the moment they fire", "https://221b.example.com/#/observability/anomalies"},
		"approvals": {"proposed changes that wait for approval are announced here.", "https://221b.example.com/#/aiops/inbox"},
		"pager":     {"proposed changes that wait for approval, and early warnings, are announced here.", "https://221b.example.com/#/aiops/inbox"},
	} {
		if err := w.st.TestChannel(ctx, w.ids[name], Person{Key: "root", Name: "Root"}); err != nil {
			t.Fatal(err)
		}
		var m struct{ Event, Text, Link string }
		_ = json.Unmarshal([]byte(w.hooks[name].got()[0]), &m)
		if m.Event != "test" || !strings.Contains(m.Text, want[0]) || m.Link != want[1] {
			t.Errorf("%s: %+v", name, m)
		}
	}
}

// A channel that a signature in pilot or live names cannot be removed:
// the save is refused, naming the signatures, before anything is written,
// its address included. One no such signature names is removed.
func TestAChannelASignatureNamesIsNotRemoved(t *testing.T) {
	ctx := context.Background()
	w := newWarningWorld(t)
	var asked []string
	w.st.SetChannelUses(func(_ context.Context, ids []string) (map[string][]string, error) {
		asked = append(asked, ids...)
		return map[string][]string{w.ids["ops"]: {"engine.fabric-drop", "kafka.under-replicated"}}, nil
	})
	v, _ := w.st.Notifications(ctx)
	keep := func(names ...string) NotifyInput {
		in := NotifyInput{Link: v.Link}
		for _, c := range v.Channels {
			if slices.Contains(names, c.Name) {
				in.Channels = append(in.Channels, ChannelInput{Channel: c.Channel})
			}
		}
		return in
	}
	_, err := w.st.SaveNotifications(ctx, keep("approvals"), Person{Name: "Root"})
	if !errors.Is(err, ErrChannelNamed) || !strings.Contains(err.Error(), "ops cannot be removed: the signatures engine.fabric-drop, kafka.under-replicated name it, in pilot or live") || strings.Contains(err.Error(), "pager") {
		t.Fatalf("removing a named channel: %v", err)
	}
	if after, _ := w.st.Notifications(ctx); len(after.Channels) != 3 || !after.Channels[0].URLSet {
		t.Fatalf("a refused save changed the channels: %+v", after.Channels)
	}
	if !slices.Contains(asked, w.ids["ops"]) || !slices.Contains(asked, w.ids["pager"]) || slices.Contains(asked, w.ids["approvals"]) {
		t.Fatalf("asked about %v", asked)
	}
	if _, err := w.st.SaveNotifications(ctx, keep("ops", "approvals"), Person{Name: "Root"}); err != nil {
		t.Fatalf("removing a channel no signature names: %v", err)
	}
	// What could not be asked removes nothing.
	w.st.SetChannelUses(func(context.Context, []string) (map[string][]string, error) {
		return nil, errors.New("the database is away")
	})
	if _, err := w.st.SaveNotifications(ctx, keep("ops"), Person{Name: "Root"}); err == nil || !strings.Contains(err.Error(), "none was removed") {
		t.Fatalf("not known: %v", err)
	}
}

// A restore keeps a channel that a signature in pilot or live names, with
// its address, though the backup has it not, and says so; one no
// signature names goes, as the backup has it.
func TestARestoreKeepsAChannelASignatureNames(t *testing.T) {
	ctx := context.Background()
	w := newWarningWorld(t)
	v, _ := w.st.Notifications(ctx)
	b, err := w.st.Export(ctx, (&backup.Env{}).Seal)
	if err != nil {
		t.Fatal(err)
	}
	// The backup knows ops alone.
	b.Notify.Channels = b.Notify.Channels[:1]
	w.st.SetChannelUses(func(_ context.Context, ids []string) (map[string][]string, error) {
		return map[string][]string{w.ids["pager"]: {"engine.fabric-drop"}}, nil
	})
	_, notes, err := w.st.Import(ctx, b, (&backup.Env{}).Open)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := w.st.Notifications(ctx)
	var names []string
	for _, c := range after.Channels {
		names = append(names, c.Name)
		if !c.URLSet {
			t.Errorf("%s lost its address", c.Name)
		}
	}
	if !reflect.DeepEqual(names, []string{"ops", "pager"}) || len(v.Channels) != 3 {
		t.Fatalf("restored %v", names)
	}
	if !slices.ContainsFunc(notes, func(n string) bool {
		return strings.Contains(n, `the channel "pager" is kept, though the backup has it not: engine.fabric-drop`)
	}) {
		t.Fatalf("notes %q", notes)
	}
}
