package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/ucesys/221b/server/internal/ai"
	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/fixes"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/knowledge"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lessons"
	"github.com/ucesys/221b/server/internal/mail"
	"github.com/ucesys/221b/server/internal/nodessh"
	"github.com/ucesys/221b/server/internal/sessions"
	"github.com/ucesys/221b/server/internal/sherlock"
	"github.com/ucesys/221b/server/internal/twoperson"
)

// --- The records of before 0.13 (the owner, November 27, 2026) ---
//
// A release before 0.13 kept its records in ConfigMaps and Secrets of its
// namespace, the temporary wiki store's (CF-57) among them. 0.13 copied
// them into the database at its first start, recorded each copy in the
// table imports, and deleted (or emptied) what it copied from. 0.14.0
// copies nothing and writes no row of imports: it upgrades only from
// 0.13.x. So a start looks for those records, by the names and labels
// 0.13's copy read, and reads them without changing anything: a record
// set there whose copy the database does not record is one no 0.13
// console ever copied, and the console does not start (DB-100). A 0.12
// release upgraded straight to 0.14.0 would otherwise start empty, and
// its records would
// be lost without a word. What a 0.13 console copied and left behind (a
// deletion that failed, a ConfigMap made again empty by a tool that
// renders the chart) is said once, at Info: it can be deleted by hand
// when it holds nothing else, and is to be kept when it holds, or may
// hold, anything the console or its operator still needs (sortHeld).

// refusalText is what the log, the readiness probe and every request say
// of a release that kept its records in ConfigMaps (before 0.13). It
// names no value, only where the records are.
const refusalText = "this release kept its records in ConfigMaps (before 0.13); upgrade to 0.13.2 first and let it start once, then upgrade to 0.14.0; roll back with helm rollback"

// failedCopyText is added where a 0.13 console already ran on this
// database (imports records a copy of it, and each start records every
// copy that succeeded, one of nothing too): what is missing was not
// skipped but failed, as one credential the database refuses makes the
// whole list's copy fail in 0.13.2, and starting 0.13.2 again does the
// same until what its log names is corrected (check-12).
const failedCopyText = "A 0.13 console already ran on this database, so its copy of these failed, and only starting 0.13.2 again will not help: its log says why (\"into the database failed\"); correct that, then start 0.13.2 again (docs/upgrading.md)"

// configMapsOfBefore are the ConfigMaps a release before 0.13 kept record
// sets in (<fullname><suffix>), and, by key, the name 0.13 recorded each
// record set's copy under in imports. A key not named here was copied by
// no release (a key of an earlier build, which 0.13 deleted with its
// ConfigMap) and is no record set.
var configMapsOfBefore = []struct {
	suffix string
	keys   map[string]string
}{
	{"", map[string]string{api.SetupKey: api.SetupKey, twoperson.Key: twoperson.Key, kube.SettingsKey: kube.SettingsKey, apps.RepositoriesKey: apps.RepositoriesKey,
		nodessh.HostsKey: nodessh.HostsKey, nodessh.PairingsKey: nodessh.PairingsKey, sherlock.SpendKey: sherlock.SpendKey,
		audit.StoreKey: audit.StoreKey, sessions.HistoryKey: sessions.HistoryKey, backup.SettingsKey: backup.SettingsKey, backup.StatusKey: backup.SettingsKey}},
	{"-audit", map[string]string{audit.StoreKey: audit.StoreKey}},
	{"-sessions", map[string]string{sessions.HistoryKey: sessions.HistoryKey}},
	{"-ai", map[string]string{ai.ProvidersKey: ai.ProvidersKey, ai.AgentsKey: ai.AgentsKey, ai.PromptsKey: ai.PromptsKey, ai.TestsKey: ai.TestsKey, ai.PilotKey: ai.PilotKey}},
	{"-knowledge", map[string]string{knowledge.SettingsKey: knowledge.SettingsKey, knowledge.StatusKey: knowledge.StatusKey, knowledge.DraftsKey: knowledge.DraftsKey}},
	{"-automation", map[string]string{automation.ScriptsKey: automation.ScriptsKey, automation.ChangesKey: automation.ChangesKey, automation.VariablesKey: automation.VariablesKey,
		automation.ProfilesKey: automation.ProfilesKey, automation.GroupsKey: automation.GroupsKey, automation.RunsKey: "automation/" + automation.RunsKey, automation.FactsKey: automation.FactsKey}},
	{"-automation-runs", map[string]string{automation.RunsKey: "automation/" + automation.RunsKey, automation.FactsKey: automation.FactsKey}},
	{"-issues", map[string]string{issues.IndexKey: "docset/issues", issues.KnownKey: "docset/issues", issues.ConfigKey: "docset/issues"}},
	{"-proposals", map[string]string{cards.StandingKey: cards.StandingKey, cards.NotifyKey: cards.NotifyKey, cards.CardsKey: cards.CardsKey, cards.ChatsKey: cards.ChatsKey}},
	// Where the proposed changes were kept before CF-104.
	{"-cases", map[string]string{cards.StandingKey: cards.StandingKey, cards.NotifyKey: cards.NotifyKey, cards.CardsKey: cards.CardsKey, cards.ChatsKey: cards.ChatsKey}},
	{"-runs", map[string]string{jobs.JobsKey: jobs.JobsKey, jobs.RunsKey: "jobs/" + jobs.RunsKey}},
	// The temporary wiki store's (CF-57): every file and the staged runs
	// under one key.
	{"-wiki", map[string]string{"wiki.json": "wiki-store"}},
	{"-casework", map[string]string{casework.SettingsKey: casework.SettingsKey, casework.CleanKey: casework.CleanKey, casework.FixesImportKey: casework.FixesImportKey,
		casework.ChecksKey: casework.ChecksKey, casework.RulesKey: casework.RulesKey, casework.FoundKey: casework.FoundKey,
		lessons.ExceptionsKey: lessons.ExceptionsKey, fixes.Key: fixes.Key, mail.ConfigKey: mail.ConfigKey}},
}

