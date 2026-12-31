package casework

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/ai/prompttest"
	"github.com/ucesys/221b/server/internal/issues"
)

const likelyAnswer = `{"summary": "Read the pod.", "cause": "The disk is slow.", "confidence": "likely", "evidence": ["shop/Pod/web-1: probe timed out"], "ruledOut": ["shop/Deployment/web: image pulls fine"], "fix": {"summary": "", "commands": []}, "proposals": []}`

// A cause the Troubleshooter could not confirm is likely to everyone who
// is told it next: the second analysis, the RCA's draft, the case's
// conversation and a proposed change's (PT-02).
func TestALikelyCauseIsPassedOnAsLikelyPT02(t *testing.T) {
	w := setup(t)
	w.jobOn(t, true)
	ctx := context.Background()
	w.agents.answer = likelyAnswer
	if _, err := w.svc.Create(ctx, NewCase{Title: "The shop is slow", Cluster: "prod", Resource: "shop/Deployment/web", Priority: pr(2)}, olivia); err != nil {
		t.Fatal(err)
	}
	w.svc.Wait()
	first := w.get(t, "C-1")
	if first.Analysis == nil || first.Analysis.Confidence != "likely" {
		t.Fatalf("the analysis: %+v", first.Analysis)
	}
	if _, err := w.svc.Analyze(ctx, "C-1", sam); err != nil {
		t.Fatal(err)
	}
	w.svc.Wait()
	tr, err := w.svc.Trouble(ctx, sam, "C-1", true)
	if err != nil {
		t.Fatal(err)
	}
	for who, text := range map[string]string{
		"the second analysis":     w.agents.last(),
		"the RCA's draft":         task(request{Case: infoOf(first), Draft: true}, "prod", ""),
		"the case's conversation": tr.Context,
		"a proposed change":       w.svc.CasesText(ctx, []string{"C-1"}),
	} {
		if !strings.Contains(text, "cause (likely, not confirmed): The disk is slow.") {
			t.Errorf("%s is told the likely cause as the cause:\n%s", who, text)
		}
	}
	if !strings.Contains(tr.Context, "ruled out: shop/Deployment/web: image pulls fine") {
		t.Errorf("the case's conversation is not told what was ruled out:\n%s", tr.Context)
	}
	w.agents.answer = strings.Replace(likelyAnswer, `"likely"`, `"confirmed"`, 1)
	if _, err := w.svc.Analyze(ctx, "C-1", sam); err != nil {
		t.Fatal(err)
	}
	w.svc.Wait()
	if text := w.svc.CasesText(ctx, []string{"C-1"}); !strings.Contains(text, "\ncause: The disk is slow.") {
		t.Errorf("a confirmed cause: %s", text)
	}
}

