package apps

import (
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
)

// --- Install monitoring (Phase 14, MX-38) ---
//
// Where a cluster has no Prometheus, Install monitoring proposes 221B's
// preset of the Prometheus community's "prometheus" chart as a release of
// its own, on one Watson card (docs/observability.md, "Installing it where
// there is none"). The preset is deploy/prometheus-preset/values.yaml; Go's
// embed cannot reach deploy/, so a copy of it is kept here, and a test holds
// the two to be the same file byte for byte. What the dialog asks is filled
// into that text, so that the values shown, kept and deployed are the
// preset's with five answers and the console's account, comments and all.

//go:embed monitoring-preset.yaml
var monitoringPreset string

// MonitoringPreset is the preset's values file as it is kept.
func MonitoringPreset() string { return monitoringPreset }

// The chart the preset is for, at the version this release of 221B was
// tested with (the preset's first lines name the same).
const (
	MonitoringChart   = "oci://ghcr.io/prometheus-community/charts/prometheus"
	MonitoringVersion = "31.0.2"
)

// What the dialog proposes before anyone changes it.
const (
	MonitoringNamespace = "monitoring"
	MonitoringRelease   = "prometheus"
	MonitoringDays      = 15
	MonitoringSize      = "8Gi"
	// MonitoringPort is the server's Service port in the chart.
	MonitoringPort = 80
)

// MonitoringMaxDays bounds how long data may be kept: ten years, as the
// history of alerts (1 to 3,650 days).
const MonitoringMaxDays = 3650

// MonitoringSubject is the account the console reaches the new server with:
// the subject of the RoleBinding in the release (the preset's 221b.subject).
type MonitoringSubject struct {
	// Kind is ServiceAccount, User or Group.
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// SubjectOf is the subject for the account a connection signs in as, as
// the API server names it: "system:serviceaccount:<namespace>:<name>" is a
// ServiceAccount, another name not under "system:" a User. Anything else
// (none, system:anonymous, a node) is no subject the console can bind.
func SubjectOf(who string) (MonitoringSubject, bool) {
	if rest, ok := strings.CutPrefix(who, "system:serviceaccount:"); ok {
		ns, name, ok := strings.Cut(rest, ":")
		if ok && len(validation.IsDNS1123Label(ns)) == 0 && len(validation.IsDNS1123Subdomain(name)) == 0 {
			return MonitoringSubject{Kind: "ServiceAccount", Name: name, Namespace: ns}, true
		}
		return MonitoringSubject{}, false
	}
	if who == "" || strings.HasPrefix(who, "system:") || strings.ContainsAny(who, "\n\r\t\"\\") || len(who) > 253 {
		return MonitoringSubject{}, false
	}
	return MonitoringSubject{Kind: "User", Name: who}, true
}

// MonitoringInput is what Install monitoring asks, and the account.
type MonitoringInput struct {
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
	// Days is how long data is kept (server.retention).
	Days int `json:"days"`
	// Size is the volume's size, a Kubernetes quantity such as 20Gi.
	Size string `json:"size"`
	// StorageClass is the volume's class; "" takes the cluster's default.
	StorageClass string            `json:"storageClass"`
	Subject      MonitoringSubject `json:"-"`
}

// ErrMonitoring is an answer Install monitoring cannot take.
var ErrMonitoring = errors.New("install monitoring")

func monitoringInvalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrMonitoring, fmt.Sprintf(format, a...))
}

// sizeForm is a volume size as people write it: a whole number of Mi, Gi
// or Ti.
var sizeForm = regexp.MustCompile(`^[1-9][0-9]{0,5}(Mi|Gi|Ti)$`)