// The other record sets of before, by the name 0.13 recorded each copy
// under: each case's own ConfigMap, and the parts of four Secrets' record
// sets that were not secret.
const (
	casesCopied       = "cases/objects"
	connectionsCopied = "secret/clusters"
	appsCopied        = "secret/applications"
	credentialsCopied = "secret/credentials"
	sessionsCopied    = "secret/auth-sessions"
)

// caseKey is the key each case's own ConfigMap held the case under.
const caseKey = "case.json"

// heldBefore is a ConfigMap or a Secret of before, as the check found it:
// its kind and name, and each record set it holds, by its key there and
// the name its copy is recorded under (none: it holds nothing). count
// says how many objects it stands for (the session Secrets, which are not
// named: a session's name is its key). keep says it is not to be deleted:
// a Secret the console keeps its secrets in, or an object with a key no
// release copied.
type heldBefore struct {
	what    string
	records []recordOfBefore
	count   int
	keep    bool
}

// recordOfBefore is a record set of before: its key, and the name 0.13
// recorded its copy under.
type recordOfBefore struct{ key, copied string }

// checkRecordsOfBefore looks for the records of before 0.13 and sets
// w.refused when any was never copied into the database. A ConfigMap or
// a Secret that cannot be read is tried for a while and then stops the
// start: a release is not taken for one with nothing of before when that
// could not be read.
//
// It runs before the schema's steps and changes nothing (owner-32). It
// does not take the lock the steps run behind: only 0.13 writes imports,
// so another replica of this release that is applying them changes
// nothing the check reads, and the API server's answers are not waited
// for while that lock is held.
func (w *wiring) checkRecordsOfBefore(ctx context.Context) error {
	ns, fullname := w.cfg.ReleaseNamespace, w.cfg.ReleaseFullname
	if ns == "" || fullname == "" || w.restCfg == nil {
		return nil
	}
	cs, err := kubernetes.NewForConfig(w.restCfg)
	if err != nil {
		return err
	}
	var held []heldBefore
	for try := 0; ; try++ {
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		held, err = recordsOfBefore(rctx, cs, ns, fullname, caseInstance(w.cfg.ReleaseFullname, w.cfg.ReleaseNamespace, w.cfg.SelfRelease))
		cancel()
		if err == nil {
			break
		}
		if try == 4 || ctx.Err() != nil {
			return fmt.Errorf("the ConfigMaps and Secrets a release before 0.13 kept its records in cannot be read, to see that none is left uncopied: %w", err)
		}
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if len(held) == 0 {
		return nil
	}
	copied, err := w.copiesRecorded(ctx)
	if err != nil {
		return fmt.Errorf("reading which records of before 0.13 the database holds copies of: %w", err)
	}
	notCopied, deletable, kept := sortHeld(held, copied)
	log := w.dbLog()
	if len(deletable) > 0 {
		log.Info("ConfigMaps or session Secrets of a release before 0.13 are left in the namespace: the database holds a copy of every record set they hold, or they hold none, and they hold nothing else. The console reads them only for this check at its start, and never deletes them; they can be deleted by hand (docs/upgrading.md)", "left", deletable)
	}
	if len(kept) > 0 {
		log.Info("keys of a release before 0.13 remain in Secrets or ConfigMaps that are still needed, or hold other keys: keep each of them whole, with the key named. The database holds a copy of the record set under each key, but a connection's, an application's and the credentials' Secret hold secrets this console uses, and it may still read the key too (docs/upgrading.md)", "keep", kept)
	}
	if len(notCopied) > 0 {
		w.refused = refusalText + ". Never copied into the database: " + strings.Join(notCopied, "; ")
		said := refusalText
		if len(copied) > 0 {
			w.refused += ". " + failedCopyText
			said += ". " + failedCopyText
		}
		log.Error("the console does not start: "+said, "not_copied", notCopied)
	}
	return nil
}

// sortHeld sorts what the check found: what holds a record set that was
// never copied, with its keys; what can be deleted by hand, since all it
// holds was copied; and, of what must be kept, only the keys left there.
// What must be kept and holds no key of before is nothing to speak of.
func sortHeld(held []heldBefore, copied map[string]bool) (notCopied, deletable, kept []string) {
	for _, h := range held {
		name := h.what
		if h.count > 1 {
			name = fmt.Sprintf("%d %s", h.count, h.what)
		}
		var keys, missing []string
		for _, r := range h.records {
			keys = append(keys, r.key)
			if !copied[r.copied] {
				missing = append(missing, r.key)
			}
		}
		switch {
		case len(missing) > 0:
			notCopied = append(notCopied, name+" ("+strings.Join(dedupe(missing), ", ")+")")
		case !h.keep:
			deletable = append(deletable, name)
		case len(keys) > 0:
			kept = append(kept, "key "+strings.Join(dedupe(keys), ", ")+" of "+name)
		}
	}
	return notCopied, deletable, kept
}

// copiesRecorded are the names of the copies the table imports records,
// which 0.13 wrote and this release only reads. A database without the
// table (a new one, whose schema has no step yet, or one older than the
// table) records none.
func (w *wiring) copiesRecorded(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := w.database.Do(rctx, func(q db.Querier) error {
		var there bool
		if err := q.QueryRow(rctx, "SELECT to_regclass('imports') IS NOT NULL").Scan(&there); err != nil || !there {
			return err
		}
		rows, err := q.Query(rctx, "SELECT import_id FROM imports")
		if err != nil {
			return err
		}
		var id string
		_, err = pgx.ForEachRow(rows, []any{&id}, func() error {
			out[id] = true
			return nil
		})
		return err
	})
	return out, err
}

// caseInstance is the app.kubernetes.io/instance label a console before
// 0.13 gave the cases' own ConfigMaps: the Helm release's name (that of
// -self-release, which the chart passes), else the fullname.
func caseInstance(fullname, namespace, selfRelease string) string {
	if ns, name, ok := strings.Cut(selfRelease, "/"); ok && ns == namespace && name != "" {
		return name
	}
	return fullname
}

// recordsOfBefore reads the ConfigMaps and the Secrets of before 0.13 in
// namespace, and returns those that are there, with the record sets each
// holds.
func recordsOfBefore(ctx context.Context, cs kubernetes.Interface, namespace, fullname, instance string) ([]heldBefore, error) {
	var out []heldBefore
	for _, src := range configMapsOfBefore {
		name := fullname + src.suffix
		cm, err := cs.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var records []recordOfBefore
		for key, id := range src.keys {
			if holdsRecords(cm.Data[key]) {
				records = append(records, recordOfBefore{key, id})
			}
		}
		sort.Slice(records, func(i, j int) bool { return records[i].key < records[j].key })
		keep := len(cm.BinaryData) > 0
		for key := range cm.Data {
			if _, known := src.keys[key]; !known {
				keep = true
			}
		}
		out = append(out, heldBefore{what: "ConfigMap " + name, records: records, count: 1, keep: keep})
	}
	// Each case's own ConfigMap, <fullname>-case-<n>.
	cases, err := cs.CoreV1().ConfigMaps(namespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/instance=" + instance + ",221b.io/case"})
	if err != nil {
		return nil, err
	}
	for _, cm := range cases.Items {
		if !strings.HasPrefix(cm.Name, fullname+"-case-") {
			continue
		}
		h := heldBefore{what: "ConfigMap " + cm.Name, count: 1, keep: len(cm.BinaryData) > 0}
		for key, v := range cm.Data {
			if key != caseKey {
				h.keep = true
			}
			// The case's own key is named before any other.
			if holdsRecords(v) && (len(h.records) == 0 || key == caseKey) {
				h.records = []recordOfBefore{{key, casesCopied}}
			}
		}
		out = append(out, h)
	}
	// The connections' and the applications' Secrets held their whole
	// record under spec.json; 0.13 left them with the secret part alone.
	// These Secrets are always kept: they hold the secrets in use, and an
	// application without set.json still has its values in spec.json.
	for _, s := range []struct{ component, prefix, id string }{
		{"cluster-connection", fullname + "-cluster-", connectionsCopied},
		{"helm-app", fullname + "-app-", appsCopied},
	} {
		secs, err := secretsOf(ctx, cs, namespace, "app.kubernetes.io/component="+s.component, s.prefix)
		if err != nil {
			return nil, err
		}
		for _, sec := range secs {
			if len(sec.Data["spec.json"]) > 0 {
				out = append(out, heldBefore{what: "Secret " + sec.Name, records: []recordOfBefore{{"spec.json", s.id}}, count: 1, keep: true})
			}
		}
	}
	// The credentials' list, under "index" of their Secret, which holds
	// every credential's secret and is always kept.
	sec, err := cs.CoreV1().Secrets(namespace).Get(ctx, fullname+"-credentials", metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return nil, err
	case len(sec.Data["index"]) > 0:
		out = append(out, heldBefore{what: "Secret " + sec.Name, records: []recordOfBefore{{"index", credentialsCopied}}, count: 1, keep: true})
	}
	// The sign-in sessions, one Secret each, under session.json; counted,
	// not named, since a session's name is its key.
	secs, err := secretsOf(ctx, cs, namespace, "app.kubernetes.io/component=session", fullname+"-session-")
	if err != nil {
		return nil, err
	}
	held, mixed, empty := 0, 0, 0
	for _, sec := range secs {
		_, has := sec.Data["session.json"]
		switch {
		case len(sec.Data["session.json"]) == 0 && (len(sec.Data) == 0 || has && len(sec.Data) == 1):
			empty++
		case len(sec.Data["session.json"]) == 0:
			// Nothing of a session, and something else: not one of before.
		case len(sec.Data) > 1:
			mixed++
		default:
			held++
		}
	}
	records := []recordOfBefore{{"session.json", sessionsCopied}}
	if held > 0 {
		out = append(out, heldBefore{what: "session Secrets " + fullname + "-session-…", records: records, count: held})
	}
	if mixed > 0 {
		out = append(out, heldBefore{what: "session Secrets with other keys " + fullname + "-session-…", records: records, count: mixed, keep: true})
	}
	if empty > 0 {
		out = append(out, heldBefore{what: "empty session Secrets " + fullname + "-session-…", count: empty})
	}
	return out, nil
}

// secretsOf lists the Secrets of namespace with the label given whose name
// begins with prefix.
func secretsOf(ctx context.Context, cs kubernetes.Interface, namespace, selector, prefix string) ([]corev1.Secret, error) {
	var out []corev1.Secret
	opts := metav1.ListOptions{LabelSelector: selector, Limit: 500}
	for {
		list, err := cs.CoreV1().Secrets(namespace).List(ctx, opts)
		if err != nil {
			return nil, err
		}
		for _, sec := range list.Items {
			if strings.HasPrefix(sec.Name, prefix) {
				out = append(out, sec)
			}
		}
		if list.Continue == "" {
			return out, nil
		}
		opts.Continue = list.Continue
	}
}

// holdsRecords says whether a key of before holds a record set: anything
// but nothing, an empty object or list, or null. A record set that holds
// no records counts too: which of its fields are records is its format's
// to say, and the check does not read formats.
func holdsRecords(v string) bool {
	switch strings.TrimSpace(v) {
	case "", "{}", "[]", "null":
		return false
	}
	return true
}

func dedupe(s []string) []string {
	sort.Strings(s)
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// serveRefusal serves why the console does not start until ctx ends: on
// /readyz, so the readiness probe fails with the reason, and on every
// other path but /healthz, which answers, so the pod is not restarted in
// a loop; nothing else is read or changed. helm upgrade --wait fails on
// it, and the replica of the release before, if it still runs, stays.
func (w *wiring) serveRefusal(ctx context.Context, h *hooks) error {
	reason := w.refused
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(rw, "ok\n")
	})
	mux.HandleFunc("/", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
		rw.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(rw, reason+"\n")
	})
	srv := &http.Server{Addr: w.cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	ln, err := net.Listen("tcp", w.cfg.Listen)
	if err != nil {
		return err
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	w.log.Info("serving only why the console does not start", "addr", ln.Addr().String())
	if h != nil && h.serving != nil {
		h.serving(w, ln.Addr().String())
	}
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}
