// Package auth signs people in (P3-01): with an OIDC provider, or with
// local accounts for evaluations; keeps their sessions in cookies; tells
// admins from everyone else (P3-03); and writes the audit records of
// sign-ins and sign-outs (P3-10).
package auth

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/twoperson"
	"github.com/ucesys/221b/server/internal/version"
	"golang.org/x/oauth2"
)

// Mode is how people sign in.
type Mode string

const (
	// ModeNone turns sign-in off: everyone is the same anonymous person,
	// a Viewer unless Config.Anonymous says Admin, never a SuperAdmin.
	ModeNone Mode = "none"
	// ModeOIDC sends people to an OpenID Connect provider.
	ModeOIDC Mode = "oidc"
	// ModeLocal signs people in with the console's own accounts.
	ModeLocal Mode = "local"
	// ModeLDAP signs people in with a directory (RB-19 to RB-25).
	ModeLDAP Mode = "ldap"
)

// Config is everything sign-in needs.
type Config struct {
	Mode Mode
	// Anonymous is the role everyone holds with sign-in off: Viewer when
	// empty, or Admin; a super role is refused.
	Anonymous roles.ID
	// TwoPerson keeps what waits for a second SuperAdmin: a local user made
	// a SuperAdmin, when someone else could approve it. Nil applies at once.
	TwoPerson *twoperson.Store
	OIDC      OIDCConfig
	Local     []LocalUser
	// Admins are usernames (or subjects) that manage clusters and settings;
	// AdminGroups are groups that do.
	Admins      []string
	AdminGroups []string
	// SessionIdle ends a session after that long without activity: a
	// request the page did not make by itself, or typing into a terminal.
	// SessionMax ends it that long after sign-in whatever happens.
	SessionIdle time.Duration
	SessionMax  time.Duration
	// Title is the console's name on the sign-in page.
	Title string

	// Lists name the groups of each role, for LDAP and OIDC (RB-20).
	Lists RoleLists
	// LocalGroups are the groups of local users, defined in values (RB-50).
	LocalGroups []LocalGroup
	// ReporterGroups give the Reporter role, whatever the source (IS-20).
	ReporterGroups []string
	// Prefixes go before the names Kubernetes sees (RB-15).
	Prefixes roles.Prefixes
	// SetupToken, when set, must be typed on the first-run page (RB-27).
	SetupToken string
	// Accounts keeps the users created in the console; nil keeps them in
	// memory.
	Accounts Backend
	// SessionStore keeps the sessions where every replica sees them
	// (P7-02); nil keeps them in this process's memory.
	SessionStore SharedStore
	// OutageSession is how long a session made while the session store is
	// away lasts, from sign-in, without renewal (DB-65): half an hour when
	// zero. SessionKey signs those sessions; nil makes a key of this
	// process only, which no other replica can check.
	OutageSession time.Duration
	SessionKey    *SessionKey
	// Directory is the LDAP server, for ModeLDAP.
	Directory Directory
	// SyncInterval is how often the directory's groups are read again.
	SyncInterval time.Duration
	// SyncTimeout is how long one sync may take, as it stands now
	// (owner-39, SyncTimeoutOption); nil is the default.
	SyncTimeout func(ctx context.Context) time.Duration
	// AccessTTL is how long a person's groups stand before the directory is
	// asked again (RB-23).
	AccessTTL time.Duration
	// Automation says Automation is part of this console, which the
	// browser is told (Me.Automation).
	Automation bool
	// ProxyWatch notices a proxy that is not trusted (SEC-30); nil makes
	// one that logs here.
	ProxyWatch *ProxyWatch
}

// Cookie names.
const (
	cookieSession = "221b_session"
	cookieSignIn  = "221b_signin"
	// cookieForm pairs the local sign-in form with the browser it was
	// served to: the form carries the same token in a hidden field, and a
	// POST without the pair did not come from this page (X-06).
	cookieForm = "221b_form"
)

// Service signs people in and out and checks sessions.
type Service struct {
	cfg      Config
	sessions *Sessions
	provider *Provider
	accounts *Accounts
	dir      Directory
	people   *people
	// rereads serializes reading one person's groups again. Each person
	// has their own lock, so a directory slow to answer holds up only the
	// person it is answering about, not everyone signed in from it (RB-22).
	rereadMu sync.Mutex
	rereads  map[string]*rereadLock
	// setup slows guessing at the first-run page.
	setup *limiter
	// perAccount slows guessing at one account; perAddress slows spraying
	// many accounts from one address, which is also many people behind one
	// NAT, so it is the looser of the two. An address is the client's as
	// Proxies.Resolve works it out, and no header widens its limit.
	perAccount *limiter
	perAddress *limiter
	// refusals lets one record of "too many attempts" through a minute for
	// each thing that refused (an address, an account), so a flood of
	// refused requests does not flood the audit log.
	refusals *limiter
	// anonymous is everyone's session with sign-in off.
	anonymous Session
	audit     *audit.Log
	log       *slog.Logger
	now       func() time.Time
	page      *template.Template
	setupPage *template.Template
	// passwordPage changes one's own password (6.4).
	passwordPage *template.Template
}

//go:embed signin.html setup.html password.html signin.css signin.js
var pageFS embed.FS

