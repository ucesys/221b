package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/schedule"
	"github.com/ucesys/221b/server/internal/settings"
)

// --- Beside Home's rows (HM-22 to HM-25) ---

var asideNow = time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)

func dueTexts(list []homeDue) []string {
	out := []string{}
	for _, d := range list {
		out = append(out, d.Text)
	}
	return out
}

func didLines(list []homeDid) []string {
	out := []string{}
	for _, d := range list {
		out = append(out, d.Agent+" "+d.Text)
	}
	return out
}

func sameLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n  %s\nwant:\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// Each line of Coming up is there within its limit, and not a minute
// outside it (HM-23).
func TestHomeComingUpAndItsLimits(t *testing.T) {
	cred := func(in time.Duration) ([]homeConn, *homeGathered, []home.Thing) {
		at := asideNow.Add(in)
		return []homeConn{{id: "dev", name: "Development", expires: &at}}, &homeGathered{}, nil
	}
	thing := func(th home.Thing) ([]homeConn, *homeGathered, []home.Thing) {
		return nil, &homeGathered{}, []home.Thing{th}
	}
	job := func(on bool, sp schedule.Spec, in time.Duration) ([]homeConn, *homeGathered, []home.Thing) {
		v := jobs.View{Label: "Nightly audit", Next: asideNow.Add(in)}
		v.ID, v.On, v.When.Schedule = "audit", on, &sp
		return nil, &homeGathered{jobs: []jobs.View{v}}, nil
	}
	cert := func(in time.Duration) ([]homeConn, *homeGathered, []home.Thing) {
		return nil, &homeGathered{certs: []homeDue{{At: asideNow.Add(in), Text: "The certificate of shop.example.com expires", Kind: "object", within: comingCredentials}}}, nil
	}
	mine := func(what string, in time.Duration, is bool) home.Thing {
		return home.Thing{ID: "case/C-4", Ref: "C-4", Kind: home.Case, Title: "web is slow", Mine: is, Due: asideNow.Add(in), DueWhat: what}
	}
	trend := func(in time.Duration) home.Thing {
		return home.Thing{ID: "anomaly/t", Kind: home.Anomaly, Title: "data-0 fills up", Expect: &home.Expect{By: asideNow.Add(in)}}
	}
	warn := func(in time.Duration, past bool) home.Thing {
		return home.Thing{ID: "anomaly/w", Kind: home.Warning, Past: past, Expect: &home.Expect{By: asideNow.Add(in), Text: "web runs out of memory"}}
	}
	day := 24 * time.Hour
	at := schedule.Spec{Kind: schedule.Daily, At: "02:00"}
	type made func() ([]homeConn, *homeGathered, []home.Thing)
	for _, c := range []struct {
		name string
		in   made
		want string
	}{
		{"a credential within 21 days", func() ([]homeConn, *homeGathered, []home.Thing) { return cred(21 * day) }, "The credential for Development expires"},
		{"a credential later", func() ([]homeConn, *homeGathered, []home.Thing) { return cred(21*day + time.Minute) }, ""},
		{"a credential that expired", func() ([]homeConn, *homeGathered, []home.Thing) { return cred(-time.Minute) }, ""},
		{"a certificate within 21 days", func() ([]homeConn, *homeGathered, []home.Thing) { return cert(21 * day) }, "The certificate of shop.example.com expires"},
		{"a certificate later", func() ([]homeConn, *homeGathered, []home.Thing) { return cert(21*day + time.Minute) }, ""},
		{"a warning until it is due", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(warn(40*day, false)) }, "web runs out of memory"},
		{"a warning past due", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(warn(-time.Minute, false)) }, ""},
		{"a warning that ended", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(warn(time.Hour, true)) }, ""},
		{"a trend within a day", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(trend(day)) }, "data-0 fills up"},
		{"a trend later", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(trend(day + time.Minute)) }, ""},
		{"a reply within a day", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(mine("reply", day, true)) }, "A reply to the reporter is due"},
		{"a fix within a day", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(mine("fix", day, true)) }, "A fix is due"},
		{"a fix later", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(mine("fix", day+time.Minute, true)) }, ""},
		{"a fix of somebody else", func() ([]homeConn, *homeGathered, []home.Thing) { return thing(mine("fix", time.Hour, false)) }, ""},
		{"a daily job within a week", func() ([]homeConn, *homeGathered, []home.Thing) { return job(true, at, 17*time.Hour) }, "Nightly audit"},
		{"a job after more than a week", func() ([]homeConn, *homeGathered, []home.Thing) {
			return job(true, schedule.Spec{Kind: schedule.Cron, Cron: "0 2 1 * *"}, 7*day+time.Minute)
		}, ""},
		{"a job turned off", func() ([]homeConn, *homeGathered, []home.Thing) { return job(false, at, 17*time.Hour) }, ""},
		{"a job of every 6 hours", func() ([]homeConn, *homeGathered, []home.Thing) {
			return job(true, schedule.Spec{Kind: schedule.Hours, At: "02:00", Every: 6}, 17*time.Hour)
		}, ""},
		{"a job of twice a day", func() ([]homeConn, *homeGathered, []home.Thing) {
			return job(true, schedule.Spec{Kind: schedule.Cron, Cron: "0 2,8 * * *"}, 17*time.Hour)
		}, ""},
	} {
		conns, g, things := c.in()
		got := strings.Join(dueTexts(g.homeComing(conns, "", things, asideNow)), "; ")
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	// The soonest first, and six at most.
	var many []homeDue
	for i := 9; i > 0; i-- {
		many = append(many, homeDue{At: asideNow.Add(time.Duration(i) * time.Hour), Text: string(rune('0' + i))})
	}
	sameLines(t, "the six soonest", dueTexts(comingUp(many, asideNow)), []string{"1", "2", "3", "4", "5", "6"})

	// For the apps of a person no cluster's credential is their matter.
	conns, g, _ := cred(day)
	if got := g.homeComing(conns, homeOfApps, nil, asideNow); len(got) != 0 {
		t.Errorf("the apps view: %v", dueTexts(got))
	}
}

