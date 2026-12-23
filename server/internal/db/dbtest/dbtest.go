// Package dbtest gives a test a PostgreSQL database of its own.
//
// The tests that need one run against the server TEST_DATABASE names, as
// host:port (make test-db starts one), and are skipped without it, so
// `go test ./...` passes on a laptop with no PostgreSQL. CI sets it.
package dbtest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// Env is the variable that names the test server.
const Env = "TEST_DATABASE"

// Config is the settings of an empty database made for this test and
// dropped when it ends. The test is skipped when no server is named.
func Config(t testing.TB) db.Config {
	t.Helper()
	return config(t, "")
}

// config makes the test's database, empty, or a copy of the template named.
func config(t testing.TB, template string) db.Config {
	t.Helper()
	cfg, dsn := server(t)
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	cfg.Name = "t_" + hex.EncodeToString(b)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connecting to the test PostgreSQL at %s: %v", os.Getenv(Env), err)
	}
	defer admin.Close(ctx)
	create := "CREATE DATABASE " + cfg.Name
	if template != "" {
		create += " TEMPLATE " + template
	}
	if _, err := admin.Exec(ctx, create); err != nil {
		t.Fatalf("making the test database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		admin, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return
		}
		defer admin.Close(ctx)
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+cfg.Name+" WITH (FORCE)")
	})
	return cfg
}

// server is the test server's settings, with no database named, and the
// address of its postgres database for making and dropping the tests' own.
func server(t testing.TB) (db.Config, string) {
	t.Helper()
	addr := os.Getenv(Env)
	if addr == "" {
		t.Skipf("no PostgreSQL to test against: set %s=host:port", Env)
	}
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("%s=%q: give host:port", Env, addr)
	}
	port, _ := strconv.Atoi(p)
	user := os.Getenv(Env + "_USER")
	if user == "" {
		user = "postgres"
	}
	cfg := db.Config{Host: host, Port: port, User: user, SSLMode: "disable", MaxConns: 8, Poll: 200 * time.Millisecond, AppName: "221b-test"}
	dsn := fmt.Sprintf("host=%s port=%d user=%s dbname=postgres sslmode=disable", host, port, user)
	if pw := os.Getenv(Env + "_PASSWORD"); pw != "" {
		file := filepath.Join(t.TempDir(), "password")
		if err := os.WriteFile(file, []byte(pw+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.PasswordFile = file
		dsn += " password=" + pw
	}
	return cfg, dsn
}

// Open is a migrated database of this test's own, closed when it ends. It
// is a copy of a template migrated once (CREATE DATABASE … TEMPLATE), which
// takes a fraction of the time the steps take: every step applied to each
// test's database had brought the api package's tests in the database
// mode to the 30 minutes they are given (December 16, 2026). Migrate still
// runs on the copy, and finds every step applied with this build's file.
func Open(t testing.TB) *db.DB {
	t.Helper()
	d := OpenConfig(t, config(t, migrated(t)))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrating the test database: %v", err)
	}
	return d
}

// templateLock is the advisory lock the test processes take turns behind
// to make the template: "221B" and "tmpl" as two 32-bit halves.
const templateLock int64 = 0x32323142_746d706c

// template is the migrated template of this process, once made.
var template struct {
	sync.Mutex
	name string
}

// TemplateName is the template's name for this build's steps: their
// checksums', so another schema has another template. A template is kept
// on the test server for the next run of the same steps.
func TemplateName() (string, error) {
	steps, err := db.Migrations()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, m := range steps {
		fmt.Fprintf(h, "%d %s\n", m.ID, m.Checksum)
	}
	return "t_tpl_" + hex.EncodeToString(h.Sum(nil))[:16], nil
}

// migrated is the template, made on the test server when it is not there:
// migrated under another name, then renamed, so that no test copies one
// half made; marked a template that takes no connections, so a copy is
// never refused for a session in it.
func migrated(t testing.TB) string {
	t.Helper()
	template.Lock()
	defer template.Unlock()
	if template.name != "" {
		return template.name
	}
	name, err := TemplateName()
	if err != nil {
		t.Fatalf("the schema's steps: %v", err)
	}
	cfg, dsn := server(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connecting to the test PostgreSQL at %s: %v", os.Getenv(Env), err)
	}
	defer admin.Close(context.WithoutCancel(ctx))
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", templateLock); err != nil {
		t.Fatalf("waiting for the template's lock: %v", err)
	}
	defer func() { _, _ = admin.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", templateLock) }()
	var there bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&there); err != nil {
		t.Fatalf("looking for the template: %v", err)
	}
	if !there {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		work := "t_tplw_" + hex.EncodeToString(b)
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+work); err != nil {
			t.Fatalf("making the template: %v", err)
		}
		cfg.Name = work
		d, err := db.Open(ctx, cfg, slog.New(slog.DiscardHandler))
		if err == nil {
			_, err = d.Migrate(ctx)
			d.Close()
		}
		if err == nil {
			_, err = admin.Exec(ctx, "ALTER DATABASE "+work+" RENAME TO "+name)
		}
		if err == nil {
			_, err = admin.Exec(ctx, "ALTER DATABASE "+name+" WITH IS_TEMPLATE true ALLOW_CONNECTIONS false")
		}
		if err != nil {
			_, _ = admin.Exec(context.WithoutCancel(ctx), "DROP DATABASE IF EXISTS "+work+" WITH (FORCE)")
			t.Fatalf("migrating the template: %v", err)
		}
	}
	template.name = name
	return name
}

// OpenConfig opens cfg without migrating.
func OpenConfig(t testing.TB, cfg db.Config) *db.DB {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, err := db.Open(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("opening the test database: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}
