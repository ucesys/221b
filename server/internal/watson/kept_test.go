package watson

import (
	"bytes"
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/apps/appstest"
	"github.com/ucesys/221b/server/internal/kube"
)

// A line with --app takes what the application keeps hidden, and cannot
// deploy it where it would show; --command names the saved command whose
// masked parameters it takes (check-27).
func TestALineUncoversNothingTheApplicationKeeps(t *testing.T) {
	debugPanics = true
	apps.AllowLocalRepos.Store(true)
	t.Cleanup(func() { apps.AllowLocalRepos.Store(false) })
	tg, _ := simTarget(t)
	store := appstest.Store(t)
	tg.Cluster, tg.Apps = "local", store
	ctx := context.Background()
	repo := gitChart(t, map[string]string{"charts/web/prod.yaml": "env:\n- name: API_TOKEN\n- name: MODE\nother: {name: DB_PASSWORD, value: FAKE-in-git-5y6u7i}\n"})
	const p = kube.MaskedValue
	rec := apps.Record{
		Cluster: "local", Namespace: "web", Name: "hello", Source: apps.Source{Repo: repo, Path: "charts/web", Ref: "v1.0.0", RefKind: apps.RefTag},
		Values: "extra:\n  name: DB_PASSWORD\n  value: FAKE-one-9q8w7e\n", Params: []string{"args[0]=--password", "args[1]=FAKE-two-5t4r3e"},
		Commands: []apps.Command{{Name: "Rotate it", Params: []string{"db.password=FAKE-three-1z2x3c", "replicas=3"}}},
	}
	if err := store.Save(ctx, rec, nil); err != nil {
		t.Fatal(err)
	}
	run := func(verb, extra string) (string, int) {
		t.Helper()
		line := "helm " + verb + " hello --git " + repo + " --path charts/web --ref v1.0.0 --tag -n web " + extra
		c, err := Parse(line)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		var out bytes.Buffer
		code := runHelm(ctx, c, tg, &out, &out)
		if strings.Contains(out.String(), "FAKE-") {
			t.Errorf("%s says a credential:\n%s", line, out.String())
		}
		return out.String(), code
	}
	refused := func(extra, why string) {
		t.Helper()
		for _, dry := range []string{"", " --dry-run=client"} {
			if out, code := run("upgrade", "--install "+extra+dry); code == 0 || !strings.Contains(out, why) {
				t.Errorf("%s%s: exit %d, %s", extra, dry, code, out)
			}
		}
	}
	deployed := func() map[string]any {
		t.Helper()
		cs, err := kubernetes.NewForConfig(tg.Config)
		if err != nil {
			t.Fatal(err)
		}
		list, err := cs.CoreV1().Secrets("web").List(ctx, metav1.ListOptions{LabelSelector: "owner=helm,name=hello"})
		if err != nil {
			t.Fatal(err)
		}
		sec := kube.NewestRecord(list.Items)
		if sec == nil {
			return nil
		}
		got, err := kube.RecordValues(sec.Data["release"])
		if err != nil {
			t.Fatal(err)
		}
		return got.Config
	}

	refused("--app --set extra.name=NOTE", "extra.value is masked because of what is beside it")
	refused("--app --set extra.name=null", "extra.value")
	refused("--app --set 'args[0]=--note'", "args[1]")
	refused("--app --set 'args={--note}'  --set 'db.password="+p+"'", "db.password still holds the masked placeholder")
	refused("--app --command 'Rotate it' --set 'replicas="+p+"'", "replicas still holds")
	refused("--app --command 'Rotate it' --set 'note="+p+"'", "note still holds")
	refused("--app --command 'Rotate it' --set 'db.password=x"+p+"'", "db.password holds the masked placeholder and more")
	refused("--app --command 'Rotate it' --set 'db.password="+p+"' --set extra.name=NOTE", "extra.value")
	refused("--app --command other --set 'db.password="+p+"'", `the application has no command "other"`)
	refused("--command 'Rotate it' --set 'db.password="+p+"'", "--command names one of an application's saved commands")
	refused("--set 'db.password="+p+"'", "db.password still holds")
	refused("--app --set 'extra=FAKE' --set 'extra.password=FAKE-two-5t4r3e'", "parameter extra.password: it is not as helm --set takes it")
	if got := deployed(); got != nil {
		t.Fatalf("a refused line deployed %d values", len(got))
	}

	// The saved command, as its card has it.
	if out, code := run("install", "--app --command 'Rotate it' --set 'db.password="+p+"' --set replicas=3"); code != 0 {
		t.Fatalf("exit %d, %s", code, out)
	}
	got := deployed()
	db, _ := got["db"].(map[string]any)
	extra, _ := got["extra"].(map[string]any)
	if db["password"] != "FAKE-three-1z2x3c" || extra["value"] != "FAKE-one-9q8w7e" {
		t.Fatalf("not deployed with what the application keeps")
	}
	// Anything else on the line is as before.
	if out, code := run("upgrade", "--app --set extra.name=API_TOKEN --set extra.more=1 --set extra.value=typed"); code != 0 {
		t.Fatalf("exit %d, %s", code, out)
	}

	// With a second values file, which names what is beside a parameter.
	kept, _, err := store.Get(ctx, "local", "web", "hello")
	if err != nil {
		t.Fatal(err)
	}
	kept.ValuesFile, kept.Params = "prod.yaml", []string{"env[0].value=FAKE-two-5t4r3e"}
	if err := store.Save(ctx, kept, nil); err != nil {
		t.Fatal(err)
	}
	refused("--app --set 'env[0].name=NOTE'", "env[0].value")
	refused("--app --set other.name=NOTE", "other.value")
	if out, code := run("upgrade", "--app --set 'env[1].value=fast' --command 'Rotate it' --set 'db.password="+p+"'"); code != 0 {
		t.Fatalf("exit %d, %s", code, out)
	}
	if db, _ := deployed()["db"].(map[string]any); db["password"] != "FAKE-three-1z2x3c" {
		t.Fatal("the command's parameter was not set with a second values file")
	}
}

// The card's values are those its command had: changed, it deploys
// nothing (check-27).
func TestACardOfACommandThatChangedDeploysNothing(t *testing.T) {
	svc, cl, store := pinSetup(t, Options{})
	repo := gitChart(t)
	ctx := context.Background()
	src := apps.Source{Repo: repo, Path: "charts/web", Ref: "master", RefKind: apps.RefBranch}
	if err := store.Save(ctx, apps.Record{Cluster: "local", Namespace: "web", Name: "hello", Source: src, Commands: []apps.Command{{Name: "c", Params: []string{"db.password=FAKE-one-9q8w7e"}}}}, nil); err != nil {
		t.Fatal(err)
	}
	who := manager(alice())
	it := card(t, svc, cl, who, "helm install hello --git "+repo+" --path charts/web --ref master -n web --app --command c --set 'db.password="+kube.MaskedValue+"'")
	rec, _, _ := store.Get(ctx, "local", "web", "hello")
	rec.Commands[0].Params = []string{"db.password=FAKE-two-5t4r3e"}
	if err := store.Save(ctx, rec, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Approve(ctx, cl, who, it.ID); err != nil {
		t.Fatal(err)
	}
	done := wait(t, svc, it.ID, func(i Item) bool { return finished(i.Status) })
	if out := outputOf(svc, it.ID); done.Status != StatusFailed || !strings.Contains(out, "values changed after this card was made") || strings.Contains(out, "FAKE-") {
		t.Fatalf("%s: %s", done.Status, out)
	}
}
