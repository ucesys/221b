package db

import (
	"context"
	"net"
	"strconv"
	"sync"
	"time"
)

// The ways of signing in with a token of the cloud's IAM in place of a
// password (DB-83).
const (
	IAMNone = "none"
	// IAMAWS signs in to RDS or Aurora PostgreSQL with an RDS IAM
	// authentication token, made from the pod's AWS identity.
	IAMAWS = "aws"
	// IAMGCP signs in to Cloud SQL with an OAuth2 access token of the
	// pod's Google identity.
	IAMGCP = "gcp"
)

// Token is a password made for a sign-in, and when the database stops
// taking it. A zero Expires is a token used once.
type Token struct {
	Value   string
	Expires time.Time
}

// TokenSource makes the password of each new connection where the
// database takes an IAM token in place of a password (DB-83). It is asked
// in BeforeConnect, so a token is made, or taken from what is kept, when
// a connection is opened and at no other time.
type TokenSource interface {
	Token(ctx context.Context) (Token, error)
}

type endpointKey struct{}

// WithEndpoint is ctx naming the address a token is made for: the one the
// connection being made dials (Host's, or ListenerHost's for the
// listener, the locks and the migrations).
func WithEndpoint(ctx context.Context, host string, port int) context.Context {
	return context.WithValue(ctx, endpointKey{}, net.JoinHostPort(host, strconv.Itoa(port)))
}

// EndpointOf is the address ctx names (WithEndpoint), as host:port; "" for
// none.
func EndpointOf(ctx context.Context) string {
	e, _ := ctx.Value(endpointKey{}).(string)
	return e
}

// TokenFunc is a function that is a TokenSource.
type TokenFunc func(ctx context.Context) (Token, error)

// Token calls f.
func (f TokenFunc) Token(ctx context.Context) (Token, error) { return f(ctx) }

// RefreshBefore is how long before it expires a kept token is made again,
// so that no sign-in is given a token that expires on its way.
const RefreshBefore = time.Minute

// Refreshing keeps the token src makes until RefreshBefore its expiry,
// and makes a new one then; a token that names no expiry is not kept. A
// failure is not kept either: the next connection asks again. One token
// is made at a time, and a caller waits for it no longer than its own
// context allows (db#15): a slow answer of the identity's server holds
// nobody past their time, and no lock is held while it is asked.
func Refreshing(src TokenSource, now func() time.Time) TokenSource {
	if now == nil {
		now = time.Now
	}
	return &refreshing{src: src, now: now}
}

type refreshing struct {
	src TokenSource
	now func() time.Time
	mu  sync.Mutex
	tok Token
	// making is the token being made, nil when none is.
	making *making
}

func (r *refreshing) Token(ctx context.Context) (Token, error) {
	r.mu.Lock()
	if r.tok.Value != "" && r.now().Add(RefreshBefore).Before(r.tok.Expires) {
		t := r.tok
		r.mu.Unlock()
		return t, nil
	}
	m := r.making
	if m == nil {
		m = &making{done: make(chan struct{})}
		r.making = m
		// Made on a context of its own, so that a caller that gives up
		// does not fail it for the others; the source bounds its time.
		go r.make(context.WithoutCancel(ctx), m)
	}
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return Token{}, ctx.Err()
	case <-m.done:
		return m.tok, m.err
	}
}

func (r *refreshing) make(ctx context.Context, m *making) {
	m.tok, m.err = r.src.Token(ctx)
	r.mu.Lock()
	r.tok = Token{}
	if m.err == nil && !m.tok.Expires.IsZero() {
		r.tok = m.tok
	}
	r.making = nil
	r.mu.Unlock()
	close(m.done)
}

// making is a token being made, for whoever waits for it.
type making struct {
	done chan struct{}
	tok  Token
	err  error
}