// New builds the service. OIDC discovery is lazy, so a provider that is
// down at start does not stop the console.
func New(cfg Config, log *slog.Logger, auditLog *audit.Log, now func() time.Time) (*Service, error) {
	if log == nil {
		log = slog.Default()
	}
	if now == nil {
		now = time.Now
	}
	if cfg.SessionIdle <= 0 {
		cfg.SessionIdle = 8 * time.Hour
	}
	if cfg.SessionMax <= 0 {
		cfg.SessionMax = 7 * 24 * time.Hour
	}
	if cfg.Title == "" {
		cfg.Title = "221B"
	}
	if cfg.Prefixes.Local == "" {
		cfg.Prefixes.Local = roles.DefaultPrefixes().Local
	}
	if cfg.Prefixes.LDAP == "" {
		cfg.Prefixes.LDAP = roles.DefaultPrefixes().LDAP
	}
	if cfg.AccessTTL <= 0 {
		cfg.AccessTTL = 2 * time.Minute
	}
	if cfg.SyncInterval <= 0 {
		cfg.SyncInterval = time.Hour
	}
	if cfg.ProxyWatch == nil {
		cfg.ProxyWatch = NewProxyWatch(log, now)
	}
	s := &Service{cfg: cfg, setup: newLimiter(5, time.Minute, now), sessions: NewSessions(cfg.SessionIdle, cfg.SessionMax, now), audit: auditLog, log: log, now: now, perAccount: newLimiter(5, time.Minute, now), perAddress: newLimiter(30, time.Minute, now), refusals: newLimiter(1, time.Minute, now)}
	if cfg.SessionStore != nil {
		s.sessions.Share(cfg.SessionStore, log.With("store", "sessions"))
	}
	s.sessions.Outage(cfg.SessionKey, cfg.OutageSession)
	s.cfg.OutageSession = s.sessions.OutageLasts()
	switch cfg.Mode {
	case ModeNone:
		role, err := AnonymousRole(string(cfg.Anonymous))
		if err != nil {
			return nil, err
		}
		s.anonymous = anonymousAs(role)
	case ModeOIDC:
		if cfg.OIDC.Issuer == "" || cfg.OIDC.ClientID == "" {
			return nil, errors.New("OIDC sign-in needs the provider's issuer URL and a client ID")
		}
		if !strings.HasPrefix(cfg.OIDC.Issuer, "https://") && !strings.HasPrefix(cfg.OIDC.Issuer, "http://") {
			return nil, fmt.Errorf("the OIDC issuer %q is not a URL", cfg.OIDC.Issuer)
		}
		s.provider = NewProvider(cfg.OIDC, nil, now)
	case ModeLocal, ModeLDAP:
		if err := ValidateLocalUsers(cfg.Local); err != nil {
			return nil, err
		}
		if cfg.Mode == ModeLDAP {
			if cfg.Directory == nil {
				return nil, errors.New("LDAP sign-in needs a directory; set auth.ldap")
			}
			if cfg.Lists.Empty() {
				return nil, errors.New("LDAP sign-in needs at least one group under auth.ldap.roles: only members of a listed group may sign in")
			}
			s.dir = cfg.Directory
			s.people = newPeople(cfg.Directory.URL(), now)
		}
		for _, g := range cfg.LocalGroups {
			if !roles.ValidGroupName(g.Name) {
				return nil, fmt.Errorf("local group %q: %s", g.Name, localGroupRule)
			}
			if g.Role != roles.Viewer && g.Role != roles.Admin && g.Role != roles.Reporter {
				return nil, fmt.Errorf("local group %q: the role %q is not one: use viewer, admin or reporter", g.Name, g.Role)
			}
		}
		var managed []Account
		for _, u := range cfg.Local {
			managed = append(managed, u.Account())
		}
		backend := cfg.Accounts
		if backend == nil {
			backend = &MemoryBackend{}
		}
		external := len(cfg.Admins) > 0 || len(cfg.AdminGroups) > 0 || len(cfg.Lists[roles.SuperAdmin]) > 0
		s.accounts = NewAccounts(backend, managed, cfg.LocalGroups, external, now)
		s.accounts.KeepEndings(max(cfg.SessionMax, longestOutage))
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := s.accounts.Load(ctx); err != nil {
			s.log.Error("reading the saved accounts failed; the first-run page stays closed and accounts cannot change until they can be read", "err", err)
		}
		cancel()
	default:
		return nil, fmt.Errorf("unknown sign-in mode %q: use none, oidc or local", cfg.Mode)
	}
	s.page = template.Must(template.ParseFS(pageFS, "signin.html"))
	s.setupPage = template.Must(template.ParseFS(pageFS, "setup.html"))
	s.passwordPage = template.Must(template.ParseFS(pageFS, "password.html"))
	return s, nil
}

// Mode is how people sign in.
func (s *Service) Mode() Mode { return s.cfg.Mode }

// Sessions exposes the session store, for metrics and tests.
func (s *Service) Sessions() *Sessions { return s.sessions }

// Sweep drops expired sessions and tries again to read the saved accounts if
// they could not be read at start; call it now and then.
func (s *Service) Sweep() {
	s.sessions.Sweep()
	if s.accounts != nil && !s.accounts.Loaded() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.accounts.Load(ctx); err != nil {
			s.log.Warn("the saved accounts still cannot be read", "err", err)
		}
	}
}

// RunAccounts reads the saved accounts again every interval until ctx is
// done, so a change made on another replica counts here within that time
// (P7-02). It does nothing without local accounts.
func (s *Service) RunAccounts(ctx context.Context, every time.Duration) {
	if s.accounts == nil || !s.accounts.Persistent() {
		return
	}
	s.accounts.Run(ctx, every, func(err error) {
		s.log.Warn("reading the saved accounts again failed; the last ones read stand", "err", err)
	})
}

// asciiFold says whether two names are the same but for ASCII case. Not
// strings.EqualFold, whose Unicode folding takes the Kelvin sign for k and
// the long s for s: a name a provider lets someone choose must not match a
// listed administrator's by such a character.
func asciiFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// isAdmin says whether a person manages the console.
func (s *Service) isAdmin(u User) bool {
	for _, a := range s.cfg.Admins {
		if a != "" && (asciiFold(a, u.Username) || a == u.Subject || (u.Email != "" && asciiFold(a, u.Email))) {
			return true
		}
	}
	for _, g := range s.cfg.AdminGroups {
		if g != "" && contains(u.Groups, g) {
			return true
		}
	}
	return false
}

type ctxKey struct{}