// The night the clocks go forward is no reason to call a daily job one
// that runs more often.
func TestADailyJobIsDailyWhenTheClocksChange(t *testing.T) {
	sp := schedule.Spec{Kind: schedule.Daily, At: "04:00", TimeZone: "America/Los_Angeles"}
	s, err := schedule.Parse(sp)
	if err != nil {
		t.Fatal(err)
	}
	if next := s.Next(time.Date(2026, 3, 7, 0, 0, 0, 0, time.UTC)); !daily(&sp, next) {
		t.Error("a daily job is not daily in the week of March 8")
	}
}

// What the agents did, a line each, a failed run first (HM-24).
func TestHomeWhatTheAgentsDid(t *testing.T) {
	ago := func(h int) time.Time { return asideNow.Add(-time.Duration(h) * time.Hour) }
	view := func(id, kind, agent string) jobs.View {
		v := jobs.View{Label: id, AgentName: agent}
		v.ID, v.Kind = id, kind
		return v
	}
	of := map[string]jobs.View{
		"cases":   view("Case analysis", jobs.KindCase, "Troubleshooter"),
		"audit":   view("Nightly audit", jobs.KindAudit, "Auditor"),
		"digest":  view("Daily digest", jobs.KindDigest, "Watson"),
		"triage":  view("Anomaly triage", jobs.KindAnomalyTriage, "Wiggins"),
		"backup":  view("Backup", jobs.KindBackup, ""),
		"reports": view("Report triage", jobs.KindTriage, "Clerk"),
		"learn":   view("Signature suggestions", jobs.KindSignature, "Learner"),
		"room":    view("Capacity review", jobs.KindCapacity, "Surveyor"),
	}
	run := func(job, status, ref string, h int, on ...string) jobs.RunBrief {
		return jobs.RunBrief{ID: job + "-" + ref, Job: job, Label: of[job].Label, Status: status, Ref: ref, Ended: ago(h), Clusters: on}
	}
	digest := run("digest", jobs.StatusFailed, "", 5)
	digest.Note = "The provider answered 529\nand more"
	runs := []jobs.RunBrief{
		run("cases", jobs.StatusOK, "case:C-41", 1),
		run("cases", jobs.StatusOK, "case:C-40", 2),
		run("cases", jobs.StatusOK, "case:C-40", 3),
		run("triage", jobs.StatusOK, "x", 4),
		digest,
		run("backup", jobs.StatusOK, "", 6),
		run("audit", jobs.StatusOK, "", 7, "a", "b", "c", "d"),
		run("reports", jobs.StatusSkipped, "report:9", 7),
		run("reports", jobs.StatusOK, "report:8", 20),
	}
	card := func(id, by, kind string, h int) cards.Card {
		return cards.Card{ID: id, ProposedBy: &cards.Actor{Name: by, Kind: kind}, Created: ago(h)}
	}
	made := []cards.Card{card("PC-12", "Change planner", cards.ActorAgent, 3), card("PC-11", "Change planner", cards.ActorAgent, 30), card("PC-10", "ann", cards.ActorPerson, 2)}
	answered := ago(4)
	judged := func(id string, dismissed bool) anomalyRow {
		a := anomalyRow{AnomalyID: id, Began: ago(20), Triage: &anomalyTriage{State: lestrade.TriageAnswered, Answered: &answered}}
		if dismissed {
			a.Dismissed = &anomalyDismissal{ByWiggins: true}
		}
		return a
	}
	anomalies := []anomalyRow{judged("1", true), judged("2", false), judged("3", false)}

	got := homeAgents(runs, of, made, anomalies, ago(12), false)
	sameLines(t, "what the agents did", didLines(got), []string{
		`Watson did not finish "Daily digest": The provider answered 529`,
		"Troubleshooter analyzed C-40 and C-41",
		"Change planner proposed PC-12",
		"Wiggins dismissed 1 of 3 anomalies",
		"Auditor checked 4 clusters and found nothing new",
	})
	if !got[0].Failed || got[0].Kind != "run" || got[0].ID != digest.ID {
		t.Errorf("the failed run %+v", got[0])
	}
	learned := []jobs.RunBrief{run("learn", jobs.StatusOK, "case:C-41", 1), run("room", jobs.StatusOK, "", 2)}
	sameLines(t, "what was learned", didLines(homeAgents(learned, of, nil, []anomalyRow{}, ago(12), false)),
		[]string{"Learner looked for a signature in 1 closed case", "Surveyor reviewed the capacity"})
	// On a quiet day the one that raised nothing says so.
	sameLines(t, "a quiet day", didLines(homeAgents(nil, of, nil, []anomalyRow{}, ago(12), true)), []string{"Lestrade raised nothing"})
	sameLines(t, "nothing done", didLines(homeAgents(nil, of, nil, []anomalyRow{}, ago(12), false)), []string{})
	// Anomalies that could not be read are not said to be none.
	sameLines(t, "anomalies not read", didLines(homeAgents(nil, of, nil, nil, ago(12), true)), []string{})
}

