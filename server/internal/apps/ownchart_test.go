package apps

import (
	"testing"

	"helm.sh/helm/v4/pkg/chart/v2/loader"
)

// 221B's own chart, which consoles deploy themselves with, names the JSON
// Schema draft by its web address: it is accepted without reading it, and
// a bad value is still refused (SEC-13).
func TestOwnChartPasses(t *testing.T) {
	ch, err := loader.Load("../../../deploy/helm/221b")
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Schema) == 0 {
		t.Fatal("no schema loaded")
	}
	if err := CheckValues(ch, map[string]any{}); err != nil {
		t.Fatalf("221B's own chart is refused: %v", err)
	}
	if err := CheckValues(ch, map[string]any{"secrets": map[string]any{"read": "false"}}); err == nil {
		t.Fatal("a quoted boolean was accepted: the schema was not checked")
	} else {
		t.Logf("a bad value is refused: %.200v", err)
	}
}