// SessionFrom reads the session the middleware attached to a request.
func SessionFrom(ctx context.Context) (Session, bool) {
	sess, ok := ctx.Value(ctxKey{}).(Session)
	return sess, ok
}

// WithSession attaches a session to a context: for the console's own
// requests made on a person's behalf, such as Sherlock's reads.
func WithSession(ctx context.Context, sess Session) context.Context {
	return context.WithValue(ctx, ctxKey{}, sess)
}

// AnonymousRole reads the role everyone holds with sign-in off: viewer
// (the default) or admin. A super role would make whoever reaches the
// console its administrator, so it is refused.
func AnonymousRole(s string) (roles.ID, error) {
	switch roles.ID(s) {
	case "", roles.Viewer:
		return roles.Viewer, nil
	case roles.Admin:
		return roles.Admin, nil
	case roles.SuperAdmin, roles.SuperViewer:
		return "", fmt.Errorf("%s needs sign-in: with sign-in off, everyone is viewer or admin", s)
	}
	return "", fmt.Errorf("%q is not a role: use viewer or admin", s)
}

// anonymousAs is the session every request gets when sign-in is off.
func anonymousAs(role roles.ID) Session {
	return Session{ID: "", User: User{Subject: "anonymous", Username: "anonymous", Name: "Anonymous"}, Roles: []roles.ID{role}, Method: "none"}
}

// Open paths need no session: the health probes and metrics, the sign-in
// pages with their assets, and the browser app's static files, which are
// the same for everyone.
func openPath(p string) bool {
	switch {
	case p == "/healthz", p == "/readyz", p == "/metrics":
		return true
	case p == "/signin", strings.HasPrefix(p, "/signin/"), p == "/signin.css", p == "/signin.js", p == "/signout", p == "/setup":
		return true
	case strings.HasPrefix(p, "/assets/"), p == "/favicon.svg", p == "/favicon.ico", p == "/manifest.webmanifest":
		return true
	}
	return false
}

// staticPath says whether a path is one of the static files, the same for
// everyone and answered as publicly cacheable: no cookie is set on them,
// since a shared cache could keep it and hand it to others.
func staticPath(p string) bool {
	return strings.HasPrefix(p, "/assets/") || p == "/favicon.svg" || p == "/favicon.ico" || p == "/manifest.webmanifest" || p == "/signin.css" || p == "/signin.js"
}

// Gate checks the session. It returns the request with the session in its
// context, or nil after answering: a 401 for the API, the sign-in page for
// a page.
func (s *Service) Gate(w http.ResponseWriter, r *http.Request) *http.Request {
	if s.cfg.Mode == ModeNone {
		return r.WithContext(context.WithValue(r.Context(), ctxKey{}, s.anonymous))
	}
	if sess, ok := s.sessionOf(r); ok {
		// A session made while the session store was away becomes a stored
		// one at its first request after the store is back (DB-65). Not on
		// a stream: its answer may carry no cookie, and it stays open. Not
		// on a static file, whose answer a shared cache may keep.
		// The stored session ends when the signed one would have: the
		// exchange gives no more than the signed session had.
		ended := false
		if sess.Signed && !streams(r) && !staticPath(r.URL.Path) {
			if stored, made, ok := s.sessions.Exchange(sess); ok {
				// The stored session holds the roles of its exchange, which
				// may have been taken away since: the person is what they are
				// now, as for any session, or is refused.
				if now, alive := s.live(*stored); !alive {
					ended = true
				} else {
					s.setSession(w, r, stored)
					// What handles the request from here on, the leader it
					// may be forwarded to as well, finds the stored session.
					carry(r, stored.ID)
					if made {
						s.record(r, audit.ActionSessionExchange, stored.User, audit.OutcomeOK,
							"a session made while the session store was unavailable, kept in its cookie, was exchanged for a stored one now that the store is back; it ends when the first would have, at "+stored.Expires.UTC().Format("15:04 UTC"))
					}
					sess = now
				}
			} else if s.sessions.Revoked(sess) {
				// The store holds the ending of this session: it was signed
				// out, or ended by an administrator, where this replica did
				// not see it.
				ended = true
			}
		}
		if !ended {
			return r.WithContext(context.WithValue(r.Context(), ctxKey{}, sess))
		}
		// An open path's handler looks for the session itself, and finds
		// none.
	}
	if openPath(r.URL.Path) {
		return r
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "sign in to use the console", "signin": "/signin"})
		return nil
	}
	if s.firstRun() {
		s.renderSetup(w, r, "", http.StatusOK)
		return nil
	}
	s.renderSignIn(w, r, "", http.StatusOK)
	return nil
}

// backgroundHeader marks a request the page makes by itself, on a timer or
// a refresh tick. Claiming it only gives up activity, so nothing checks who
// sent it.
const backgroundHeader = "X-221B-Background"

// background says whether a request is the page's own rather than the
// person's: it finds the session, and its expiry, without counting as
// activity, so the idle limit ends a session left open in a tab (P3-01).
// EventSource and WebSocket cannot set a header and open again by
// themselves; what they do send says what they are, on every path.
func background(r *http.Request) bool {
	return r.Header.Get(backgroundHeader) != "" || strings.Contains(r.Header.Get("Accept"), "text/event-stream") || strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// carry puts a session's cookie in a request in place of the one it came
// with.
func carry(r *http.Request, id string) {
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name != cookieSession {
			r.AddCookie(c)
		}
	}
	r.AddCookie(&http.Cookie{Name: cookieSession, Value: id})
}

