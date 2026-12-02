package db_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"golang.org/x/oauth2"

	"github.com/ucesys/221b/server/internal/awsv4"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/db/iamauth"
)

type someIdentity struct{}

func (someIdentity) Credentials(context.Context, string) (awsv4.Credentials, error) {
	return awsv4.Credentials{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}, nil
}

// With iamAuth aws, each connection's token is signed for the address it
// dials (db#10): RDS refuses a token signed for another endpoint, and the
// direct pool (the migrations, the locks, the listener) dials listenerHost,
// the Aurora writer, while host is an RDS Proxy. Before, every token was
// signed for host, and the console never started.
func TestATokenIsSignedForTheAddressDialled(t *testing.T) {
	cfg := db.Config{Host: "proxy.example", Port: 5432, Name: "app", User: "app_221b", SSLMode: "verify-full", MaxConns: 4,
		IAMAuth: db.IAMAWS, AWSRegion: "eu-west-1", ListenerHost: "writer.example"}
	cfg.Tokens = &iamauth.AWS{Identity: someIdentity{}, Region: "eu-west-1", Endpoint: "proxy.example:5432", User: "app_221b"}
	connect := db.BeforeConnect(cfg)
	for _, host := range []string{"proxy.example", "writer.example"} {
		cc, err := pgx.ParseConfig("host=" + host + " port=5432 user=app_221b dbname=app")
		if err != nil {
			t.Fatal(err)
		}
		if err := connect(context.Background(), cc); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(cc.Password, host+":5432?Action=connect&DBUser=app_221b&") {
			t.Errorf("a connection to %s signs in with a token for %.40s…", host, cc.Password)
		}
	}
}

// Behind a pooler in transaction mode, the console prepares no statement
// under a name (db#11): pgx caches named statements per client connection,
// and the pooler runs the next one on whichever server session it has,
// which never saw it (26000, before PgBouncer 1.21). A server session that
// lost them (DEALLOCATE ALL, as a session handed to another client looks)
// is what the test makes.
func TestAPoolerInTransactionModeIsSentNoNamedStatement(t *testing.T) {
	cfg := dbtest.Config(t)
	// listenerHost given: host is a pooler in transaction mode (DB-06).
	cfg.ListenerHost = cfg.Host
	d := dbtest.OpenConfig(t, cfg)
	ctx := ctxT(t)
	conn, err := d.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	var n int
	for i := range 3 {
		if err := conn.QueryRow(ctx, "SELECT $1::integer + 1", i).Scan(&n); err != nil {
			t.Fatalf("statement %d through the pooler: %v", i, err)
		}
		if _, err := conn.Exec(ctx, "DEALLOCATE ALL"); err != nil {
			t.Fatal(err)
		}
	}
}

// A pooler's own sign-in says nothing of the database (db#14): PgBouncer
// with an auth_file, or RDS Proxy, completes it with no server behind, so
// the probe asks one question. This one answers the sign-in and nothing
// after it.
func TestAProbeAsksAQuestion(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go signInOnly(c)
		}
	}()
	addr := l.Addr().(*net.TCPAddr)
	cfg := db.Config{Host: "127.0.0.1", Port: addr.Port, Name: "app", User: "app_221b", SSLMode: "disable", MaxConns: 4}
	ctx := ctxT(t)
	answered, away, err := db.ProbeOnly(ctx, cfg)
	if answered || !away {
		t.Fatalf("a pooler with no server behind it: answered %v, away %v (%v)", answered, away, err)
	}
	// A database that answers is found answering, also through its
	// listener's own address.
	real := dbtest.Config(t)
	real.ListenerHost = real.Host
	if answered, _, err := db.ProbeOnly(ctx, real); !answered {
		t.Fatalf("a database that answers: %v", err)
	}
}

// signInOnly is a pooler with no server behind it: it signs a client in,
// then never answers.
func signInOnly(c net.Conn) {
	defer c.Close()
	be := pgproto3.NewBackend(c, c)
	for {
		m, err := be.ReceiveStartupMessage()
		if err != nil {
			return
		}
		if _, ok := m.(*pgproto3.SSLRequest); ok {
			_, _ = c.Write([]byte("N"))
			continue
		}
		break
	}
	be.Send(&pgproto3.AuthenticationOk{})
	be.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "16.4"})
	be.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 2}})
	be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if err := be.Flush(); err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	buf := make([]byte, 4096)
	for {
		if _, err := c.Read(buf); err != nil {
			return
		}
	}
}

// slowGoogle is a metadata server that takes its time.
type slowGoogle struct {
	took  time.Duration
	asked atomic.Int32
}

func (s *slowGoogle) Token() (*oauth2.Token, error) {
	s.asked.Add(1)
	time.Sleep(s.took)
	return &oauth2.Token{AccessToken: "ya29.fake-for-the-test", Expiry: time.Now().Add(time.Hour)}, nil
}

// With iamAuth gcp, a slow token refresh neither fakes an outage nor holds
// anyone past their time (db#15): the token is asked in a time of its
// own, the dial in another, and a caller waits no longer than its own
// context for a token being made. Before, the probe spent its 2 seconds
// on the token, its dial failed at once, and a database that answered
// was taken for one away, every connection closed.
func TestASlowTokenIsNoOutage(t *testing.T) {
	slow := &slowGoogle{took: 3 * time.Second}
	tokens := iamauth.GCP(slow, nil)
	ctx := ctxT(t)
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := tokens.Token(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a token asked with 200 ms: %v", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("a caller with 200 ms waited %s for a slow token", took)
	}
	cfg := dbtest.Config(t)
	cfg.IAMAuth, cfg.Tokens = db.IAMGCP, iamauth.GCP(&slowGoogle{took: 3 * time.Second}, nil)
	_, away, err := db.ProbeOnly(ctx, cfg)
	if away {
		t.Fatalf("a database that answers was found away while its token was slow: %v", err)
	}
}

// listenerHost may listen on another port than the pooler (db#12): the
// direct sessions (the migrations, the locks, the listener) dial
// listenerPort, here a relay in front of the server, while everything else
// goes to host:port. Before, the direct pool dialled listenerHost on the
// pooler's port.
func TestTheListenerHasAPortOfItsOwn(t *testing.T) {
	cfg := dbtest.Config(t)
	away, relayed := dbtest.NewAway(t, cfg)
	cfg.ListenerHost, cfg.ListenerPort = relayed.Host, relayed.Port
	d := dbtest.OpenConfig(t, cfg)
	ctx := ctxT(t)
	away.Cut()
	short, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := d.Migrate(short); err == nil {
		t.Fatal("the migration ran with the listener's address cut: it did not dial listenerPort")
	}
	away.Back()
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatalf("the migration through listenerPort: %v", err)
	}
	if err := (db.Config{Host: "h", Port: 6432, Name: "n", User: "u", SSLMode: "disable", MaxConns: 2, ListenerPort: 70000}).Validate(); err == nil {
		t.Error("a listenerPort of 70000 was taken")
	}
}
