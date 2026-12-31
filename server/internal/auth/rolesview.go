package auth

import (
	"context"
	"errors"
	"slices"

	"github.com/ucesys/221b/server/internal/roles"
)

// What the Roles page asks of the sign-in side (RB-41): who 221B holds the
// super roles for, how many local users a local group has, and whether a
// local user exists, so that a binding to a deleted user shows as orphaned.

// Holders counts, for each super role, the people and groups 221B holds it
// for: local accounts that are enabled, the usernames in the deployment's
// admin list, and the groups listed for the role.
func (s *Service) Holders() map[roles.ID]roles.Holders {
	out := map[roles.ID]roles.Holders{}
	for _, id := range []roles.ID{roles.SuperAdmin, roles.SuperViewer} {
		h := roles.Holders{Groups: len(s.cfg.Lists[id])}
		if id == roles.SuperAdmin {
			h.Groups += len(s.cfg.AdminGroups)
			h.Users += len(s.cfg.Admins)
		}
		if s.accounts != nil {
			for _, a := range s.accounts.List() {
				if !a.Disabled && slices.Contains(a.Super, id) {
					h.Users++
				}
			}
		}
		out[id] = h
	}
	return out
}

// Members counts the local users in a local group.
func (s *Service) Members(group string) int {
	if s.accounts == nil {
		return 0
	}
	return s.accounts.Members(group)
}

// UserExists says whether a local user of that name exists: by its user
// name exactly, as a session finds its account (live), never by email as
// a sign-in does. A binding of a user name that is only some account's
// email binds nobody who signs in, and the Roles page flags it orphaned.
func (s *Service) UserExists(username string) bool {
	if s.accounts == nil {
		return false
	}
	_, ok := s.accounts.byName(username)
	return ok
}

// LocalSuperAdmin says whether a local account may still act as a
// SuperAdmin: it exists, is enabled, and is one by its roles, its groups
// or the admin list as they stand now. The account is found by its user
// name exactly, the one its session gave (live), never by email or a
// lowercased or trimmed name as a sign-in finds it: a run request asked
// under a name that is only a SuperAdmin's email is not that SuperAdmin's.
func (s *Service) LocalSuperAdmin(username string) bool {
	if s == nil || s.accounts == nil {
		return false
	}
	a, ok := s.accounts.byName(username)
	return ok && !a.Disabled && s.accountAdmin(a)
}

// DirectorySuperAdmin says whether a directory person may still act as a
// SuperAdmin, and who they are now, their groups and what the clusters
// call them with them. They are read from the directory again by ref, as
// their sign-in found them, and must still have the user name they had: a
// ref given to someone else since is not them. An error is a directory
// that did not say.
func (s *Service) DirectorySuperAdmin(ctx context.Context, username, ref string) (User, bool, error) {
	if s == nil || s.dir == nil || username == "" || ref == "" || !s.signsIn(string(ModeLDAP)) {
		return User{}, false, nil
	}
	p, err := s.dir.Person(ctx, ref)
	if errors.Is(err, ErrNoPerson) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	// A directory that gives no user name had the typed one taken at the
	// sign-in.
	if p.Username != "" && p.Username != username {
		return User{}, false, nil
	}
	u := User{Subject: "ldap:" + username, Username: username, Email: p.Email, Name: p.Name, Groups: p.Groups}
	g := s.grant(roles.LDAP, u, nil)
	u.KubeName, u.KubeGroups = g.KubeName, g.KubeGroups
	return u, g.Admin(), nil
}