// streams says whether a request opens an event stream or a WebSocket.
func streams(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/event-stream") || strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

func (s *Service) sessionOf(r *http.Request) (Session, bool) {
	c, err := r.Cookie(cookieSession)
	if err != nil || c.Value == "" {
		return Session{}, false
	}
	find := s.sessions.Get
	if background(r) {
		find = s.sessions.peek
	}
	sess, ok := find(c.Value)
	if !ok {
		// A request another replica forwarded, for a session that replica
		// holds and this one cannot ask about (vouch.go).
		v, vouched := vouchedFor(r, c.Value)
		if !vouched {
			return Session{}, false
		}
		if sess, ok = s.sessions.takeVouched(c.Value, v); !ok {
			return Session{}, false
		}
		return s.liveVouched(sess)
	}
	return s.live(sess)
}

// secure says whether the request came over TLS, directly or through a
// proxy that says so; the cookies are then marked Secure.
func secure(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// setSession sets the session's cookie: its ID, or for a session made
// while the session store was away the signed session itself. The browser
// keeps it no longer than the session lasts.
func (s *Service) setSession(w http.ResponseWriter, r *http.Request, sess *Session) {
	maxAge := int(s.cfg.SessionMax / time.Second)
	// A signed session, and the stored one it is exchanged for, end when
	// the signed one expires: the browser keeps neither any longer.
	if left := int(sess.Expires.Sub(s.now()) / time.Second); sess.Signed || left < maxAge {
		maxAge = max(left, 1)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieSession, Value: sess.ID, Path: "/", HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode, MaxAge: maxAge})
}

// clearCookie removes a cookie; the path must be the one it was set with.
func clearCookie(w http.ResponseWriter, r *http.Request, name, path string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: path, HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// safeNext keeps a redirect on this site: a path, with its query and hash.
// A backslash or control character anywhere is refused: http.Redirect
// cleans the path, so /./\evil.example would become /\evil.example, which
// browsers read as //evil.example.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsFunc(next, func(c rune) bool { return c == '\\' || c < 0x20 || c == 0x7f }) {
		return "/"
	}
	if u, err := url.Parse(next); err != nil || u.Host != "" || u.Scheme != "" {
		return "/"
	}
	return next
}

// Route is one path the service serves.
type Route struct {
	Pattern string
	Name    string
	Handler http.HandlerFunc
}

// Accounts returns the local accounts, nil when there are none (sign-in
// off, or no local users).
func (s *Service) Accounts() *Accounts { return s.accounts }

// Routes lists the sign-in endpoints for the API mux.
func (s *Service) Routes() []Route {
	routes := []Route{
		{"GET /signin", "signin", s.getSignIn},
		{"POST /signin", "signin-local", s.postSignIn},
		{"GET /signin/password", "signin-password", s.getPassword},
		{"POST /signin/password", "signin-password", s.postPassword},
		{"GET /signin/start", "signin-start", s.startOIDC},
		{"POST /signin/start", "signin-start", s.startOIDC},
		{"GET /signin/callback", "signin-callback", s.callback},
		{"POST /signout", "signout", s.signOut},
		{"GET /signin.css", "signin-asset", s.asset("signin.css", "text/css; charset=utf-8")},
		{"GET /signin.js", "signin-asset", s.asset("signin.js", "text/javascript; charset=utf-8")},
		{"GET /api/v1/me", "me", s.me},
		{"GET /setup", "setup", s.getSetup},
		{"POST /setup", "setup-create", s.postSetup},
	}
	return append(routes, s.adminRoutes()...)
}

func (s *Service) asset(name, ctype string) http.HandlerFunc {
	b, err := pageFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(b)
	}
}

// pageData fills the sign-in page.
type pageData struct {
	Title    string
	Mode     Mode
	Provider string
	Error    string
	// Notice says what went right: a password changed (6.4).
	Notice string
	// Temporary says the person is signed in with a session made while the
	// session store was away, and how long it lasts (DB-65): the page then
	// shows that and a way on, and no form.
	Temporary string
	Next      string
	Email     string
	Local     bool
	OIDC      bool
	Off       bool
	Form      string
}

func (s *Service) renderSignIn(w http.ResponseWriter, r *http.Request, msg string, code int) {
	d := pageData{Title: s.cfg.Title, Mode: s.cfg.Mode, Error: msg, Next: safeNext(r.URL.Query().Get("next")), Local: s.cfg.Mode == ModeLocal || s.cfg.Mode == ModeLDAP, OIDC: s.cfg.Mode == ModeOIDC, Off: s.cfg.Mode == ModeNone}
	if r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/signin") && r.URL.Query().Get("next") == "" {
		// Served in place of a page, such as the report page (Phase 12):
		// back to it after signing in.
		d.Next = safeNext(r.URL.RequestURI())
	}
	if s.provider != nil {
		d.Provider = s.provider.Name()
	}
	if r.Method == http.MethodPost {
		// What the handler parsed, within the form's limit: the page is
		// also the answer to a POST nobody signed in to make, whose body
		// is not read here (r.PostForm is nil then).
		d.Email = audit.Clip(r.PostForm.Get("email"), maxLogin)
		d.Next = safeNext(r.PostForm.Get("next"))
	} else if r.URL.Query().Get("changed") == "1" && msg == "" {
		d.Notice = "Your password is changed. Sign in with the new one."
	}
	if d.Local {
		// A fresh token for the form, in the page and in a cookie only this
		// site's pages send (SameSite=Strict): a form posted from elsewhere
		// cannot carry both.
		d.Form = formTokenOf(r)
		http.SetCookie(w, &http.Cookie{Name: cookieForm, Value: d.Form, Path: "/signin", HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteStrictMode, MaxAge: formLife})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if err := s.page.Execute(w, d); err != nil {
		s.log.Warn("rendering the sign-in page", "err", err)
	}
}

// getSignIn shows the sign-in page, or goes on when already signed in.
func (s *Service) getSignIn(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Mode == ModeNone {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusFound)
		return
	}
	// The gate has looked already, and may have given the session a new
	// cookie this request does not carry.
	sess, ok := SessionFrom(r.Context())
	if !ok {
		sess, ok = s.sessionOf(r)
	}
	if ok {
		if sess.Signed {
			s.renderTemporary(w, r, sess)
			return
		}
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusFound)
		return
	}
	if s.firstRun() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	s.renderSignIn(w, r, "", http.StatusOK)
}

