package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/mail"
)

// During a rolling update a replica of the release before and one of this
// release may save the same document for the first time at once
// (check-19). There is no row to lock then, so the two did not wait for
// each other: the save of this release could undo the other's, which had
// been said to be saved. Each must be kept, or refused so that it is made
// again over the other.

// document is a backend of one document, as a replica of either release
// has it.
type document interface {
	LoadKey(ctx context.Context, key string) ([]byte, string, error)
	SaveKey(ctx context.Context, key string, b []byte, version string) (string, error)
}

// firstSave has replica set one value of a document that may be missing,
// again when another writer comes first, as the services do.
func firstSave(ctx context.Context, replica document, key string, edit func(doc map[string]any)) error {
	for range 20 {
		b, version, err := replica.LoadKey(ctx, key)
		if err != nil && !errors.Is(err, kv.ErrNotFound) {
			return err
		}
		doc := map[string]any{}
		if len(b) > 0 {
			if err := json.Unmarshal(b, &doc); err != nil {
				return err
			}
		}
		edit(doc)
		out, _ := json.Marshal(doc)
		if _, err = replica.SaveKey(ctx, key, out, version); !errors.Is(err, kv.ErrConflict) {
			return err
		}
	}
	return errors.New("refused 20 times")
}

// in is the object of a document at key, made when it is not there.
func in(doc map[string]any, key string) map[string]any {
	if key == "" {
		return doc
	}
	o, ok := doc[key].(map[string]any)
	if !ok {
		o = map[string]any{}
		doc[key] = o
	}
	return o
}

// The documents the release before saved without the turn that this
// release's saves take (db.Doc), with a value for each replica to set. The
// release before kept them as scopes (db.ScopeKV), as it still does here:
// its saves have no mark, and the trigger carries them.
var firstSaves = []struct {
	scope, key, at string
	this           func(d *db.DB) document
	olds, news     string
	old, new       any
}{
	{"email", mail.ConfigKey, "", func(d *db.DB) document { return mail.NewPG(d) }, "host", "from", "mail.example.com", "console@example.com"},
	{"cases", casework.SettingsKey, "settings", func(d *db.DB) document { return casework.NewSettingsPG(d) }, "lookBackDays", "exceptionStaleDays", 90, 45},
}

// Whichever comes first, and however they meet, both values are kept.
func TestTheFirstSavesOfAnOldAndANewReplicaAreBothKept(t *testing.T) {
	d := dbtest.Open(t)
	ctx := ctxT(t)
	for _, c := range firstSaves {
		for round := range 25 {
			if _, err := d.Pool().Exec(ctx, "DELETE FROM settings WHERE scope = $1", c.scope); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Pool().Exec(ctx, "DELETE FROM options"); err != nil {
				t.Fatal(err)
			}
			old := db.NewScopeKV(d, map[string]string{c.key: c.scope})
			this := c.this(d)
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make([]error, 2)
			save := func(i int, replica document, field string, value any) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs[i] = firstSave(ctx, replica, c.key, func(doc map[string]any) { in(doc, c.at)[field] = value })
				}()
			}
			save(0, old, c.olds, c.old)
			save(1, this, c.news, c.new)
			close(start)
			wg.Wait()
			if err := errors.Join(errs...); err != nil {
				t.Fatalf("%s, round %d: %v", c.scope, round, err)
			}
			bothKept(t, d, c.scope, c.key, c.at, this, map[string]any{c.olds: c.old, c.news: c.new}, fmt.Sprintf("round %d", round))
		}
	}
}

// bothKept checks the values a document has, as this release reads it and
// as the release before does.
func bothKept(t *testing.T, d *db.DB, scope, key, at string, this document, want map[string]any, when string) {
	t.Helper()
	ctx := ctxT(t)
	for who, replica := range map[string]document{"this release": this, "the release before": db.NewScopeKV(d, map[string]string{key: scope})} {
		b, _, err := replica.LoadKey(ctx, key)
		doc := map[string]any{}
		if err != nil || json.Unmarshal(b, &doc) != nil {
			t.Fatalf("%s, %s: %s reads %s: %v", scope, when, who, b, err)
		}
		for field, value := range want {
			if got := in(doc, at)[field]; fmt.Sprint(got) != fmt.Sprint(value) {
				t.Errorf("%s, %s: %s reads %s %v, want %v, of %s", scope, when, who, field, got, value, b)
			}
		}
	}
}

// waits says whether what closes done still waits after half a second.
func waits(done <-chan struct{}) bool {
	select {
	case <-done:
		return false
	case <-time.After(500 * time.Millisecond):
		return true
	}
}

