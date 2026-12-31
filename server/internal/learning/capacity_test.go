package learning

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func findingOf(r Review, name, check string) (CapacityFinding, bool) {
	for _, f := range r.Findings {
		if f.Object.Name == name && f.Check == check {
			return f, true
		}
	}
	return CapacityFinding{}, false
}

// MX-31: the claim on course to fill in three days and the workload whose
// requests are far from its use, and nothing of the healthy ones.
func TestTheCapacityReviewFindsWhatFillsInThreeDays(t *testing.T) {
	r, err := MeasureCapacity(context.Background(), simQuerier(t, t0, map[string]time.Time{"capacity-week": t0}), nil, "c1", t0)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range r.Findings {
		t.Logf("%s: %s", f.Kind, lineOf(f))
	}
	if len(r.Notes) != 0 {
		t.Errorf("notes: %q", r.Notes)
	}
	disk, ok := findingOf(r, "data-ledger-0", "volume.space")
	if !ok || disk.Kind != CapacityTrend || disk.Object.Namespace != "storage" || !strings.Contains(disk.Detail, "in about 3 days") {
		t.Errorf("the claim is %+v, want full in about 3 days", disk)
	}
	if in := disk.From.Sub(t0); in < 60*time.Hour || in > 84*time.Hour {
		t.Errorf("it fills in %s, want 72h", in)
	}
	cpu, ok := findingOf(r, "report-builder", "vcpu")
	if !ok || cpu.Kind != CapacityRequest || cpu.Object.Kind != "Deployment" || cpu.Against != 8 || cpu.Now > 0.21 || cpu.Now < 0.19 {
		t.Errorf("the vCPU of report-builder is %+v, want 0.2 of 8", cpu)
	}
	if mem, ok := findingOf(r, "report-builder", "memory"); !ok || mem.Against != 16<<30 || mem.Now != 2<<30 {
		t.Errorf("the memory of report-builder is %+v, want 2 of 16 GiB", mem)
	}
	if _, ok := findingOf(r, "w-09", "idle"); !ok {
		t.Error("the empty node is not found")
	}
	if len(r.Findings) != 4 {
		t.Errorf("%d findings, want 4: the healthy claim and workload have none", len(r.Findings))
	}
	report := reportOf(r)
	if a, b := strings.Index(report, "data-ledger-0"), strings.Index(report, "report-builder"); a < 0 || b < a {
		t.Errorf("the report does not begin with what fills up:\n%s", report)
	}
}

func TestAStoreOfADayIsNotReviewed(t *testing.T) {
	_, err := MeasureCapacity(context.Background(), simQuerier(t, t0, map[string]time.Time{"leak-day": t0}), nil, "c1", t0)
	if !errors.Is(err, ErrTooYoung) {
		t.Errorf("a store of a day is reviewed: %v", err)
	}
}