// tooLargeText is what a person is told whose session, made while the
// session store is away, would not fit a cookie.
const tooLargeText = "You cannot be signed in just now. The session store is unavailable, and you are in too many groups for a session kept in the browser instead. A local account can sign in. Try again when the store is back."

// spoken writes a length of time as a person says it.
func spoken(d time.Duration) string {
	unit := func(n int64, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return unit(int64(d/time.Hour), "hour")
	case d >= time.Minute && d%time.Minute == 0:
		return unit(int64(d/time.Minute), "minute")
	}
	return d.String()
}

// temporaryText is what a person is told who signed in while the session
// store was away (DB-65).
func (s *Service) temporaryText(sess Session) string {
	return "You are signed in. The session store was unavailable when you signed in, so this session lasts " + spoken(s.cfg.OutageSession) +
		" and cannot be extended: at " + sess.Expires.UTC().Format("15:04 UTC") + " you will be asked to sign in again."
}

// renderTemporary shows the sign-in page to someone signed in with a
// session made while the session store was away: what that means, and the
// way on to the page they asked for.
func (s *Service) renderTemporary(w http.ResponseWriter, r *http.Request, sess Session) {
	d := pageData{Title: s.cfg.Title, Mode: s.cfg.Mode, Temporary: s.temporaryText(sess), Next: safeNext(r.URL.Query().Get("next"))}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.page.Execute(w, d); err != nil {
		s.log.Warn("rendering the sign-in page", "err", err)
	}
}

// begin starts a person's session at sign-in and sets its cookie. When the
// session cannot be started it answers with the sign-in page and reports
// false.
func (s *Service) begin(w http.ResponseWriter, r *http.Request, sess Session) (*Session, bool) {
	started, err := s.sessions.Open(sess)
	if err != nil {
		s.record(r, audit.ActionSignInFailed, sess.User, audit.OutcomeFailed, "the session store is unavailable, and the person's groups do not fit a session kept in its cookie")
		s.log.Warn("a sign-in was refused: the session store is away, and the person's groups do not fit a cookie", "user", sess.User.Username, "method", sess.Method, "groups", len(sess.User.Groups))
		s.renderSignIn(w, r, tooLargeText, http.StatusServiceUnavailable)
		return nil, false
	}
	s.setSession(w, r, started)
	return started, true
}

// landing is where a person goes once signed in: the page they asked for,
// or first the sign-in page, which says what a session made while the
// session store was away is.
func landing(started *Session, next string) string {
	if started.Signed {
		return "/signin?next=" + url.QueryEscape(next)
	}
	return next
}

// outageNote is added to a sign-in's audit record when the session was
// made while the session store was away.
func (s *Service) outageNote(started *Session) string {
	if !started.Signed {
		return ""
	}
	return "; the session store was unavailable, so the session is kept in its cookie and lasts " + spoken(s.cfg.OutageSession)
}

