package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/earlywarnings"
	"github.com/ucesys/221b/server/internal/metrics"
)

// Administration › Observability › Early warnings (Phase 14 M2, MX-36):
// the channels with their switch and the signatures that name them, the
// live signatures told to nobody, each cluster's watched namespaces; a
// save of the switches and the namespaces, checked whole before anything
// is written, and audited; a SuperAdmin's alone.
func TestEarlyWarningsPage(t *testing.T) {
	ctx := context.Background()
	st := cards.New(cards.Options{Logger: quietLog()})
	saved, err := st.SaveNotifications(ctx, cards.NotifyInput{Link: "https://221b.example.com", Channels: []cards.ChannelInput{
		{Channel: cards.Channel{Kind: cards.ChannelSlack, Name: "#ops-early-warnings", EarlyWarnings: true}, URL: "https://hooks.example.com/ops"},
		{Channel: cards.Channel{Kind: cards.ChannelWebhook, Name: "pager-bridge", On: true}, URL: "https://hooks.example.com/pager"},
		{Channel: cards.Channel{Kind: cards.ChannelTeams, Name: "Data platform on call"}},
	}}, cards.Person{Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	ops, pager, bare := saved.Channels[0].ID, saved.Channels[1].ID, saved.Channels[2].ID
	repo := earlywarnings.NewMemory()
	repo.Sigs = []earlywarnings.SignatureChannels{
		{SignatureID: "s1", Check: "engine.fabric-drop", State: "live", Channels: []string{ops}},
		{SignatureID: "s2", Check: "kafka.under-replicated", State: "live", Channels: []string{pager}},
		{SignatureID: "s3", Check: "disk.errors", State: "pilot"},
	}
	srv, c, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Cards, o.EarlyWarnings, o.Metrics = st, repo, metrics.New(metrics.Options{Enabled: true})
	})
	url := srv.URL + "/api/v1/admin/observability/early-warnings"
	get := func() earlyWarningsView {
		t.Helper()
		resp, body := send(t, c, http.MethodGet, url, "")
		var v earlyWarningsView
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &v) != nil {
			t.Fatalf("%s %s", resp.Status, body)
		}
		return v
	}
	v := get()
	if v.Lestrade != nil || v.Link != "https://221b.example.com" || v.Live != 2 || v.Pilot != 1 || !reflect.DeepEqual(v.Silent, []string{"kafka.under-replicated"}) || v.SeriesCap != 5000 {
		t.Fatalf("the page: %+v", v)
	}
	named := map[string][]string{}
	for _, ch := range v.Channels {
		named[ch.Name] = ch.NamedBy
	}
	if !reflect.DeepEqual(named, map[string][]string{"#ops-early-warnings": {"engine.fabric-drop"}, "pager-bridge": {"kafka.under-replicated"}, "Data platform on call": {}}) {
		t.Fatalf("named by %v", named)
	}
	if len(v.Clusters) != 1 || v.Clusters[0].Cluster != "local" || v.Clusters[0].Source != "none" || len(v.Clusters[0].Namespaces) != 0 {
		t.Fatalf("clusters %+v", v.Clusters)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "hooks.example.com") {
		t.Fatalf("an address in the page: %s", raw)
	}

	// Refused whole: a namespace that is not one, a cluster not connected,
	// a channel switched on with no address, a channel given twice.
	for _, bad := range []string{
		fmt.Sprintf(`{"channels":[{"id":%q,"earlyWarnings":true}],"clusters":[{"cluster":"local","namespaces":["Web"]}]}`, pager),
		`{"clusters":[{"cluster":"elsewhere","namespaces":["web"]}]}`,
		fmt.Sprintf(`{"channels":[{"id":%q,"earlyWarnings":true}],"clusters":[{"cluster":"local","namespaces":["web"]}]}`, bare),
		fmt.Sprintf(`{"channels":[{"id":%q,"earlyWarnings":true},{"id":%q,"earlyWarnings":false}]}`, pager, pager),
	} {
		if resp, body := send(t, c, http.MethodPut, url, bad); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %s %s", bad, resp.Status, body)
		}
	}
	if v := get(); len(v.Silent) != 1 || len(v.Clusters[0].Namespaces) != 0 || strings.Contains(auditOut.String(), earlywarnings.ActionSave) {
		t.Fatalf("a refused save changed something: %+v\n%s", v, auditOut.String())
	}

	// Saved: pager told of early warnings, two namespaces in order.
	body := fmt.Sprintf(`{"channels":[{"id":%q,"earlyWarnings":true},{"id":%q,"earlyWarnings":true}],"clusters":[{"cluster":"local","namespaces":["web","default"]}]}`, ops, pager)
	resp, got := send(t, c, http.MethodPut, url, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s", resp.Status, got)
	}
	_ = json.Unmarshal([]byte(got), &v)
	if len(v.Silent) != 0 || !reflect.DeepEqual(v.Clusters[0].Namespaces, []string{"web", "default"}) || !v.Channels[1].EarlyWarnings || !v.Channels[1].On {
		t.Fatalf("after the save: %+v", v)
	}
	a := auditOut.String()
	if !strings.Contains(a, `"action":"observability.early-warnings.save"`) || !strings.Contains(a, "told of early warnings: pager-bridge: on; namespaces watched on Here: web, default") || strings.Contains(a, "#ops-early-warnings: on") {
		t.Fatalf("audit: %s", a)
	}
	// With no channel switched on, a live signature that names none tells
	// nobody either.
	repo.Sigs = append(repo.Sigs, earlywarnings.SignatureChannels{SignatureID: "s4", Check: "net.retransmits", State: "live"})
	body = fmt.Sprintf(`{"channels":[{"id":%q,"earlyWarnings":false},{"id":%q,"earlyWarnings":false}],"clusters":[{"cluster":"local","namespaces":[]}]}`, ops, pager)
	if resp, got = send(t, c, http.MethodPut, url, body); resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s", resp.Status, got)
	}
	v = get()
	if !reflect.DeepEqual(v.Silent, []string{"engine.fabric-drop", "kafka.under-replicated", "net.retransmits"}) || len(v.Clusters[0].Namespaces) != 0 {
		t.Fatalf("with no channel: %+v", v)
	}

	// Nobody but a SuperAdmin.
	viewer := signIn(t, srv, "viewer@corp.example")
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		if resp, _ := send(t, viewer, m, url, `{"clusters":[]}`); resp.StatusCode != http.StatusForbidden {
			t.Errorf("a viewer's %s: %s", m, resp.Status)
		}
	}
}

// Removing a channel that a signature in pilot or live names is refused
// with 409, naming the signatures (the M2 contract).
func TestRemovingANamedChannelIsAConflict(t *testing.T) {
	st := cards.New(cards.Options{Logger: quietLog()})
	saved, err := st.SaveNotifications(context.Background(), cards.NotifyInput{Channels: []cards.ChannelInput{
		{Channel: cards.Channel{Kind: cards.ChannelWebhook, Name: "pager-bridge", EarlyWarnings: true}, URL: "https://hooks.example.com/pager"},
	}}, cards.Person{Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	st.SetChannelUses(func(context.Context, []string) (map[string][]string, error) {
		return map[string][]string{saved.Channels[0].ID: {"kafka.under-replicated"}}, nil
	})
	srv, c, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Cards = st })
	resp, body := send(t, c, http.MethodPut, srv.URL+"/api/v1/aiops/notifications", `{"link":"","channels":[]}`)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "Pager-bridge cannot be removed: the signature kafka.under-replicated names it, in pilot or live") || strings.Contains(body, "a signature in pilot or live names the channel:") {
		t.Fatalf("%s %s", resp.Status, body)
	}
}
