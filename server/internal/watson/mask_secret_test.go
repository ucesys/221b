package watson

import (
	"strings"
	"testing"
)

// MX-54: kubectl label and annotate on a Secret are recorded with the value
// of every label and annotation they set, and of their selector, hidden,
// the keys kept; on anything else they stay as typed.
func TestALabelOrAnnotationOnASecretIsRecordedHidden(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"kubectl annotate secret db-creds -n shop --overwrite password=hunter2", "kubectl annotate secret db-creds -n shop --overwrite 'password=***'"},
		{"kubectl label secrets -l app=pay team=red -n shop --overwrite", "kubectl label secrets -l 'app=***' 'team=***' -n shop --overwrite"},
		{"kubectl label secrets --selector=app=pay,tier=x team=red -n shop", "kubectl label secrets --selector='app=***,tier=***' 'team=***' -n shop"},
		{"kubectl -n shop annotate secret/db-creds note='the pin is 0042'", "kubectl -n shop annotate secret/db-creds 'note=***'"},
		{"kubectl label configmap/app secret/db-creds k=hunter2 -n shop", "kubectl label configmap/app secret/db-creds 'k=***' -n shop"},
		{"kubectl label secret,configmap db-creds k=hunter2 -n shop", "kubectl label secret,configmap db-creds 'k=***' -n shop"},
		{"kubectl annotate secrets.v1 db-creds k=hunter2 -n shop", "kubectl annotate secrets.v1 db-creds 'k=***' -n shop"},
		// A selector however it is written: -l with its value right behind it
		// or after an =, and one that names a set.
		{"kubectl label secrets -lpin=0042 team=red -n shop", "kubectl label secrets -l'pin=***' 'team=***' -n shop"},
		{"kubectl label secrets -l=pin=0042 team- -n shop", "kubectl label secrets -l='pin=***' team- -n shop"},
		{"kubectl label secrets -Alpin=0042 team-", "kubectl label secrets -Al'pin=***' team-"},
		{"kubectl label secrets -l 'pin in (0042, hunter2),app,!old' team- -n shop", "kubectl label secrets -l 'pin in (***),app,!old' team- -n shop"},
		{"kubectl label secrets --selector='pin notin (0042),app!=pay' team- -n shop", "kubectl label secrets --selector='pin notin (***),app!=***' team- -n shop"},
		{"kubectl label secrets -l token=YWJjZA== team- -n shop", "kubectl label secrets -l 'token=***' team- -n shop"},
		{"kubectl label secrets -l app team- -n shop", "kubectl label secrets -l app team- -n shop"},
		// A line Watson refuses or cannot read is recorded too.
		{"sudo kubectl label secret db-creds pin=0042", "sudo kubectl label secret db-creds 'pin=***'"},
		{"kubectl label secret db-creds team=red note='the pin is 0042", "kubectl label secret db-creds ***"},
		{"kubectl annotate secrets -l 'pin in (0042) team-", "kubectl annotate secrets ***"},
		// A key taken off has no value; nothing to hide.
		{"kubectl label secret db-creds team- -n shop", "kubectl label secret db-creds team- -n shop"},
		// Not on a Secret, or not setting anything: as typed.
		{"kubectl label configmap app-config team=red -n shop", "kubectl label configmap app-config team=red -n shop"},
		{"kubectl label pod web-1 -n secret team=red", "kubectl label pod web-1 -n secret team=red"},
		{"kubectl get secrets -l app=pay -n shop", "kubectl get secrets -l app=pay -n shop"},
		{"kubectl delete secret db-creds -n shop", "kubectl delete secret db-creds -n shop"},
	} {
		got := MaskLine(c.line)
		if got != c.want {
			t.Errorf("MaskLine(%q)\n got  %q\n want %q", c.line, got, c.want)
		}
		// No value a Secret's line sets is left, and its keys are.
		if got != c.line {
			for _, v := range []string{"hunter2", "0042", "=pay", "=red", "=x"} {
				if strings.Contains(got, v) {
					t.Errorf("MaskLine(%q) keeps %q: %q", c.line, v, got)
				}
			}
		}
		// Recorded again, it stays as it was recorded.
		if again := MaskLine(got); again != got {
			t.Errorf("MaskLine of the record %q: %q", got, again)
		}
	}
}
