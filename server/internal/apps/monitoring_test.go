package apps

import (
	"errors"
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The preset the server embeds is deploy/prometheus-preset/values.yaml, byte
// for byte, so that the two cannot drift (MX-38); and its first lines name
// the chart and version the card installs.
func TestMonitoringPresetIsTheDeployedFile(t *testing.T) {
	b, err := os.ReadFile("../../../deploy/prometheus-preset/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != MonitoringPreset() {
		t.Fatal("server/internal/apps/monitoring-preset.yaml differs from deploy/prometheus-preset/values.yaml: copy the file again")
	}
	if !strings.Contains(MonitoringPreset(), MonitoringChart+" \\\n#     --version "+MonitoringVersion+" ") {
		t.Fatalf("the preset's command does not name %s at %s", MonitoringChart, MonitoringVersion)
	}
	if s := MonitoringSource(); s.Kind != KindOCI || s.ChartRef() != MonitoringChart || s.Ref != MonitoringVersion {
		t.Fatalf("the source: %+v", s)
	}
}

func goodMonitoring() MonitoringInput {
	return MonitoringInput{Namespace: "monitoring", Release: "prometheus", Days: 30, Size: "20Gi", StorageClass: "fast-ssd",
		Subject: MonitoringSubject{Kind: "ServiceAccount", Name: "console-221b", Namespace: "ops"}}
}

// The answers go where the preset's README says, and nothing else of the
// preset changes.
func TestMonitoringValuesFillThePreset(t *testing.T) {
	text, err := MonitoringValues(goodMonitoring())
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Server struct {
			Retention        string `json:"retention"`
			ReplicaCount     int    `json:"replicaCount"`
			PersistentVolume struct {
				Size         string `json:"size"`
				StorageClass string `json:"storageClass"`
			} `json:"persistentVolume"`
		} `json:"server"`
		Alertmanager struct{ Enabled bool } `json:"alertmanager"`
		Push         struct{ Enabled bool } `json:"prometheus-pushgateway"`
		KSM          struct{ Enabled bool } `json:"kube-state-metrics"`
		Node         struct{ Enabled bool } `json:"prometheus-node-exporter"`
		Own          struct {
			Subject MonitoringSubject `json:"subject"`
		} `json:"221b"`
		Extra []string `json:"extraManifests"`
	}
	if err := yaml.Unmarshal([]byte(text), &v); err != nil {
		t.Fatal(err)
	}
	if v.Server.Retention != "30d" || v.Server.PersistentVolume.Size != "20Gi" || v.Server.PersistentVolume.StorageClass != "fast-ssd" || v.Server.ReplicaCount != 1 {
		t.Fatalf("the server: %+v", v.Server)
	}
	if v.Alertmanager.Enabled || v.Push.Enabled || !v.KSM.Enabled || !v.Node.Enabled {
		t.Fatalf("the switches: %+v", v)
	}
	if v.Own.Subject != (MonitoringSubject{Kind: "ServiceAccount", Name: "console-221b", Namespace: "ops"}) {
		t.Fatalf("the subject: %+v", v.Own.Subject)
	}
	if len(v.Extra) != 2 || !strings.Contains(v.Extra[0], `resources: ["services/proxy"]`) || !strings.Contains(v.Extra[1], "kind: RoleBinding") {
		t.Fatalf("the Role travels in extraManifests: %q", v.Extra)
	}
	// Only the four places change: the rest is the preset's, comments
	// included.
	if strings.Count(text, "\n") != strings.Count(MonitoringPreset(), "\n") || !strings.HasPrefix(text, MonitoringPreset()[:200]) {
		t.Fatal("more than the answers changed")
	}
	// The default class is the empty one; a User is bound without a namespace.
	in := goodMonitoring()
	in.StorageClass, in.Subject = "", MonitoringSubject{Kind: "User", Name: "console@example.com"}
	text, err = MonitoringValues(in)
	if err != nil || !strings.Contains(text, "    storageClass: \"\"\n") || !strings.Contains(text, "    kind: User\n    name: \"console@example.com\"\n    namespace: \"\"\n") {
		t.Fatalf("%v\n%s", err, text)
	}
}

