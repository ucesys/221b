package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/config"
)

// The default local-mode install does not warn at every start that its
// local accounts' file names no account (cmd-221b#12, RB-26): the chart
// always renders auth.local.users, [] by default, and the accounts are
// made on the first-run page. Where the file is the way in when the
// directory is not (LDAP's break-glass accounts), naming none is warned of.
func TestAnEmptyLocalUsersFileWarnsOnlyWhereItIsTheWayIn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "users.yaml")
	if err := os.WriteFile(file, []byte("[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		mode string
		warn bool
	}{{"local", false}, {"ldap", true}} {
		var out lockedBuffer
		w := &wiring{cfg: config.Config{AuthMode: c.mode, LocalUsersFile: file}, log: slog.New(slog.NewJSONHandler(&out, nil))}
		_ = w.wireAuthConfig()
		warned := false
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.Contains(line, `"level":"WARN"`) && strings.Contains(line, "names no account") {
				warned = true
			}
		}
		if warned != c.warn {
			t.Errorf("auth mode %s: warned %v, want %v (%s)", c.mode, warned, c.warn, out.String())
		}
		if !strings.Contains(out.String(), "names no account") {
			t.Errorf("auth mode %s: the start does not say the file names no account", c.mode)
		}
	}
}
