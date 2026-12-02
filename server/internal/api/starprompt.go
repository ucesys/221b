package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/kv"
)

// --- Star 221B on GitHub (CU-21; 0.13.2, a banner since 0.14.0) ---
//
// A banner under the top bar asks every SuperAdmin to star 221B on GitHub
// (the owner, November 27, 2026): a link to the repository, a checkbox
// Never show again and Close. A SuperViewer or anyone else is never asked,
// nor anyone with sign-in off: there is no person to remember a choice
// for. Closed without the box, the banner shows again at the person's next
// sign-in: the page keeps that it was closed under a key of the session,
// which the server gives as a hash of the session's ID. Closed with it,
// the person said never: the server keeps that, and when, under the
// person's stable identity (auth.PersonKey: the subject the sign-in gives,
// local:<username> for a local account), in StarKey, so the banner never
// shows again to that SuperAdmin, in any browser, after any sign-in;
// every other SuperAdmin is still asked. It is not a setting and is not
// audited; the server log says it at Info. The console never calls GitHub
// and keeps nothing about starring.
//
// 0.13.2 asked only the SuperAdmins who installed the console, in a
// dialog, and kept a console-wide switch in the general settings
// (settings.StarPrompt). The switch is gone from the Settings page and the
// settings API, and its stored value is ignored: it stays as it was, for a
// rollback to 0.13.2.

// StarKey keeps who said Never show again to the star banner: a scope of
// the database's settings table (star-prompt), memory without one.
const StarKey = "star-prompt.json"

// starRecord is what StarKey holds: when each person said never, by
// their auth.PersonKey.
type starRecord struct {
	Never map[string]time.Time `json:"never,omitempty"`
}

// starState is the server's: a memory store when it keeps no settings.
type starState struct {
	mu  sync.Mutex
	mem kv.Memory
	// quiet keeps the record's reads, at every sign-in of a SuperAdmin,
	// quiet while the database is away (DB-15).
	quiet db.Quiet
}

// starPrompt is what the page is told: whether to ask, and the key of the
// session under which it keeps that the banner was closed.
type starPrompt struct {
	Show    bool   `json:"show"`
	Session string `json:"session,omitempty"`
}

// starSession is the key of a session for the banner: a hash of its ID,
// never the ID.
func starSession(sess auth.Session) string {
	h := sha256.Sum256([]byte("221b-star-prompt\x00" + sess.StateID()))
	return hex.EncodeToString(h[:8])
}

func (s *Server) starKV() kv.Backend {
	if s.opts.KV != nil {
		return s.opts.KV
	}
	return &s.star.mem
}

// starAsked is the SuperAdmin signed in, whom the banner may ask; false
// with sign-in off and for anyone else.
func (s *Server) starAsked(r *http.Request) (auth.Session, bool) {
	sess, ok := auth.SessionFrom(r.Context())
	if s.opts.Auth == nil || !ok || !sess.Admin {
		return sess, false
	}
	return sess, auth.PersonKey(sess.User) != ""
}

func (s *Server) loadStar(ctx context.Context) (starRecord, string, error) {
	var rec starRecord
	b, version, err := s.starKV().LoadKey(ctx, StarKey)
	if errors.Is(err, kv.ErrNotFound) {
		return rec, version, nil
	}
	if err != nil {
		return rec, version, err
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		return starRecord{}, version, fmt.Errorf("the star banner's record cannot be read: %w", err)
	}
	return rec, version, nil
}

func (s *Server) getStarPrompt(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.starAsked(r)
	if !ok {
		writeValue(w, r, starPrompt{})
		return
	}
	rec, _, err := s.loadStar(r.Context())
	if err != nil {
		// Not asked while it cannot be read: better than asking one who
		// said never.
		s.star.quiet.Failed(s.opts.Logger, "the star banner's record not read", err)
		writeValue(w, r, starPrompt{})
		return
	}
	s.star.quiet.Worked(s.opts.Logger, "the star banner's record read again")
	if _, never := rec.Never[auth.PersonKey(sess.User)]; never {
		writeValue(w, r, starPrompt{})
		return
	}
	writeValue(w, r, starPrompt{Show: true, Session: starSession(sess)})
}

// postStarNever is the banner's Never show again: never for the person
// signed in, a SuperAdmin, and for no one else.
func (s *Server) postStarNever(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.starAsked(r)
	if !ok {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin is asked to star 221B.")
		return
	}
	key := auth.PersonKey(sess.User)
	s.star.mu.Lock()
	defer s.star.mu.Unlock()
	for try := 0; ; try++ {
		rec, version, err := s.loadStar(r.Context())
		if err == nil {
			if _, never := rec.Never[key]; never {
				break
			}
			if rec.Never == nil {
				rec.Never = map[string]time.Time{}
			}
			rec.Never[key] = s.opts.Now().UTC()
			b, _ := json.Marshal(rec)
			_, err = s.starKV().SaveKey(r.Context(), StarKey, b, version)
			if errors.Is(err, kv.ErrConflict) && try < 4 {
				continue
			}
		}
		if err != nil {
			s.opts.Logger.Warn("the star banner's Never show again not saved", "user", sess.User.Username, "err", err)
			code := http.StatusInternalServerError
			if db.IsUnavailable(err) {
				code = http.StatusServiceUnavailable
			}
			jsonError(w, code, "Never show again was not saved: "+err.Error())
			return
		}
		s.opts.Logger.Info("a SuperAdmin chose never to be asked to star 221B again", "user", sess.User.Username)
		break
	}
	writeValue(w, r, starPrompt{})
}

// --- end of Star 221B on GitHub.
