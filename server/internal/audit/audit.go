// Package audit writes the audit log (P3-10): one JSON record per action
// that names the person, on standard output, and to a webhook when one is
// configured. The ordinary logs go to standard error, so the two streams can
// be routed apart.
package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/scrub"
)

// Actions the console records.
const (
	ActionSignIn       = "signin"
	ActionSignInFailed = "signin.failed"
	ActionSignOut      = "signout"
	// ActionSessionExchange is a session made while the session store was
	// away, kept in its cookie, exchanged for a stored one once the store
	// is back (DB-65). The record names the person, never the cookie.
	ActionSessionExchange = "session.exchange"
	// ActionSessionsEnded is every stored session ended at a start, after a
	// rollback to a console without the database (DB-66).
	ActionSessionsEnded = "session.end-all"
	ActionSettings      = "settings.update"
	// ActionSettingsUI is a SuperAdmin's change of the console-wide page
	// settings: Show costs (Phase 12, wave 6c, CF-40).
	ActionSettingsUI    = "settings.ui"
	ActionFleets        = "fleets.update"
	ActionAlertAck      = "alert.ack"
	ActionAlertUnack    = "alert.unack"
	ActionClusterAdd    = "cluster.add"
	ActionClusterUpdate = "cluster.update"
	ActionClusterRemove = "cluster.remove"
	ActionClusterTest   = "cluster.test"
	// Sherlock (Phase 5): each question, and the changes to its settings
	// and API key.
	ActionSherlockAsk      = "sherlock.ask"
	ActionSherlockSettings = "sherlock.settings"
	ActionSherlockKey      = "sherlock.key"
	// AI agents (Phase 12): each agent's call, with who asked it; changes
	// to providers, agents and their credentials; instructions saved,
	// tested, piloted, made live or restored; test cases saved.
	ActionAgentCall  = "ai.agent"
	ActionAISettings = "ai.settings"
	ActionAIKey      = "ai.key"
	ActionAIPrompt   = "ai.prompt"
	ActionAITest     = "ai.test"
	// Roles and users (Phase 6.1, RB-54): first-run setup, changes to local
	// users, their groups and super roles, the directory's syncs, the
	// reserved names refused, and drift of the deployed roles.
	ActionSetup        = "setup"
	ActionSetupFailed  = "setup.failed"
	ActionUserCreate   = "user.create"
	ActionUserUpdate   = "user.update"
	ActionUserDelete   = "user.delete"
	ActionUserGroups   = "user.groups"
	ActionUserSuper    = "user.super"
	ActionUserSessions = "user.sessions"
	// ActionPasswordChange is a person changing their own password from
	// the sign-in page (6.4).
	ActionPasswordChange = "password.change"
	ActionNameRefused    = "name.refused"
	ActionLDAPSync       = "ldap.sync"
	ActionRolesDrift     = "roles.drift"
	// Automation (Phase 11 part 2, AU-13): a script saved or deleted, a
	// version submitted or approved, a fleet's parameters, a run started,
	// ended or cancelled.
	ActionAutomationScript  = "automation.script"
	ActionAutomationApprove = "automation.approve"
	ActionAutomationParams  = "automation.params"
	ActionAutomationRun     = "automation.run"
	ActionAutomationCommand = "automation.command"
	ActionAutomationConfig  = "automation.config"
	// Hosts outside Kubernetes (Phase 12): added, their key read, trusted
	// or trusted again, paired, removed. The bootstrap account is named; its
	// credential never is.
	ActionHostAdd    = "host.add"
	ActionHostScan   = "host.scan"
	ActionHostTrust  = "host.trust"
	ActionHostPair   = "host.pair"
	ActionHostRemove = "host.remove"
	ActionHostRename = "host.rename"
	// --- Watson cards (Phase 12, ADR-99 to ADR-102) ---
	// An agent's proposal: stored, replaced by a newer one, approved (one
	// person's approval, or a standing approval's), rejected, checked
	// again, expired, its actions applied; a standing approval set or
	// removed; the notification settings saved or a channel failing. A
	// host's labels changed from a card.
	ActionHostLabel      = "host.label"
	ActionCardPropose    = "cards.propose"
	ActionCardReplace    = "cards.replace"
	ActionCardApprove    = "cards.approve"
	ActionCardReject     = "cards.reject"
	ActionCardRecheck    = "cards.recheck"
	ActionCardImpact     = "cards.impact"
	ActionCardExpire     = "cards.expire"
	ActionCardApply      = "cards.apply"
	ActionCardStanding   = "cards.standing"
	ActionCardNotify     = "cards.notify"
	ActionCardNotifySent = "cards.notify.send"
	// A proposed change's Sherlock and Watson (Phase 12, CF-61): a
	// question asked on its conversation, the conversation deleted when it
	// is decided, and a command run from its drawer.
	ActionCardChat    = "cards.chat"
	ActionCardCommand = "cards.command"
	// --- end of Watson cards.
	// --- Getting started (Phase 12, GS-04): a step dismissed or brought
	// back.
	ActionSetupDismiss = "setup.dismiss"
)