// The release before saves between the read of this release's save and its
// write. It waits, and is refused: it was made over a document that is not
// there any more.
func TestAFirstSaveUnderWayIsNotWrittenOver(t *testing.T) {
	d := dbtest.Open(t)
	ctx := ctxT(t)
	old := db.NewScopeKV(d, map[string]string{mail.ConfigKey: "email"})
	// This release's save stops once it has read the document.
	read, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	this := mail.NewPG(d)
	then := this.Read
	this.Read = func(ctx context.Context, q db.Querier) (mail.Config, bool, error) {
		x, found, err := then(ctx, q)
		once.Do(func() { close(read); <-goOn })
		return x, found, err
	}
	save := func(replica document, doc string) (<-chan struct{}, *error) {
		done, err := make(chan struct{}), new(error)
		go func() {
			defer close(done)
			_, *err = replica.SaveKey(ctx, mail.ConfigKey, []byte(doc), "0")
		}()
		return done, err
	}
	newDone, newErr := save(this, `{"from":"console@example.com"}`)
	<-read
	oldDone, oldErr := save(old, `{"host":"mail.example.com"}`)
	if !waits(oldDone) {
		t.Errorf("the save of the release before did not wait for the first save under way: %v", *oldErr)
	}
	close(goOn)
	<-newDone
	<-oldDone
	if *newErr != nil || !errors.Is(*oldErr, kv.ErrConflict) {
		t.Errorf("this release's save: %v; the release before's: %v, want it refused", *newErr, *oldErr)
	}
	want := map[string]any{"from": "console@example.com"}
	bothKept(t, d, "email", mail.ConfigKey, "", mail.NewPG(d), want, "after both")
	// Made again, over what is there, it is kept beside it.
	if err := firstSave(ctx, old, mail.ConfigKey, func(doc map[string]any) { doc["host"] = "mail.example.com" }); err != nil {
		t.Fatal(err)
	}
	want["host"] = "mail.example.com"
	bothKept(t, d, "email", mail.ConfigKey, "", mail.NewPG(d), want, "made again")
}

// The release before's first save is under way as this release saves: this
// release waits for it, and is refused, or saves over what it finds. The
// backups' settings, which the release before saves whatever they are, are
// edited over what it saved.
func TestAFirstSaveWaitsForAnOldReplicas(t *testing.T) {
	d := dbtest.Open(t)
	ctx := ctxT(t)
	under := func(scope, doc string, save func() error) error {
		t.Helper()
		tx, err := d.Pool().Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := db.SaveScope(ctx, tx, scope, []byte(doc), db.AnyVersion, "Old"); err != nil {
			t.Fatal(err)
		}
		done, saved := make(chan struct{}), error(nil)
		go func() {
			defer close(done)
			saved = save()
		}()
		if !waits(done) {
			t.Errorf("%s: this release's save did not wait for the one under way: %v", scope, saved)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		<-done
		return saved
	}
	for _, c := range firstSaves {
		doc := map[string]any{}
		in(doc, c.at)[c.olds] = c.old
		olds, _ := json.Marshal(doc)
		doc = map[string]any{}
		in(doc, c.at)[c.news] = c.new
		news, _ := json.Marshal(doc)
		if err := under(c.scope, string(olds), func() error { _, err := c.this(d).SaveKey(ctx, c.key, news, "0"); return err }); !errors.Is(err, kv.ErrConflict) {
			t.Errorf("%s: this release's save over nothing: %v, want it refused", c.scope, err)
		}
		bothKept(t, d, c.scope, c.key, c.at, c.this(d), map[string]any{c.olds: c.old}, "after both")
	}
	repo := backup.NewPGRepo(d)
	if err := under("backup", `{"enabled":false,"bucket":"prod-backups","region":"eu-west-1"}`, func() error {
		return repo.EditSettings(ctx, func(now backup.S3Settings, _ bool) (backup.S3Settings, error) {
			now.Prefix = "console/"
			return now, nil
		})
	}); err != nil {
		t.Errorf("the backups' settings: %v", err)
	}
	if now, saved, err := repo.Settings(ctx); err != nil || !saved || now.Bucket != "prod-backups" || now.Region != "eu-west-1" || now.Prefix != "console/" {
		t.Errorf("the backups' settings are %+v, saved %v: %v", now, saved, err)
	}
}

// What is locked for a first save that then saves nothing leaves nothing:
// no document, no option.
func TestALockForAFirstSaveLeavesNothing(t *testing.T) {
	d := dbtest.Open(t)
	ctx := ctxT(t)
	for range 2 {
		if err := d.Tx(ctx, func(tx pgx.Tx) error {
			for range 2 {
				if err := mail.OptionGroup.Lock(ctx, tx); err != nil {
					return err
				}
			}
			_, _, err := db.LoadScope(ctx, tx, "email")
			if !errors.Is(err, db.ErrNotFound) {
				return fmt.Errorf("the document reads as there: %w", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	var docs, rows int
	if err := d.Pool().QueryRow(ctx, "SELECT (SELECT count(*) FROM settings WHERE scope = 'email'), (SELECT count(*) FROM options)").Scan(&docs, &rows); err != nil || docs != 0 || rows != 0 {
		t.Errorf("%d documents and %d options are left: %v", docs, rows, err)
	}
	if _, found, err := mail.NewPG(d).Read(ctx, d.Pool()); err != nil || found {
		t.Errorf("something reads as saved: %v %v", found, err)
	}
}