// What came and went is counted once for an object, and not when it is on
// again or a row has it (HM-22).
func TestHomeWhatClearedByItself(t *testing.T) {
	since := asideNow.Add(-10 * time.Hour)
	alert := func(name string, began, ended time.Duration) alerthistory.Alert {
		a := alerthistory.Alert{Cluster: "local", Namespace: "shop", Kind: "pod", Name: name, Began: since.Add(began)}
		if ended != 0 {
			e := since.Add(ended)
			a.Ended = &e
		}
		return a
	}
	h := time.Hour
	list := []alerthistory.Alert{
		alert("once", h, 2*h),
		alert("twice", h, 2*h), alert("twice", 3*h, 4*h),
		alert("on-again", h, 2*h), alert("on-again", 3*h, 0),
		alert("before", -h, 2*h),
	}
	on := map[string]bool{"alert/local/" + list[3].Key(): true, "anomaly/kept": true}
	anomalies := []anomalyRow{
		{AnomalyID: "gone", Began: since.Add(h)},
		{AnomalyID: "kept", Began: since.Add(h)},
		{AnomalyID: "active", Began: since.Add(h), Active: true},
		{AnomalyID: "old", Began: since.Add(-h)},
	}
	if got := clearedSince(list, on, anomalies, since); got != 3 {
		t.Errorf("%d cleared, want once, twice and the anomaly", got)
	}
}