// from is the address a request came from, for the audit log.
func from(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// addressKey is what the limits per address count by: an IPv4 address, or
// an IPv6 address's /64, which one client has to itself and can change
// its address within at will.
func addressKey(addr string) string {
	ip := net.ParseIP(addr)
	if ip == nil || ip.To4() != nil {
		return addr
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// maxDetail bounds the detail of a record the sign-in pages write: some of
// it comes from a request nobody has signed in to make.
const maxDetail = 1024

func (s *Service) record(r *http.Request, action string, who User, outcome, detail string) {
	if s.audit == nil {
		return
	}
	s.audit.Record(audit.Event{Action: action, Who: audit.Who{Subject: who.Subject, Email: who.Email, Name: who.Name}, Outcome: outcome, Detail: audit.Clip(detail, maxDetail), From: from(r)})
}

const (
	// maxLogin bounds a user name at the sign-in pages: longer than any
	// account or directory name, and what the audit record keeps.
	maxLogin = audit.MaxName
	// maxFormBody bounds what the sign-in, password and first-run forms
	// read, before anyone has signed in.
	maxFormBody = 64 << 10
)

// formLogin reads the user name of a form, and says whether it can be one:
// short enough, and without a control character (a zero byte, a line
// break). One that cannot comes back cut to maxLogin, its control
// characters and any text that is not UTF-8 replaced, so what the audit
// record keeps of it is plain text.
func formLogin(s string) (string, bool) {
	login := Login(s)
	clean := plainText(login)
	if len(login) > maxLogin || clean != login {
		return audit.Clip(clean, maxLogin), false
	}
	return login, true
}

// plainText replaces in text a request sent the control characters and
// what is not UTF-8, for a record or a page.
func plainText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(s, string(utf8.RuneError)))
}

// attempt counts a password attempt and says whether it may proceed:
// every address meets the same limit, whatever headers the request
// carries. Attempts wait for a hashing slot, so past a queue they are
// refused here, before they cost anything.
func (s *Service) attempt(r *http.Request, login string) bool {
	ok, _ := s.attemptBy(r, login)
	return ok
}

// attemptBy is attempt that also says what refused: the hashing queue, the
// address or the account.
func (s *Service) attemptBy(r *http.Request, login string) (ok bool, refusedBy string) {
	if hashingFull() {
		return false, "the hashing queue"
	}
	if !s.perAddress.allow(addressKey(from(r))) {
		return false, "address " + addressKey(from(r))
	}
	// An account is one bucket, whether its user name or its email was
	// typed.
	key := login
	if s.accounts != nil {
		if a, ok := s.accounts.Find(login); ok {
			key = a.Username
		}
	}
	if !s.perAccount.allow(key) {
		return false, "account " + key
	}
	return true, ""
}

// recordRefusal writes the audit record of a request refused for too many
// attempts, once a minute for each action and what refused it: the
// refusals after it in that minute are of the same flood.
func (s *Service) recordRefusal(r *http.Request, action string, who User, refusedBy string) {
	if s.refusals.allow(action + "\x00" + refusedBy) {
		s.record(r, action, who, audit.OutcomeDenied, "too many attempts; more in the next minute are not recorded")
	}
}

// refusedText is what a person is told when they cannot sign in, whatever
// the reason: a wrong password, a disabled account, a directory person in no
// listed group (RB-21). The audit record has the reason.
const refusedText = "You cannot sign in. Check your username and password. If they are right, you may not have access to this console; ask an administrator."

// postSignIn signs a local account or a directory person in.
func (s *Service) postSignIn(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Mode != ModeLocal && s.cfg.Mode != ModeLDAP {
		http.Error(w, "local sign-in is off", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
	if err := r.ParseForm(); err != nil {
		s.renderSignIn(w, r, "The form could not be read.", http.StatusBadRequest)
		return
	}
	// The headers, where the browser sends them, and the form's token
	// (a form post carries Origin: null under the console's referrer
	// policy, and plain HTTP to a non-local address no Sec-Fetch-Site at
	// all, so the token is what every browser can be held to).
	if !sameSiteHeaders(r, true) || !s.formToken(r) {
		s.renderSignIn(w, r, "That sign-in did not come from this console. Try again from this page.", http.StatusForbidden)
		return
	}
	login, fits := formLogin(r.PostFormValue("email"))
	password := r.PostFormValue("password")
	if ok, by := s.attemptBy(r, login); !ok {
		s.recordRefusal(r, audit.ActionSignInFailed, User{Username: login, Email: login}, by)
		s.renderSignIn(w, r, "Too many attempts. Wait a minute and try again.", http.StatusTooManyRequests)
		return
	}
	refuse := func(reason string) {
		s.record(r, audit.ActionSignInFailed, User{Username: login, Email: login}, audit.OutcomeFailed, reason)
		s.renderSignIn(w, r, refusedText, http.StatusUnauthorized)
	}
	if !fits {
		refuse("the user name is too long or holds a control character")
		return
	}
	acct, local := s.accounts.Find(login)
	if !local && s.dir != nil {
		// A password check on the dummy hash first, as a local account's
		// wrong password costs one before the directory is asked: how long
		// the answer takes does not tell local account names from others.
		CheckPassword(dummyHash, password)
		s.signInDirectory(w, r, login, password, refuse, false)
		return
	}
	// The check runs on a dummy hash when the account is unknown, so the
	// answer takes as long either way.
	hash := acct.PasswordHash
	if !local {
		hash = dummyHash
	}
	if !CheckPassword(hash, password) || !local {
		// A local account and a directory person may share a name: the
		// local password is tried first, then the directory's.
		if local && s.dir != nil {
			s.signInDirectory(w, r, login, password, refuse, true)
			return
		}
		refuse("wrong user name or password")
		return
	}
	// The hash checked is this replica's copy, which may be seconds older
	// than a reset made on another: the account as saved decides.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	now, still := s.accounts.Current(ctx, acct.Username)
	cancel()
	if !still || (now.PasswordHash != acct.PasswordHash && !CheckPassword(now.PasswordHash, password)) {
		if s.dir != nil {
			s.signInDirectory(w, r, login, password, refuse, true)
			return
		}
		refuse("wrong user name or password: the password was changed meanwhile")
		return
	}
	acct = now
	if acct.Disabled {
		if s.dir != nil {
			s.signInDirectory(w, r, login, password, refuse, true)
			return
		}
		refuse("the account is disabled")
		return
	}
	user := User{Subject: "local:" + acct.Username, Username: acct.Username, Email: acct.Email, Name: acct.Name, Groups: append([]string(nil), acct.Groups...)}
	if s.start(w, r, Session{User: user, Method: string(ModeLocal)}, roles.Local, acct.Super, "local account") {
		s.accounts.SignedIn(acct.Username, s.now())
	}
}

// start gives a person their session: roles worked out, cookie set, audit
// record written, and on to the page they asked for. It reports false when
// the session could not be started, and the person has been told.
func (s *Service) start(w http.ResponseWriter, r *http.Request, sess Session, src roles.Source, supers []roles.ID, how string) bool {
	g := s.grant(src, sess.User, supers)
	g.apply(&sess)
	started, ok := s.begin(w, r, sess)
	if !ok {
		return false
	}
	http.SetCookie(w, &http.Cookie{Name: cookieForm, Value: "", Path: "/signin", HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteStrictMode, MaxAge: -1})
	if len(g.Dropped) > 0 {
		s.record(r, audit.ActionNameRefused, sess.User, audit.OutcomeDenied, "reserved group names dropped: "+strings.Join(g.Dropped, ", "))
	}
	s.record(r, audit.ActionSignIn, sess.User, audit.OutcomeOK, how+s.outageNote(started))
	s.log.Info("signed in", "user", sess.User.Username, "method", sess.Method, "admin", started.Admin, "roles", len(started.Roles), "store_away", started.Signed)
	http.Redirect(w, r, landing(started, safeNext(r.PostFormValue("next"))), http.StatusSeeOther)
	return true
}

// signInDirectory signs a person in with the directory (RB-21, RB-22).
// localTried says a local account of that name refused the password: then a
// directory that cannot be reached is a plain refusal, not an outage page.
func (s *Service) signInDirectory(w http.ResponseWriter, r *http.Request, login, password string, refuse func(string), localTried bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	p, err := s.dir.Authenticate(ctx, login, password)
	switch {
	case errors.Is(err, ErrDirectoryDown) && localTried:
		refuse("wrong password for the local account, and the directory cannot be reached: " + cleanErr(err))
		return
	case errors.Is(err, ErrDirectoryDown):
		s.record(r, audit.ActionSignInFailed, User{Username: login, Email: login}, audit.OutcomeFailed, "the directory cannot be reached: "+cleanErr(err))
		s.renderSignIn(w, r, "The directory cannot be reached, so nobody can sign in just now. People already signed in can keep working. Try again in a minute.", http.StatusServiceUnavailable)
		return
	case err != nil:
		refuse("the directory refused the user name or password")
		return
	}
	user := User{Subject: "ldap:" + p.Username, Username: p.Username, Email: p.Email, Name: p.Name, Groups: p.Groups}
	if g := s.grant(roles.LDAP, user, nil); len(g.Roles) == 0 {
		refuse("signed in to the directory, but in none of the groups listed for a role")
		return
	}
	s.people.seen(p)
	s.start(w, r, Session{User: user, Method: string(ModeLDAP), Ref: p.Ref}, roles.LDAP, nil, "directory, "+s.dir.URL())
}

// dummyHash is checked against when the account does not exist.
var dummyHash = func() string {
	h, err := HashPassword("not-a-real-password")
	if err != nil {
		panic(err)
	}
	return h
}()

// signInState is what the browser carries through the OIDC round trip.
type signInState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Next     string `json:"x"`
	At       int64  `json:"t"`
}

// redirectURL is where the provider sends people back.
func (s *Service) redirectURL(r *http.Request) string {
	if s.cfg.OIDC.RedirectURL != "" {
		return s.cfg.OIDC.RedirectURL
	}
	scheme := "http"
	if secure(r) {
		scheme = "https"
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		host = h
	}
	return scheme + "://" + host + "/signin/callback"
}

// startOIDC sends the person to the provider.
func (s *Service) startOIDC(w http.ResponseWriter, r *http.Request) {
	if s.provider == nil {
		http.Error(w, "OIDC sign-in is off", http.StatusNotFound)
		return
	}
	next := r.URL.Query().Get("next")
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
		if err := r.ParseForm(); err != nil {
			s.renderSignIn(w, r, "The form could not be read.", http.StatusBadRequest)
			return
		}
		next = r.PostForm.Get("next")
	}
	st := signInState{State: randomID(), Nonce: randomID(), Verifier: oauth2.GenerateVerifier(), Next: safeNext(next), At: s.now().Unix()}
	authURL, err := s.provider.AuthURL(r.Context(), s.redirectURL(r), st.State, st.Nonce, st.Verifier)
	if err != nil {
		s.log.Warn("sign-in unavailable", "err", err)
		s.renderSignIn(w, r, "The sign-in provider cannot be reached: "+err.Error(), http.StatusBadGateway)
		return
	}
	b, _ := json.Marshal(st)
	http.SetCookie(w, &http.Cookie{Name: cookieSignIn, Value: base64.RawURLEncoding.EncodeToString(b), Path: "/signin", HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	http.Redirect(w, r, authURL, http.StatusFound)
}

// callback finishes the OIDC sign-in.
func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	if s.provider == nil {
		http.Error(w, "OIDC sign-in is off", http.StatusNotFound)
		return
	}
	// Anyone can come here with a state cookie of their own making, so the
	// callback counts against the per-address limit before it records
	// anything or asks the provider.
	if !s.perAddress.allow(addressKey(from(r))) {
		s.recordRefusal(r, audit.ActionSignInFailed, User{}, "address "+addressKey(from(r)))
		s.renderSignIn(w, r, "Too many attempts. Wait a minute and try again.", http.StatusTooManyRequests)
		return
	}
	c, err := r.Cookie(cookieSignIn)
	var st signInState
	if err == nil {
		if raw, derr := base64.RawURLEncoding.DecodeString(c.Value); derr == nil {
			err = json.Unmarshal(raw, &st)
		} else {
			err = derr
		}
	}
	if err != nil || st.State == "" {
		s.renderSignIn(w, r, "This sign-in has expired or did not start here. Try again.", http.StatusBadRequest)
		return
	}
	clearCookie(w, r, cookieSignIn, "/signin")
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		s.renderSignIn(w, r, "This sign-in does not match the one that started. Try again.", http.StatusBadRequest)
		return
	}
	if s.now().Unix()-st.At > 600 {
		s.renderSignIn(w, r, "This sign-in took too long. Try again.", http.StatusBadRequest)
		return
	}
	if e := q.Get("error"); e != "" {
		msg := e
		if d := q.Get("error_description"); d != "" {
			msg += ": " + d
		}
		msg = audit.Clip(plainText(msg), maxDetail)
		s.record(r, audit.ActionSignInFailed, User{}, audit.OutcomeFailed, "the provider refused: "+msg)
		s.renderSignIn(w, r, "The provider did not sign you in ("+msg+").", http.StatusUnauthorized)
		return
	}
	id, err := s.provider.Exchange(r.Context(), s.redirectURL(r), q.Get("code"), st.Verifier, st.Nonce)
	if err != nil {
		s.log.Warn("sign-in failed", "err", err)
		s.record(r, audit.ActionSignInFailed, User{}, audit.OutcomeFailed, err.Error())
		s.renderSignIn(w, r, "Sign-in failed: "+err.Error(), http.StatusUnauthorized)
		return
	}
	user := User{Subject: id.Subject, Username: id.Username, Email: id.Email, Name: id.Name, Groups: id.Groups}
	// A user name Kubernetes or 221B reserves is refused (RB-17): the
	// console would act as system:… or as a local or directory person.
	if s.cfg.Prefixes.Reserved(user.Username) {
		s.record(r, audit.ActionNameRefused, user, audit.OutcomeDenied, "reserved user name refused: "+user.Username)
		s.renderSignIn(w, r, "You cannot sign in: the provider names you "+user.Username+", a name reserved for Kubernetes or 221B. Ask an administrator.", http.StatusForbidden)
		return
	}
	g := s.grant(roles.OIDC, user, nil)
	sess := Session{User: user, Method: string(ModeOIDC)}
	g.apply(&sess)
	started, ok := s.begin(w, r, sess)
	if !ok {
		return
	}
	if len(g.Dropped) > 0 {
		s.record(r, audit.ActionNameRefused, user, audit.OutcomeDenied, "reserved group names dropped: "+strings.Join(g.Dropped, ", "))
	}
	s.record(r, audit.ActionSignIn, user, audit.OutcomeOK, "OIDC, "+s.provider.Name()+s.outageNote(started))
	s.log.Info("signed in", "user", user.Username, "method", "oidc", "admin", started.Admin, "groups", len(user.Groups), "store_away", started.Signed)
	http.Redirect(w, r, landing(started, safeNext(st.Next)), http.StatusSeeOther)
}

// signOut ends the session.
func (s *Service) signOut(w http.ResponseWriter, r *http.Request) {
	if !SameSite(r) {
		http.Error(w, "sign out from the console itself", http.StatusForbidden)
		return
	}
	sess, ok := s.sessionOf(r)
	if ok {
		s.sessions.Delete(sess.ID)
		s.record(r, audit.ActionSignOut, sess.User, audit.OutcomeOK, "")
	} else if c, err := r.Cookie(cookieSession); err == nil && (plausibleID(c.Value) || signedShape(c.Value)) && s.cfg.Mode != ModeNone {
		// This replica cannot look the session up (the store away, and it
		// never held it): it is ended all the same, refused here and the
		// store told when it can be, so the sign-out holds everywhere.
		s.sessions.Delete(c.Value)
	}
	// The gate may have started, for this very request, a stored session
	// in place of one made while the session store was away: that one ends
	// too.
	if cur, has := SessionFrom(r.Context()); has && cur.ID != "" && cur.ID != sess.ID && s.cfg.Mode != ModeNone {
		s.sessions.Delete(cur.ID)
	}
	clearCookie(w, r, cookieSession, "/")
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"signedOut":true}` + "\n"))
		return
	}
	http.Redirect(w, r, "/signin", http.StatusSeeOther)
}

// Me is what /api/v1/me tells the browser.
type Me struct {
	Mode  Mode `json:"mode"`
	User  User `json:"user"`
	Admin bool `json:"admin"`
	// Roles are the roles the person holds, from the most to the least
	// privileged (RB-41).
	Roles    []roles.ID `json:"roles,omitempty"`
	Method   string     `json:"method"`
	Provider string     `json:"provider,omitempty"`
	// SessionIdle is how long the session lives without activity, in
	// seconds.
	SessionIdle int `json:"sessionIdleSeconds"`
	// UntrustedProxy, for a SuperAdmin, is the address of a peer that sent
	// a forwarding header without being listed under auth.trustedProxies
	// (SEC-30).
	UntrustedProxy string `json:"untrustedProxy,omitempty"`
	// Automation, for a SuperAdmin, says Automation is part of this
	// console: its run profiles are a page of Administration (owner-56).
	Automation bool `json:"automation,omitempty"`
	// Version is the console's version (the chart's) and Build the short
	// commit of a build that is not a release, for the account menu's last
	// line (RB-58). Given to people signed in only: never with sign-in
	// off, where nobody is, nor on the sign-in page, since an exact build
	// helps an attacker match known flaws.
	Version string `json:"version,omitempty"`
	Build   string `json:"build,omitempty"`
}

// ProxyWatch is what notices a proxy that is not trusted (SEC-30).
func (s *Service) ProxyWatch() *ProxyWatch { return s.cfg.ProxyWatch }

func (s *Service) me(w http.ResponseWriter, r *http.Request) {
	sess, ok := SessionFrom(r.Context())
	if !ok {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"sign in to use the console","signin":"/signin"}` + "\n"))
		return
	}
	me := Me{Mode: s.cfg.Mode, User: sess.User, Admin: sess.Admin, Roles: sess.Roles, Method: sess.Method, SessionIdle: int(s.cfg.SessionIdle / time.Second)}
	if s.provider != nil {
		me.Provider = s.provider.Name()
	}
	if sess.Admin {
		me.UntrustedProxy = s.cfg.ProxyWatch.Peer()
		me.Automation = s.cfg.Automation
	}
	if s.cfg.Mode != ModeNone {
		me.Version, me.Build = version.Console(), version.Build()
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(me)
}