// Outcomes of an action.
const (
	OutcomeOK     = "ok"
	OutcomeFailed = "failed"
	OutcomeDenied = "denied"
	// OutcomeStopped is an answer the person stopped.
	OutcomeStopped = "stopped"
)

// Who names the person an action is attributed to.
type Who struct {
	Subject string `json:"subject,omitempty"`
	Email   string `json:"email,omitempty"`
	Name    string `json:"name,omitempty"`
}

// MaxName bounds each name in a record's Who: whatever a sign-in form or a
// provider sent, a record stays small.
const MaxName = 256

// Clip cuts text to at most max bytes, on a character boundary.
func Clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "")
}

// hostKey is an SSH public key, with the mark a pairing's output gives it.
// A node's host keys stay off the page (asked October 30, 2026).
var hostKey = regexp.MustCompile(`(?:221B-HOSTKEY )?(?:ssh-(?:rsa|dss|ed25519)|ecdsa-sha2-nistp[0-9]+) AAAA[A-Za-z0-9+/]+=*`)

// cleaned is an event as the log keeps it: its free text holds no
// credential and no host key, whichever part of the console wrote it.
func cleaned(e Event) Event {
	e.Target = scrub.Text(hostKey.ReplaceAllString(e.Target, scrub.Redacted))
	e.Detail = scrub.Text(hostKey.ReplaceAllString(e.Detail, scrub.Redacted))
	return e
}

// Event is one record of the audit log.
type Event struct {
	Time   time.Time `json:"time"`
	Action string    `json:"action"`
	Who    Who       `json:"who"`
	// Cluster names the cluster the action concerns, when one does.
	Cluster string `json:"cluster,omitempty"`
	// Target names what the action touched: a setting, a connection.
	Target string `json:"target,omitempty"`
	// Detail says what changed or why it failed; Record takes credentials
	// out of it and of Target.
	Detail  string `json:"detail,omitempty"`
	Outcome string `json:"outcome"`
	// From is the address the request came from.
	From string `json:"from,omitempty"`
	// Restored is when the backup this event came back from was taken;
	// empty for an event this console recorded itself.
	Restored string `json:"restored,omitempty"`
}

// Options configure the log.
type Options struct {
	// Out receives one JSON line per event; nil means os.Stdout is not
	// used and events go only to the webhook.
	Out io.Writer
	// WebhookURL receives every event as a JSON POST; empty sends none.
	WebhookURL string
	// WebhookToken is sent as a bearer token with each POST.
	WebhookToken string
	Client       *http.Client
	Logger       *slog.Logger
	Now          func() time.Time
	// Store keeps the newest events for Administration › Audit log; nil
	// keeps none, and SetStore may give one later (the settings ConfigMap
	// is opened after the log starts).
	Store Store
}

// Log writes events.
type Log struct {
	opts  Options
	mu    sync.Mutex
	queue chan Event
	// Dropped counts events the webhook queue had no room for.
	dropped int
	wg      sync.WaitGroup
	stop    chan struct{}
	// early holds what was recorded before SetStore, for the store to get.
	early []Event
	// inMemory says the store is one that goes with a restart.
	inMemory bool
}

// earlyKeep is how many events recorded before the store is set are kept
// for it: the start-up's, a handful.
const earlyKeep = 200

// SetStore gives the log its store, with what was recorded before.
func (l *Log) SetStore(st Store) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.opts.Store = st
	for _, e := range l.early {
		st.Add(e)
	}
	l.early = nil
}

// KeepInMemory gives a console without storage the newest events for the
// Audit log page, until it restarts. Stored stays false, and the page says
// so.
func (l *Log) KeepInMemory(keep int) {
	l.SetStore(&MemoryStore{Keep: keep})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inMemory = true
}