// What cannot be installed is refused with the reason, before any value is
// written into the text.
func TestMonitoringInputRefusals(t *testing.T) {
	for name, edit := range map[string]func(*MonitoringInput){
		"namespace":          func(in *MonitoringInput) { in.Namespace = "Monitoring" },
		"namespace too long": func(in *MonitoringInput) { in.Namespace = strings.Repeat("m", 64) },
		"release":            func(in *MonitoringInput) { in.Release = "prom_etheus" },
		"release too long":   func(in *MonitoringInput) { in.Release = strings.Repeat("p", 54) },
		"no days":            func(in *MonitoringInput) { in.Days = 0 },
		"too many days":      func(in *MonitoringInput) { in.Days = 3651 },
		"size words":         func(in *MonitoringInput) { in.Size = "20 GB" },
		"size yaml":          func(in *MonitoringInput) { in.Size = "20Gi\n  evil: true" },
		"size too small":     func(in *MonitoringInput) { in.Size = "512Mi" },
		"class":              func(in *MonitoringInput) { in.StorageClass = "fast\"\nevil: true" },
		"half a subject":     func(in *MonitoringInput) { in.Subject = MonitoringSubject{Name: "x"} },
		"subject kind":       func(in *MonitoringInput) { in.Subject.Kind = "Node" },
		"subject quote":      func(in *MonitoringInput) { in.Subject = MonitoringSubject{Kind: "User", Name: "a\"b"} },
		"sa without ns":      func(in *MonitoringInput) { in.Subject.Namespace = "" },
	} {
		in := goodMonitoring()
		edit(&in)
		if _, err := MonitoringValues(in); !errors.Is(err, ErrMonitoring) {
			t.Errorf("%s: %v", name, err)
		}
	}
	in := goodMonitoring()
	in.Namespace, in.Size = "  monitoring ", " 1Gi "
	if _, err := MonitoringValues(in); err != nil {
		t.Fatalf("answers are trimmed: %v", err)
	}
	// Without the account, the preset's empty subject stays: the chart
	// refuses it, so such values are only shown.
	in.Subject = MonitoringSubject{}
	text, err := MonitoringValues(in)
	if err != nil || !strings.Contains(text, presetSubject) {
		t.Fatalf("%v\n%s", err, text)
	}
}

// The account a connection signs in as is the RoleBinding's subject.
func TestMonitoringSubjectOf(t *testing.T) {
	for who, want := range map[string]MonitoringSubject{
		"system:serviceaccount:ops:console-221b": {Kind: "ServiceAccount", Name: "console-221b", Namespace: "ops"},
		"console@example.com":                    {Kind: "User", Name: "console@example.com"},
		"":                                       {},
		"system:anonymous":                       {},
		"system:node:worker-1":                   {},
		"system:serviceaccount:ops":              {},
		"system:serviceaccount:Ops:x":            {},
		"a\"b":                                   {},
	} {
		got, ok := SubjectOf(who)
		if got != want || ok != (want.Kind != "") {
			t.Errorf("%q: %+v %v", who, got, ok)
		}
	}
}

// The server's name follows the chart's fullname rule.
func TestMonitoringServerName(t *testing.T) {
	for release, want := range map[string]string{
		"prometheus":            "prometheus-server",
		"my-prometheus":         "my-prometheus-server",
		"metrics":               "metrics-prometheus-server",
		strings.Repeat("a", 53): (strings.Repeat("a", 53) + "-prometheus-server")[:63],
		strings.Repeat("b", 51): strings.Repeat("b", 51) + "-prometheus", // cut at 63, the dash trimmed
	} {
		if got := MonitoringServer(release); got != want {
			t.Errorf("%s: %s, want %s", release, got, want)
		}
	}
	if MonitoringRole("prometheus") != "prometheus-server-221b" {
		t.Fatal(MonitoringRole("prometheus"))
	}
}
