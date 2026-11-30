package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/roles"
)

// The Users page's data and the changes a SuperAdmin makes to local users
// (RB-43, RB-46, RB-51). Nothing here writes to a cluster: roles and
// bindings come from the chart (RB-52). Hashes never leave the server.

func (s *Service) adminRoutes() []Route {
	return []Route{
		{"GET /api/v1/admin/users", "admin-users", s.getUsers},
		{"POST /api/v1/admin/users", "admin-users-create", s.postUser},
		{"PATCH /api/v1/admin/users/{username}", "admin-users-update", s.patchUser},
		{"DELETE /api/v1/admin/users/{username}", "admin-users-delete", s.deleteUser},
		{"POST /api/v1/admin/users/{username}/groups", "admin-users-groups", s.postGroups},
		{"PUT /api/v1/admin/users/{username}/super", "admin-users-super", s.putSuper},
		{"DELETE /api/v1/admin/users/{username}/sessions", "admin-users-sessions", s.deleteSessions},
		{"POST /api/v1/admin/ldap/refresh", "admin-ldap-refresh", s.postRefresh},
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// superAdmin lets a SuperAdmin through. Everyone else, and a console with
// sign-in off, is refused: there are no users to manage (RB-31).
func (s *Service) superAdmin(w http.ResponseWriter, r *http.Request, change bool) (Session, bool) {
	sess, ok := SessionFrom(r.Context())
	if !ok || s.cfg.Mode == ModeNone {
		fail(w, http.StatusForbidden, "There are no users to manage when sign-in is off.")
		return Session{}, false
	}
	if !sess.Admin {
		fail(w, http.StatusForbidden, "Only a SuperAdmin can do this.")
		return Session{}, false
	}
	if change && !SameSite(r) {
		fail(w, http.StatusForbidden, "This change did not come from the console itself.")
		return Session{}, false
	}
	return sess, true
}

type holding struct {
	Role       roles.ID `json:"role"`
	Via        string   `json:"via,omitempty"`
	Namespaces []string `json:"namespaces,omitempty"`
}

// UserRow is one person on the Users page.
type UserRow struct {
	ID         string     `json:"id"`
	Username   string     `json:"username"`
	Name       string     `json:"name,omitempty"`
	Email      string     `json:"email,omitempty"`
	Source     string     `json:"source"`
	Status     string     `json:"status"`
	StatusNote string     `json:"statusNote,omitempty"`
	LastSignIn *time.Time `json:"lastSignIn,omitempty"`
	Holdings   []holding  `json:"holdings"`
	Groups     []string   `json:"groups"`
	SuperRoles []roles.ID `json:"superRoles"`
	Managed    bool       `json:"managed"`
	KubeName   string     `json:"kubeName"`
	SignedIn   bool       `json:"signedIn,omitempty"`
	Self       bool       `json:"self,omitempty"`
}

type groupRow struct {
	Name       string   `json:"name"`
	Role       roles.ID `json:"role"`
	Namespaces []string `json:"namespaces"`
	Members    int      `json:"members"`
}

type ldapRow struct {
	URL      string     `json:"url"`
	State    string     `json:"state"`
	Message  string     `json:"message,omitempty"`
	LastSync *time.Time `json:"lastSync,omitempty"`
	NextSync *time.Time `json:"nextSync,omitempty"`
	People   int        `json:"people"`
	Groups   int        `json:"groups"`
	Errors   []string   `json:"errors"`
	Running  bool       `json:"running"`
}

type usersResponse struct {
	Users      []UserRow  `json:"users"`
	Groups     []groupRow `json:"groups"`
	LDAP       *ldapRow   `json:"ldap,omitempty"`
	CanCreate  bool       `json:"canCreate"`
	Persistent bool       `json:"persistent"`
}

func ptr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// signedIn lists the user names with a live session, by method.
func (s *Service) signedIn() map[string]bool {
	out := map[string]bool{}
	for _, x := range s.sessions.Live() {
		out[x.Method+":"+x.User.Username] = true
	}
	return out
}

// holdings says which roles a person holds and through what.
func (s *Service) holdings(src roles.Source, u User, supers []roles.ID) []holding {
	var out []holding
	for _, id := range supers {
		out = append(out, holding{Role: id})
	}
	switch src {
	case roles.Local:
		for _, name := range u.Groups {
			for _, g := range s.cfg.LocalGroups {
				if g.Name == name {
					out = append(out, holding{Role: g.Role, Via: g.Name, Namespaces: g.Namespaces})
				}
			}
		}
	default:
		for _, id := range roles.All {
			for _, g := range s.cfg.Lists[id] {
				if slices.Contains(u.Groups, g) {
					out = append(out, holding{Role: id, Via: g})
				}
			}
		}
	}
	if s.isAdmin(u) && !slices.ContainsFunc(out, func(h holding) bool { return h.Role == roles.SuperAdmin }) {
		out = append(out, holding{Role: roles.SuperAdmin})
	}
	for _, g := range s.cfg.ReporterGroups {
		if slices.Contains(u.Groups, g) && !slices.ContainsFunc(out, func(h holding) bool { return h.Role == roles.Reporter }) {
			out = append(out, holding{Role: roles.Reporter, Via: g})
		}
	}
	// Reporter (IS-20) is not one of the four and comes last.
	order := append(roles.All, roles.Reporter)
	slices.SortStableFunc(out, func(a, b holding) int { return slices.Index(order, a.Role) - slices.Index(order, b.Role) })
	if out == nil {
		// A list, never null: the Users page reads its length (web-lib#7).
		return []holding{}
	}
	return out
}

func (s *Service) accountRow(a Account, on map[string]bool, self string) UserRow {
	// The subject is the one a sign-in gives (auth.go), which auth.admins
	// may name (web-lib#7).
	u := User{Subject: "local:" + a.Username, Username: a.Username, Email: a.Email, Groups: a.Groups}
	row := UserRow{ID: "local:" + a.Username, Username: a.Username, Name: a.Name, Email: a.Email, Source: "local", Status: "active", LastSignIn: ptr(a.LastSignIn),
		Holdings: s.holdings(roles.Local, u, a.Super), Groups: append([]string{}, a.Groups...), SuperRoles: append([]roles.ID{}, a.Super...), Managed: a.Managed,
		KubeName: s.cfg.Prefixes.User(roles.Local, a.Username), SignedIn: on["local:"+a.Username], Self: a.Username == self}
	if a.Disabled {
		row.Status = "disabled"
	}
	if row.Holdings == nil {
		row.Holdings = []holding{}
	}
	return row
}

func (s *Service) usersView(self Session) usersResponse {
	on := s.signedIn()
	out := usersResponse{Users: []UserRow{}, Groups: []groupRow{}, CanCreate: s.cfg.Mode == ModeLocal, Persistent: true}
	if s.accounts != nil {
		out.Persistent = s.accounts.Persistent()
		selfName := ""
		if self.Method == string(ModeLocal) {
			selfName = self.User.Username
		}
		for _, a := range s.accounts.List() {
			out.Users = append(out.Users, s.accountRow(a, on, selfName))
		}
		for _, g := range s.accounts.Groups() {
			ns := g.Namespaces
			if ns == nil {
				ns = []string{}
			}
			out.Groups = append(out.Groups, groupRow{Name: g.Name, Role: g.Role, Namespaces: ns, Members: s.accounts.Members(g.Name)})
		}
	}
	if s.people != nil {
		st, list := s.people.snapshot()
		out.LDAP = &ldapRow{URL: st.URL, State: st.State, Message: st.Message, LastSync: ptr(st.Last), NextSync: ptr(st.Next), People: st.People, Groups: st.Groups, Errors: st.Errors, Running: st.Running}
		for _, d := range list {
			u := User{Subject: "ldap:" + d.Username, Username: d.Username, Email: d.Email, Groups: d.Groups}
			row := UserRow{ID: "ldap:" + d.Username, Username: d.Username, Name: d.Name, Email: d.Email, Source: "ldap", Status: "active", StatusNote: d.Note, LastSignIn: ptr(d.SignedIn),
				Holdings: s.holdings(roles.LDAP, u, nil), Groups: append([]string{}, d.Groups...), SuperRoles: []roles.ID{}, KubeName: s.cfg.Prefixes.User(roles.LDAP, d.Username),
				SignedIn: on["ldap:"+d.Username], Self: self.Method == string(ModeLDAP) && self.User.Username == d.Username}
			if d.Disabled {
				row.Status, row.Holdings = "disabled", []holding{}
			}
			out.Users = append(out.Users, row)
		}
	}
	return out
}

func (s *Service) getUsers(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.superAdmin(w, r, false)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.usersView(sess))
}

// recordUser writes the audit record of a change to a user (RB-54).
func (s *Service) recordUser(r *http.Request, by Session, action, target, detail, outcome string) {
	if s.audit == nil {
		return
	}
	s.audit.Record(audit.Event{Action: action, Who: audit.Who{Subject: by.User.Subject, Email: by.User.Email, Name: by.User.Name}, Target: target, Detail: detail, Outcome: outcome, From: from(r)})
}

func (s *Service) row(username string, by Session) UserRow {
	a, _ := s.accounts.Find(username)
	self := ""
	if by.Method == string(ModeLocal) {
		self = by.User.Username
	}
	return s.accountRow(a, s.signedIn(), self)
}

// refuseChange turns an account error into the response.
func refuseChange(w http.ResponseWriter, err error) {
	// The database away: a 503 in the console's words, by the error (DB-15).
	if db.Refuse(w, err) {
		return
	}
	switch {
	case errors.Is(err, ErrNotFound):
		fail(w, http.StatusNotFound, sentence(err.Error()))
	case errors.Is(err, ErrManaged):
		fail(w, http.StatusForbidden, sentence(err.Error()))
	case errors.Is(err, ErrLastSuperAdmin):
		fail(w, http.StatusConflict, sentence(err.Error()))
	case errors.Is(err, ErrUnavailable), errors.Is(err, ErrNewerAccounts):
		fail(w, http.StatusServiceUnavailable, sentence(err.Error()))
	default:
		fail(w, http.StatusBadRequest, sentence(err.Error()))
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "The request is not valid JSON of the expected shape.")
		return false
	}
	return true
}

