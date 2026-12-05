package cards

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
)

// signatureNaming writes a signature in state whose version in effect
// names the channel, as the signatures' repository does.
func signatureNaming(t *testing.T, d *db.DB, check, state, channel string) {
	t.Helper()
	sig, ver := db.NewID(), db.NewID()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO signatures (signature_id, check_name, state, state_changed_at, created_at) VALUES ($1, $2, $3, now(), now())", []any{sig, check, state}},
		{"INSERT INTO signature_versions (signature_version_id, signature_id, version_number, detector, created_at) VALUES ($1, $2, 1, 'invariant-break', now())", []any{ver, sig}},
		{"UPDATE signatures SET live_signature_version_id = $2 WHERE signature_id = $1", []any{sig, ver}},
		{"INSERT INTO signature_version_channels (signature_version_id, notification_channel_id) VALUES ($1, $2)", []any{ver, channel}},
	} {
		if _, err := d.Pool().Exec(context.Background(), q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}
}

func channelLinks(t *testing.T, d *db.DB) int {
	t.Helper()
	var n int
	if err := d.Pool().QueryRow(context.Background(), "SELECT count(*) FROM signature_version_channels").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Saving Settings › Watson's channels keeps each channel's row: a
// signature's link to the channel it names survives a save that renames,
// reorders and switches the channels. Before M2 every save deleted the
// channels and wrote them anew, and the key's cascade took every link
// with them (the M2 contract's High finding).
func TestSavingTheChannelsKeepsASignaturesLink(t *testing.T) {
	d := dbtest.Open(t)
	b := NewNotifyPG(d)
	doc := NotifySettings{Link: "https://221b.example.com", Channels: []Channel{{ID: "n0000001", Kind: "slack", Name: "Ops", On: true}, {ID: "n0000002", Kind: "webhook", Name: "Pager"}}}
	_, v := roundTrip(t, b, NotifyKey, doc, "")
	signatureNaming(t, d, "engine.fabric-drop", "live", "n0000001")
	doc.Channels = []Channel{{ID: "n0000002", Kind: "webhook", Name: "Pager on call", On: true}, {ID: "n0000001", Kind: "slack", Name: "#ops"}}
	got, _ := roundTrip(t, b, NotifyKey, doc, v)
	if len(got.Channels) != 2 || got.Channels[0].Name != "Pager on call" || got.Channels[1].Name != "#ops" {
		t.Fatalf("saved %+v", got.Channels)
	}
	if n := channelLinks(t, d); n != 1 {
		t.Fatalf("after saving the channels a signature names %d of its 1 channel", n)
	}
}

// A channel that a signature in pilot or live names is not removed: the
// database refuses it in the save's transaction, and the store before it
// writes anything, its address included. A draft's link goes with its
// channel, and a retired signature's does not hold it.
func TestAChannelASignatureNamesStaysInTheDatabase(t *testing.T) {
	ctx := context.Background()
	d := dbtest.Open(t)
	st := New(Options{Backend: &kv.Keyed{Keys: map[string]kv.Backend{NotifyKey: NewNotifyPG(d)}, Rest: &kv.Memory{}}, Secrets: &backup.MemorySecret{}})
	st.SetChannelUses(ChannelsNamedPG(d))
	in := NotifyInput{Link: "https://221b.example.com"}
	for _, name := range []string{"ops", "pilot", "draft", "retired"} {
		in.Channels = append(in.Channels, ChannelInput{Channel: Channel{Kind: ChannelWebhook, Name: name, On: true, EarlyWarnings: true}, URL: "https://hooks.example.com/" + name})
	}
	v, err := st.SaveNotifications(ctx, in, Person{Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	id := map[string]string{}
	for _, c := range v.Channels {
		id[c.Name] = c.ID
	}
	signatureNaming(t, d, "engine.fabric-drop", "live", id["ops"])
	signatureNaming(t, d, "kafka.under-replicated", "live", id["ops"])
	signatureNaming(t, d, "disk.errors", "pilot", id["pilot"])
	signatureNaming(t, d, "net.retransmits", "draft", id["draft"])
	signatureNaming(t, d, "old.rule", "retired", id["retired"])
	named, err := ChannelsNamedPG(d)(ctx, []string{id["ops"], id["pilot"], id["draft"], id["retired"]})
	if err != nil || len(named) != 2 || len(named[id["ops"]]) != 2 || named[id["pilot"]][0] != "disk.errors" {
		t.Fatalf("named %v %v", named, err)
	}
	keep := func(names ...string) NotifyInput {
		out := NotifyInput{Link: in.Link}
		for _, c := range v.Channels {
			for _, n := range names {
				if c.Name == n {
					out.Channels = append(out.Channels, ChannelInput{Channel: c.Channel})
				}
			}
		}
		return out
	}
	// The draft's and the retired signature's channels go, and the draft's
	// link with its channel.
	if _, err := st.SaveNotifications(ctx, keep("ops", "pilot"), Person{Name: "Root"}); err != nil {
		t.Fatalf("removing channels only a draft and a retired signature name: %v", err)
	}
	if n := channelLinks(t, d); n != 3 {
		t.Fatalf("%d links left, want the 3 of the live and pilot signatures", n)
	}
	// The store refuses before it writes anything.
	_, err = st.SaveNotifications(ctx, keep("ops"), Person{Name: "Root"})
	if !errors.Is(err, ErrChannelNamed) || !strings.Contains(err.Error(), "pilot cannot be removed: the signature disk.errors names it") {
		t.Fatalf("removing the pilot's channel: %v", err)
	}
	if after, _ := st.Notifications(ctx); len(after.Channels) != 2 || !after.Channels[1].URLSet {
		t.Fatalf("after the refusal: %+v", after.Channels)
	}
	// The database refuses it too, in the save's transaction.
	raw, _ := json.Marshal(NotifySettings{Link: in.Link, Channels: []Channel{v.Channels[1].Channel}})
	if _, err := NewNotifyPG(d).SaveKey(ctx, NotifyKey, raw, ""); !errors.Is(err, ErrChannelNamed) || !strings.Contains(err.Error(), "the signatures engine.fabric-drop, kafka.under-replicated name it") {
		t.Fatalf("the database removing a live signature's channel: %v", err)
	}
	if n := channelLinks(t, d); n != 3 {
		t.Fatalf("%d links left after the refusals", n)
	}
}