// A case people wrote on at length gives its agent the latest messages,
// which say why it was sent back, and says how many earlier it left out
// (PT-04).
func TestTheLatestMessagesReachTheAgentPT04(t *testing.T) {
	w := setup(t)
	w.jobOn(t, true)
	ctx := context.Background()
	if _, err := w.svc.Create(ctx, NewCase{Title: "The shop is slow", Cluster: "prod", Resource: "shop/Deployment/web", Priority: pr(2)}, olivia); err != nil {
		t.Fatal(err)
	}
	w.svc.Wait()
	for i := 1; i <= 25; i++ {
		w.now = w.now.Add(time.Minute)
		if _, err := w.svc.Say(ctx, "C-1", Message{Text: fmt.Sprintf("message number %d.", i), Internal: true}, sam); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.svc.Analyze(ctx, "C-1", sam); err != nil {
		t.Fatal(err)
	}
	w.svc.Wait()
	got := w.agents.last()
	if strings.Contains(got, "message number 5.") || !strings.Contains(got, "message number 6.") || !strings.Contains(got, "message number 25.") {
		t.Errorf("the messages told are not the latest 20:\n%s", got)
	}
	if !strings.Contains(got, "(5 earlier messages left out)") {
		t.Errorf("nothing says that messages were left out:\n%s", got)
	}
}

// An analysis whose answer has no block the console can read is asked for
// the block once more, as the other jobs' answers are (PT-08; PM-C6).
func TestAnAnalysisWithNoBlockIsAskedForOnceMorePT08(t *testing.T) {
	w := setup(t)
	w.jobOn(t, true)
	ctx := context.Background()
	w.agents.answer = `{"summary": "cut here`
	if _, err := w.svc.Create(ctx, NewCase{Title: "The shop is slow", Cluster: "prod", Resource: "shop/Deployment/web", Priority: pr(2)}, olivia); err != nil {
		t.Fatal(err)
	}
	w.svc.Wait()
	w.agents.mu.Lock()
	tasks := append([]string(nil), w.agents.tasks...)
	w.agents.mu.Unlock()
	if len(tasks) != 2 || !strings.HasPrefix(tasks[1], tasks[0]) || !strings.Contains(tasks[1], "Send only the block now") || !strings.Contains(tasks[1], "<answer>") {
		t.Fatalf("%d tasks; the last: %.600s", len(tasks), tasks[len(tasks)-1])
	}
	if a := w.get(t, "C-1").Analysis; a == nil || a.Error == "" {
		t.Errorf("an analysis read from no block: %+v", a)
	}
}

// The test case that ships for a case sent back asks as the job does (PT,
// step 2): its cause still holds, so an answer that only says what is new
// would wipe it out.
func TestTheShippedCaseOfACaseSentBackAsksAsTheJobDoes(t *testing.T) {
	at := time.Date(2026, 11, 20, 9, 5, 0, 0, time.UTC)
	c := caseInfo{ID: "C-31", Number: 31, Title: "cache-0 keeps restarting", Priority: 2, Cluster: "local", Resource: "shop/StatefulSet/cache",
		Detail:   "The cache restarts every hour or so, and the shop is slow until it is warm again.",
		Source:   Source{Kind: SourceFinding, Finding: "R-8.1", Run: "R-8", Check: "pod.oomkilled", Severity: "warning"},
		Messages: []string{"2026-11-20 09:50 UTC (operator): It restarted again at 09:41. Is it really the memory? Nothing was changed on it."},
		Analysis: &Analysis{Run: "R-9", At: at, Summary: "The cache is killed for memory while it loads its snapshot.", Cause: "Its container may use 256Mi, and the cache is told it may use 512 MB.", Confidence: "confirmed",
			Evidence: []string{"shop/Pod/cache-0: Last State Terminated, Reason OOMKilled"}, Fix: Fix{Summary: "Raise the memory limit of the StatefulSet cache to 1Gi."}}}
	prompttest.Case(t, "base-troubleshooter-case-1", task(request{Case: c}, "lab", AnalysisTask))
}

// The two cases that ship for an RCA's draft ask as the job does: one with
// a record that says it all, one with a record that does not say why.
func TestTheShippedCasesOfAnRCADraftAskAsTheJobDoes(t *testing.T) {
	at := time.Date(2026, 11, 20, 10, 20, 0, 0, time.UTC)
	c := caseInfo{ID: "C-31", Number: 31, Title: "cache-0 keeps restarting", Priority: 2, Cluster: "local", Resource: "shop/StatefulSet/cache",
		Detail:   "The cache restarts every hour or so, and the shop is slow until it is warm again.",
		Source:   Source{Kind: SourceFinding, Finding: "R-8.1", Run: "R-8", Check: "pod.oomkilled", Severity: "warning"},
		Messages: []string{"2026-11-20 09:20 UTC (operator): The first kill was at 07:12, after the snapshot had grown overnight. Nothing was rolled out.", "2026-11-20 10:15 UTC (operator): No restart since the new limit; the shop is fast again."},
		Analysis: &Analysis{Run: "R-9", At: at, Summary: "The cache is killed for memory while it loads its snapshot.", Cause: "Its container may use 256Mi, and the cache is told it may use 512 MB.", Confidence: "confirmed",
			Evidence: []string{"shop/Pod/cache-0: Last State Terminated, Reason OOMKilled"}, Fix: Fix{Summary: "Raise the memory limit of the StatefulSet cache to 1Gi."}},
		History: []Event{{At: at.Add(-80 * time.Minute), What: "Case opened", By: issues.Actor{Name: "Nightly audit", Kind: issues.ActorAgent}}, {At: at.Add(-50 * time.Minute), What: "Fix applied", By: issues.Actor{Name: "Ann", Kind: issues.ActorPerson}}}}
	prompttest.Case(t, "base-troubleshooter-rca-1", task(request{Case: c, Draft: true, Cards: []CardRef{{ID: "PC-9", Title: "Raise the cache's memory limit to 1Gi", State: "applied"}}}, "lab", AnalysisTask))
	c = caseInfo{ID: "C-44", Number: 44, Title: "mailer-0 stopped sending mail", Priority: 3, Cluster: "local", Resource: "shop/Pod/mailer-0",
		Detail:   "Order confirmations are not going out. The pod is Running and ready.",
		Source:   Source{Kind: SourceManual},
		Messages: []string{"2026-11-20 10:05 UTC (operator): Its log was silent, no error. I deleted the pod and the new one sends again. The old log is gone."}}
	prompttest.Case(t, "base-troubleshooter-rca-2", task(request{Case: c, Draft: true}, "lab", AnalysisTask))
}

// What an agent is told of a case's conversation and history says that its
// times are UTC, as the RCA's "began" is asked for.
func TestACasesTimesAreSaidToBeUTC(t *testing.T) {
	at := time.Date(2026, 11, 20, 1, 20, 0, 0, time.FixedZone("", -8*3600))
	c := infoOf(View{Brief: Brief{ID: "C-31", Number: 31, Title: "cache-0 keeps restarting"}, Messages: []issues.Message{{At: at, Kind: "operator", Text: "The first kill was at 07:12."}}, History: []Event{{At: at, What: "Case opened"}}})
	asked := task(request{Case: c, Draft: true}, "lab", AnalysisTask)
	for _, want := range []string{"2026-11-20 09:20 UTC (operator): The first kill", "2026-11-20 09:20 UTC Case opened"} {
		if !strings.Contains(asked, want) {
			t.Errorf("the draft is not told %q:\n%s", want, asked)
		}
	}
}