func (s *Service) localOnly(w http.ResponseWriter) bool {
	if s.accounts == nil {
		fail(w, http.StatusNotFound, "This console has no local users.")
		return false
	}
	return true
}

func (s *Service) postUser(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.superAdmin(w, r, true)
	if !ok || !s.localOnly(w) {
		return
	}
	if s.cfg.Mode != ModeLocal {
		fail(w, http.StatusConflict, "Users come from the directory; local users are created in the deployment's values.")
		return
	}
	var in struct {
		Username string   `json:"username"`
		Name     string   `json:"name"`
		Email    string   `json:"email"`
		Password string   `json:"password"`
		Groups   []string `json:"groups"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	name := strings.TrimSpace(in.Username)
	// A new account whose name or email is in the deployment's admin list is
	// a SuperAdmin from its first sign-in: that cannot wait for approval, so
	// it is refused when another SuperAdmin could approve, as an email
	// changed to one is.
	held, alone := s.ListMakesSuperAdmin(sess, nil, Account{Username: name, Email: in.Email})
	if held {
		s.recordUser(r, sess, audit.ActionUserCreate, name, "the user name or email is in the deployment's admin list, which would make the user a SuperAdmin without another SuperAdmin's approval", audit.OutcomeDenied)
		fail(w, http.StatusConflict, "That user name or email is in the deployment's admin list, so it would make "+name+" a SuperAdmin, which waits for another SuperAdmin's approval. Create the user with another email, then make them a SuperAdmin on their roles (it waits for approval).")
		return
	}
	c := s.SuperAdminHold(sess, Account{Username: name, Email: in.Email}, nil, in.Groups)
	c.Alone = c.Alone || alone
	a, err := s.accounts.Create(ctx, NewAccount{Username: in.Username, Name: in.Name, Email: in.Email, Password: in.Password, Groups: c.Groups})
	if err != nil {
		s.recordUser(r, sess, audit.ActionUserCreate, name, err.Error(), audit.OutcomeFailed)
		refuseChange(w, err)
		return
	}
	s.recordUser(r, sess, audit.ActionUserCreate, a.Username, "groups: "+strings.Join(a.Groups, ", ")+aloneText(c), audit.OutcomeOK)
	s.answerHeld(ctx, w, r, sess, a.Username, c, http.StatusCreated)
}

// aloneText says, for the audit log, that a change made a SuperAdmin with
// nobody else to approve it.
func aloneText(c SuperChange) string {
	if c.Alone {
		return "; made a SuperAdmin at once: the only SuperAdmin, so nobody else could approve"
	}
	return ""
}

// answerHeld answers a change to a user, keeping what waits first: the
// answer says so, with 202.
func (s *Service) answerHeld(ctx context.Context, w http.ResponseWriter, r *http.Request, sess Session, username string, c SuperChange, code int) {
	if c.Hold == nil {
		writeJSON(w, code, s.row(username, sess))
		return
	}
	c.Hold.User = username
	saved, err := s.RequestSuperAdmin(ctx, r, sess, *c.Hold)
	held := HoldText(saved)
	if err != nil {
		held = "The rest of the change is made, but making " + username + " a SuperAdmin was not: " + err.Error()
	}
	writeJSON(w, http.StatusAccepted, struct {
		UserRow
		Held string `json:"held"`
	}{s.row(username, sess), held})
}

func (s *Service) patchUser(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.superAdmin(w, r, true)
	if !ok || !s.localOnly(w) {
		return
	}
	name := r.PathValue("username")
	var in struct {
		Disabled *bool   `json:"disabled"`
		Name     *string `json:"name"`
		Email    *string `json:"email"`
		Password *string `json:"password"`
		// CurrentPassword is the SuperAdmin's own, which a password change
		// asks for (6.4).
		CurrentPassword string `json:"currentPassword"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Password != nil && !s.ownPassword(w, r, sess, in.CurrentPassword) {
		return
	}
	alone := false
	if in.Email != nil {
		var held bool
		if held, alone = s.emailMakesSuperAdmin(sess, name, *in.Email); held {
			s.recordUser(r, sess, audit.ActionUserUpdate, name, "the new email is in the deployment's admin list, which would make the user a SuperAdmin without another SuperAdmin's approval", audit.OutcomeDenied)
			fail(w, http.StatusConflict, "That email is in the deployment's admin list, so it would make "+name+" a SuperAdmin, which waits for another SuperAdmin's approval. Make them a SuperAdmin on their roles first (it waits for approval), or give another email.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	_, end, err := s.accounts.Update(ctx, name, Change{Name: in.Name, Email: in.Email, Password: in.Password, Disabled: in.Disabled})
	if err != nil {
		s.recordUser(r, sess, audit.ActionUserUpdate, name, err.Error(), audit.OutcomeFailed)
		refuseChange(w, err)
		return
	}
	var what []string
	if in.Password != nil {
		what = append(what, "password changed")
	}
	if in.Disabled != nil {
		what = append(what, map[bool]string{true: "disabled", false: "enabled"}[*in.Disabled])
	}
	if in.Name != nil || in.Email != nil {
		what = append(what, "details changed")
	}
	if alone {
		what = append(what, "made a SuperAdmin at once by the admin list: the only SuperAdmin, so nobody else could approve")
	}
	if end {
		what = append(what, s.endSessions(name))
	}
	s.recordUser(r, sess, audit.ActionUserUpdate, name, strings.Join(what, ", "), audit.OutcomeOK)
	writeJSON(w, http.StatusOK, s.row(name, sess))
}

// emailMakesSuperAdmin says whether a new email would make a local account
// a SuperAdmin by the deployment's admin list (ListMakesSuperAdmin).
func (s *Service) emailMakesSuperAdmin(sess Session, name, email string) (held, alone bool) {
	cur, ok := s.accounts.Find(name)
	if !ok {
		return false, false
	}
	after := cur
	after.Email = email
	return s.ListMakesSuperAdmin(sess, &cur, after)
}

// ListMakesSuperAdmin says whether a local account's name or email, as
// after has them, would make it a SuperAdmin by the deployment's admin
// list where before (nil for an account not made yet) was none: held when
// another SuperAdmin could approve, which a name or an email cannot wait
// for, so the change is refused; alone when nobody else could, so it is
// made at once, as other grants are. The groups and super roles of after
// count as before's: SuperAdminHold holds those.
func (s *Service) ListMakesSuperAdmin(sess Session, before *Account, after Account) (held, alone bool) {
	if s.cfg.TwoPerson == nil {
		return false, false
	}
	after.Username, after.Email = Login(after.Username), Login(after.Email)
	if before != nil {
		if s.accountAdmin(*before) {
			return false, false
		}
		after.Groups, after.Super = before.Groups, before.Super
	} else {
		after.Groups, after.Super = nil, nil
	}
	if !s.accountAdmin(after) {
		return false, false
	}
	if !s.OtherSuperAdmin(sess) {
		return false, true
	}
	return true, false
}

// ownPassword checks the password a SuperAdmin gives to change someone's
// password: their own, as they sign in with it, and as often as a sign-in.
func (s *Service) ownPassword(w http.ResponseWriter, r *http.Request, sess Session, password string) bool {
	if sess.Method != string(ModeLocal) {
		fail(w, http.StatusForbidden, "Sign in with a local account to change passwords.")
		return false
	}
	if !s.perAccount.allow(sess.User.Username) {
		s.recordUser(r, sess, audit.ActionUserUpdate, r.PathValue("username"), "too many attempts at the SuperAdmin’s own password", audit.OutcomeDenied)
		fail(w, http.StatusTooManyRequests, "Too many attempts. Wait a minute and try again.")
		return false
	}
	acct, ok := s.accounts.Find(sess.User.Username)
	if !ok || !CheckPassword(acct.PasswordHash, password) {
		s.recordUser(r, sess, audit.ActionUserUpdate, r.PathValue("username"), "the SuperAdmin’s own password was wrong", audit.OutcomeDenied)
		fail(w, http.StatusForbidden, "Your password is not right.")
		return false
	}
	return true
}

// endSessions signs a local user out everywhere, and says so for the audit
// record. The account's note of the ending (Accounts.SessionsEnded), made
// with the change that asks for it, ends on every replica the sessions the
// session store could not be asked to end, at their next request.
func (s *Service) endSessions(username string) string {
	n, err := s.sessions.DeleteWhere(func(x Session) bool { return x.Method == string(ModeLocal) && x.User.Username == username })
	if err != nil {
		return fmt.Sprintf("%d sessions ended on this replica; the session store could not be listed, so the others end at their next request", n)
	}
	return fmt.Sprintf("%d sessions ended", n)
}

func (s *Service) deleteUser(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.superAdmin(w, r, true)
	if !ok || !s.localOnly(w) {
		return
	}
	name := r.PathValue("username")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.accounts.Delete(ctx, name); err != nil {
		s.recordUser(r, sess, audit.ActionUserDelete, name, err.Error(), audit.OutcomeFailed)
		refuseChange(w, err)
		return
	}
	s.recordUser(r, sess, audit.ActionUserDelete, name, "memberships and super roles removed with the user; "+s.endSessions(name), audit.OutcomeOK)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) postGroups(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.superAdmin(w, r, true)
	if !ok || !s.localOnly(w) {
		return
	}
	name := r.PathValue("username")
	var in struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	cur, ok := s.accounts.Find(name)
	if !ok {
		refuseChange(w, ErrNotFound)
		return
	}
	next := slices.DeleteFunc(slices.Clone(cur.Groups), func(g string) bool { return slices.Contains(in.Remove, g) })
	for _, g := range in.Add {
		if !slices.Contains(next, g) {
			next = append(next, g)
		}
	}
	c := s.SuperAdminHold(sess, cur, cur.Super, next)
	add := slices.DeleteFunc(slices.Clone(in.Add), func(g string) bool { return !slices.Contains(c.Groups, g) })
	if _, err := s.accounts.ChangeGroups(ctx, name, add, in.Remove); err != nil {
		s.recordUser(r, sess, audit.ActionUserGroups, name, err.Error(), audit.OutcomeFailed)
		refuseChange(w, err)
		return
	}
	s.recordUser(r, sess, audit.ActionUserGroups, name, "added to: "+strings.Join(add, ", ")+"; removed from: "+strings.Join(in.Remove, ", ")+aloneText(c), audit.OutcomeOK)
	s.answerHeld(ctx, w, r, sess, name, c, http.StatusOK)
}

func (s *Service) putSuper(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.superAdmin(w, r, true)
	if !ok || !s.localOnly(w) {
		return
	}
	name := r.PathValue("username")
	var in struct {
		Roles []roles.ID `json:"roles"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	cur, ok := s.accounts.Find(name)
	if !ok {
		refuseChange(w, ErrNotFound)
		return
	}
	c := s.SuperAdminHold(sess, cur, in.Roles, cur.Groups)
	if _, err := s.accounts.SetSuper(ctx, name, c.Super); err != nil {
		s.recordUser(r, sess, audit.ActionUserSuper, name, err.Error(), audit.OutcomeFailed)
		refuseChange(w, err)
		return
	}
	names := make([]string, len(c.Super))
	for i, id := range c.Super {
		names[i] = id.Name()
	}
	s.recordUser(r, sess, audit.ActionUserSuper, name, "super roles now: "+strings.Join(names, ", ")+aloneText(c), audit.OutcomeOK)
	s.answerHeld(ctx, w, r, sess, name, c, http.StatusOK)
}

func (s *Service) deleteSessions(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.superAdmin(w, r, true)
	if !ok || !s.localOnly(w) {
		return
	}
	name := r.PathValue("username")
	if _, found := s.accounts.Find(name); !found {
		fail(w, http.StatusNotFound, "No such user.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	// Noted on the account first, so a session the store cannot be asked
	// to end is refused on every replica all the same.
	if err := s.accounts.EndSessions(ctx, name); err != nil {
		s.recordUser(r, sess, audit.ActionUserSessions, name, err.Error(), audit.OutcomeFailed)
		refuseChange(w, err)
		return
	}
	s.recordUser(r, sess, audit.ActionUserSessions, name, s.endSessions(name), audit.OutcomeOK)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) postRefresh(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.superAdmin(w, r, true); !ok {
		return
	}
	if s.people == nil {
		fail(w, http.StatusNotFound, "This console does not use a directory.")
		return
	}
	s.SyncDirectoryAsync()
	st, _ := s.people.snapshot()
	row := ldapRow{URL: st.URL, State: st.State, Message: st.Message, LastSync: ptr(st.Last), NextSync: ptr(st.Next), People: st.People, Groups: st.Groups, Errors: st.Errors, Running: true}
	writeJSON(w, http.StatusAccepted, row)
}

// SyncDirectoryAsync starts a sync in the background unless one is running
// (RB-25).
func (s *Service) SyncDirectoryAsync() {
	if s.people == nil || !s.people.begin() {
		return
	}
	go func() {
		defer s.people.end()
		s.syncDirectory(context.Background())
	}()
}

// syncDirectory reads the members of the listed groups and merges them into
// the list the Users page shows (RB-24). A failure keeps the old list.
func (s *Service) syncDirectory(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, s.syncTimeout(ctx))
	defer cancel()
	next := s.now().Add(s.cfg.SyncInterval)
	// Every group that lets a person in: the role lists, and the admin
	// and reporter groups, whose members sign in too and are not to be
	// shown as disabled.
	listed := s.cfg.Lists.Listed()
	for _, g := range append(slices.Clone(s.cfg.AdminGroups), s.cfg.ReporterGroups...) {
		if g != "" && !slices.Contains(listed, g) {
			listed = append(listed, g)
		}
	}
	members, err := s.dir.Members(ctx, listed)
	if err != nil {
		s.people.failed(err, next)
		s.log.Warn("the directory sync failed; the old list stands", "err", cleanErr(err))
		if s.audit != nil {
			s.audit.Record(audit.Event{Action: audit.ActionLDAPSync, Outcome: audit.OutcomeFailed, Detail: cleanErr(err)})
		}
		return
	}
	s.people.apply(members, len(listed), next)
	if s.audit != nil {
		s.audit.Record(audit.Event{Action: audit.ActionLDAPSync, Outcome: audit.OutcomeOK, Detail: fmt.Sprintf("%d people in %d listed groups", len(members), len(listed))})
	}
}

// RunDirectory syncs at start and then every interval, until ctx ends.
func (s *Service) RunDirectory(ctx context.Context) {
	if s.people == nil {
		return
	}
	s.SyncDirectoryAsync()
	t := time.NewTicker(s.cfg.SyncInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.SyncDirectoryAsync()
		}
	}
}