// SameSite says whether a request that changes something came from the
// console's own pages (X-06): browsers mark cross-site requests with
// Sec-Fetch-Site, and older ones send Origin, which must match the host.
// A request with neither header is not from a browser page; the cookie
// alone gets it in, as it did before Phase 3.
func SameSite(r *http.Request) bool {
	return sameSiteHeaders(r, false)
}

// sameSiteHeaders reads Sec-Fetch-Site and Origin. nullOrigin says whether
// "Origin: null" passes: a form posted by the console's own pages carries
// it, because the Referrer-Policy is no-referrer, so the sign-in form
// relies on its token instead; a fetch from the app carries the real
// origin, so the API does not take null.
func sameSiteHeaders(r *http.Request, nullOrigin bool) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if origin == "null" {
		return nullOrigin
	}
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

// formLife is how long a form's token cookie lives: a day, so a sign-in
// page left open over lunch, or overnight, still signs in.
const formLife = 24 * 3600

// formTokenOf is the token for a form: the one the browser's cookie holds
// already, while it lives, so a page opened in a second tab does not make
// the first one's form refused; a fresh one otherwise. A successful
// sign-in clears it.
func formTokenOf(r *http.Request) string {
	if c, err := r.Cookie(cookieForm); err == nil && plausibleID(c.Value) {
		return c.Value
	}
	return randomID()
}

// formToken says whether a posted sign-in form carries the token of the
// page it was served with, in the field and in the cookie alike.
func (s *Service) formToken(r *http.Request) bool {
	c, err := r.Cookie(cookieForm)
	if err != nil || c.Value == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(r.PostFormValue("form"))) == 1
}