// Check says what is wrong with the answers, and trims them.
func (in *MonitoringInput) Check() error {
	in.Namespace, in.Release = strings.TrimSpace(in.Namespace), strings.TrimSpace(in.Release)
	in.Size, in.StorageClass = strings.TrimSpace(in.Size), strings.TrimSpace(in.StorageClass)
	if len(validation.IsDNS1123Label(in.Namespace)) > 0 {
		return monitoringInvalid("the namespace is a name of lower-case letters, digits and dashes, up to 63 characters")
	}
	// Helm's own limit on a release's name is 53 characters.
	if len(validation.IsDNS1123Label(in.Release)) > 0 || len(in.Release) > 53 {
		return monitoringInvalid("the release's name is lower-case letters, digits and dashes, up to 53 characters")
	}
	if in.Days < 1 || in.Days > MonitoringMaxDays {
		return monitoringInvalid("keep data for 1 to %d days", MonitoringMaxDays)
	}
	if !sizeForm.MatchString(in.Size) {
		return monitoringInvalid("the volume's size is a whole number of Mi, Gi or Ti, such as 20Gi")
	}
	if q, err := resource.ParseQuantity(in.Size); err != nil || q.Cmp(resource.MustParse("1Gi")) < 0 {
		return monitoringInvalid("the volume needs 1Gi at least")
	}
	if in.StorageClass != "" && len(validation.IsDNS1123Subdomain(in.StorageClass)) > 0 {
		return monitoringInvalid("%q is not a storage class's name", in.StorageClass)
	}
	// The account is the console's own, never typed; none leaves the
	// preset's empty subject, for values shown to copy.
	switch s := in.Subject; s.Kind {
	case "":
		if s.Name != "" || s.Namespace != "" {
			return monitoringInvalid("the console's account is not known")
		}
	case "ServiceAccount":
		if len(validation.IsDNS1123Subdomain(s.Name)) > 0 || len(validation.IsDNS1123Label(s.Namespace)) > 0 {
			return monitoringInvalid("the console's ServiceAccount is not known")
		}
	case "User", "Group":
		if s.Name == "" || s.Namespace != "" || strings.ContainsAny(s.Name, "\n\r\t\"\\") {
			return monitoringInvalid("the console's account is not known")
		}
	default:
		return monitoringInvalid("the console's account is not known")
	}
	return nil
}

// The lines of the preset the answers replace: each is there once.
const (
	presetRetention = "  retention: 15d\n"
	presetSize      = "    size: 8Gi\n"
	presetClass     = "    storageClass: \"\"\n"
	presetSubject   = "  subject:\n    kind: ServiceAccount\n    name: \"\"\n    namespace: \"\"\n"
)

// MonitoringValues is the preset with the answers filled in, as it is shown,
// kept with the application and deployed. Without an account the preset's
// empty subject stays, which the chart refuses to install: such values are
// only shown, for someone to fill in and apply by hand.
func MonitoringValues(in MonitoringInput) (string, error) {
	if err := in.Check(); err != nil {
		return "", err
	}
	out := monitoringPreset
	for _, r := range []struct{ old, new string }{
		{presetRetention, "  retention: " + strconv.Itoa(in.Days) + "d\n"},
		{presetSize, "    size: " + in.Size + "\n"},
		{presetClass, "    storageClass: " + strconv.Quote(in.StorageClass) + "\n"},
		{presetSubject, subjectLines(in.Subject)},
	} {
		if strings.Count(out, r.old) != 1 {
			// The preset changed under this code: its test says so too.
			return "", fmt.Errorf("the monitoring preset has no line %q to fill in", strings.TrimSpace(r.old))
		}
		out = strings.Replace(out, r.old, r.new, 1)
	}
	return out, nil
}

func subjectLines(s MonitoringSubject) string {
	if s.Kind == "" {
		return presetSubject
	}
	return "  subject:\n    kind: " + s.Kind + "\n    name: " + strconv.Quote(s.Name) + "\n    namespace: " + strconv.Quote(s.Namespace) + "\n"
}

// MonitoringSource is the chart as an application's source.
func MonitoringSource() Source {
	s, err := ParseChartRef(MonitoringChart, MonitoringVersion)
	if err != nil {
		panic(err) // a constant
	}
	return s
}

// MonitoringServer is the name the chart gives the server's Deployment and
// Service: "<release>-server" when the release's name holds "prometheus",
// else "<release>-prometheus-server", cut to 63 characters (the chart's
// prometheus.server.fullname).
func MonitoringServer(release string) string {
	name := release + "-prometheus-server"
	if strings.Contains(release, "prometheus") {
		name = release + "-server"
	}
	if len(name) > 63 {
		name = name[:63]
	}
	return strings.TrimSuffix(name, "-")
}

// MonitoringRole is the name of the Role and RoleBinding the release makes
// for the console (the preset's extraManifests).
func MonitoringRole(release string) string { return MonitoringServer(release) + "-221b" }

// --- end of Install monitoring.