// With no row left Home offers the oldest cases of P3 and P4, and with one
// it does not (HM-25).
func TestHomeAQuietDay(t *testing.T) {
	w := newHomeWorld(t, nil)
	sam := signIn(t, w.srv, "sam")
	for _, title := range []string{"one", "two", "three", "four"} {
		w.newCase(t, sam, `{"title":"`+title+`","priority":4,"cluster":"local"}`)
	}
	a, body := askHome(t, sam, w.srv.URL)
	if a.Total != 0 || a.Quiet == nil {
		t.Fatalf("not quiet: %v %s", rowTitles(a), body)
	}
	var got []string
	for _, c := range a.Quiet.Cases {
		got = append(got, c.Title)
	}
	sameLines(t, "when you have time", got, []string{"one", "two", "three"})
	if !strings.Contains(body, `"images":[]`) || !strings.Contains(body, `"coming":[`) {
		t.Errorf("a list is null: %s", body)
	}
	w.nodeDown("n1")
	if a, _ := askHome(t, sam, w.srv.URL); a.Total == 0 || a.Quiet != nil {
		t.Errorf("%d rows, quiet %+v", a.Total, a.Quiet)
	}
}

// What the agents did and what was spent is for who sees every namespace.
func TestHomeTheAgentsAreNotForAnApp(t *testing.T) {
	w := newHomeWorld(t, webOnly)
	a, body := askHome(t, signIn(t, w.srv, "adam"), w.srv.URL)
	if a.View != homeOfApps || a.Agents != nil || strings.Contains(body, "spentUSD") {
		t.Errorf("an Admin of web has %s", body)
	}
	if a, body := askHome(t, signIn(t, w.srv, "sue"), w.srv.URL); a.View == homeOfApps || !strings.Contains(body, "spentUSD") {
		t.Errorf("a SuperViewer has %s", body)
	}
}

// One figure for the day: the agents' ledger holds what the jobs spent, and
// who does not see it has the jobs' (HM-24).
func TestHomeSpentIsOneFigure(t *testing.T) {
	all, js := 3.42, 1.10
	for _, c := range []struct {
		name string
		sp   *homeSpend
		want *float64
	}{
		{"a SuperAdmin", &homeSpend{State: homeReady, AIUSD: &all, JobsUSD: &js}, &all},
		{"a SuperViewer", &homeSpend{State: homeReady, JobsUSD: &js}, &js},
		{"nobody's", nil, nil},
		{"not read", &homeSpend{State: homeFailed}, nil},
	} {
		if got := c.sp.figure(); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// Nobody has a figure while costs are hidden (CF-40).
func TestHomeSpendsNothingWhenCostsAreHidden(t *testing.T) {
	st := settings.NewService(t.Context(), &settings.Memory{}, settings.Default, quietLog(), nil)
	w := newHomeWorld(t, nil, func(o *Options) { o.Settings = st })
	sam := signIn(t, w.srv, "sam")
	if _, body := askHome(t, sam, w.srv.URL); !strings.Contains(body, "spentUSD") {
		t.Errorf("no spend while costs show: %s", body)
	}
	if _, err := st.UpdateCosts(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if _, body := askHome(t, sam, w.srv.URL); strings.Contains(body, "spentUSD") {
		t.Errorf("the spend is in %s", body)
	}
}
