package views

import "testing"

// A pod that is gone is known by its name alone (HM-27).
func TestThePodsAWorkloadMade(t *testing.T) {
	for _, c := range []struct {
		kind, workload, pod string
		want                bool
	}{
		{"Deployment", "web", "web-7d9f8b6c5d-x2x4z", true},
		{"Deployment", "web", "web-api-7d9f8b6c5d-x2x4z", false},
		{"Deployment", "web", "web", false},
		{"StatefulSet", "data", "data-0", true},
		{"StatefulSet", "data", "data-old-0", false},
		{"DaemonSet", "agent", "agent-x2x4z", true},
		{"CronJob", "import", "import-29450040-x2x4z", true},
		{"Job", "import-29450040", "import-29450040-x2x4z", true},
		{"Pod", "web", "web-1", false},
	} {
		if got := MadeBy(c.kind, c.workload, c.pod); got != c.want {
			t.Errorf("%s %s made %s: %v", c.kind, c.workload, c.pod, got)
		}
	}
	if !ClaimOf("data", "disk-data-0") || ClaimOf("data", "data-0") || ClaimOf("data", "disk-data-old-0") {
		t.Error("the claims of a StatefulSet")
	}
}