// Stored says whether events are kept for the Audit log page beyond a
// restart.
func (l *Log) Stored() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.opts.Store != nil && !l.inMemory
}

// Events returns the kept events, newest first; none without a store.
func (l *Log) Events(ctx context.Context) ([]Event, error) {
	l.mu.Lock()
	st := l.opts.Store
	l.mu.Unlock()
	if st == nil {
		return nil, nil
	}
	return st.List(ctx)
}

// Import keeps events from a backup, in the store alone: they were
// written to the stream and the webhook when they happened. Each is
// marked with when the backup was taken, whatever the file says, so a
// restored event never reads as one this console recorded.
func (l *Log) Import(events []Event, taken time.Time) int {
	l.mu.Lock()
	st := l.opts.Store
	l.mu.Unlock()
	if st == nil {
		return 0
	}
	for _, e := range events {
		e.Restored = taken.UTC().Format(time.RFC3339)
		st.Add(cleaned(e))
	}
	return len(events)
}

// New starts the log. Close stops the webhook sender.
func New(o Options) *Log {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Client == nil {
		o.Client = &http.Client{Timeout: 5 * time.Second}
	}
	l := &Log{opts: o, stop: make(chan struct{})}
	if o.WebhookURL != "" {
		l.queue = make(chan Event, 1000)
		l.wg.Add(1)
		go l.send()
	}
	return l
}

// Record writes one event. It never blocks on the webhook: the event is
// queued, and dropped with a warning when the queue is full.
func (l *Log) Record(e Event) {
	e = cleaned(e)
	if e.Time.IsZero() {
		e.Time = l.opts.Now().UTC()
	}
	if e.Outcome == "" {
		e.Outcome = OutcomeOK
	}
	e.Who.Subject, e.Who.Email, e.Who.Name = Clip(e.Who.Subject, MaxName), Clip(e.Who.Email, MaxName), Clip(e.Who.Name, MaxName)
	if l.opts.Out != nil {
		b, err := json.Marshal(e)
		if err == nil {
			l.mu.Lock()
			_, _ = l.opts.Out.Write(append(b, '\n'))
			l.mu.Unlock()
		}
	}
	l.mu.Lock()
	if st := l.opts.Store; st != nil {
		l.mu.Unlock()
		st.Add(e)
	} else {
		if len(l.early) < earlyKeep {
			l.early = append(l.early, e)
		}
		l.mu.Unlock()
	}
	if l.queue != nil {
		select {
		case l.queue <- e:
		default:
			l.mu.Lock()
			l.dropped++
			n := l.dropped
			l.mu.Unlock()
			l.opts.Logger.Warn("audit webhook queue full; event dropped", "action", e.Action, "dropped", n)
		}
	}
}

// Dropped reports how many events the webhook never received.
func (l *Log) Dropped() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dropped
}

// Close writes what the store holds and waits for queued webhook
// deliveries, up to the context's deadline.
func (l *Log) Close(ctx context.Context) {
	l.mu.Lock()
	st := l.opts.Store
	l.mu.Unlock()
	if st != nil {
		if err := st.Flush(ctx); err != nil {
			l.opts.Logger.Warn("saving the audit log at shutdown failed", "err", err)
		}
	}
	if l.queue == nil {
		return
	}
	close(l.stop)
	done := make(chan struct{})
	go func() {
		l.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (l *Log) send() {
	defer l.wg.Done()
	for {
		select {
		case e := <-l.queue:
			l.post(e)
		case <-l.stop:
			// Drain what is queued, then stop.
			for {
				select {
				case e := <-l.queue:
					l.post(e)
				default:
					return
				}
			}
		}
	}
}

// post delivers one event, trying three times with a short back-off.
func (l *Log) post(e Event) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		req, err := http.NewRequest(http.MethodPost, l.opts.WebhookURL, bytes.NewReader(b))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "221b-audit")
		if l.opts.WebhookToken != "" {
			req.Header.Set("Authorization", "Bearer "+l.opts.WebhookToken)
		}
		resp, err := l.opts.Client.Do(req)
		if err != nil {
			last = err
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return
		}
		last = &statusError{resp.StatusCode}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			break // the webhook refuses it; trying again will not help
		}
	}
	l.opts.Logger.Warn("audit webhook delivery failed", "action", e.Action, "err", last)
}

type statusError struct{ code int }

func (e *statusError) Error() string { return "the webhook answered " + http.StatusText(e.code) }
