package metrics

import (
	"context"
	"sync"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/credentials"
)

// CredentialResolver turns a credential's id into what a request carries;
// *credentials.Service implements it.
type CredentialResolver interface {
	Resolve(ctx context.Context, id, use, target string) (*credentials.Use, error)
}

// Options configure the service.
type Options struct {
	// Enabled is the chart's metrics.enabled: off, no cluster is asked for
	// metrics at all, whatever the sources say (MX-04).
	Enabled bool
	// Chart is the source the chart names for the console's own cluster
	// (metrics.source): it holds while no SuperAdmin has saved another.
	// Its Kind is "" when the chart names none.
	Chart Source
	Repo  Repo
	// Credentials resolve a direct source's credential; nil sends none.
	Credentials CredentialResolver
	Limits      Limits
	Now         func() time.Time
}

// Service is the metrics sources and the clients that ask them.
type Service struct {
	o      Options
	mu     sync.Mutex
	gates  map[string]*gate
	caches map[string]*cache
	// chartTest is the last test of the chart's source: it is set by the
	// chart, not saved, so its test is kept in this replica's memory.
	chartTest *LastTest
}

// New makes the service.
func New(o Options) *Service {
	if o.Repo == nil {
		o.Repo = NewMemoryRepo()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	o.Limits = o.Limits.withDefaults()
	if o.Chart.Kind != "" && o.Chart.Check() != nil {
		o.Chart = Source{}
	}
	return &Service{o: o, gates: map[string]*gate{}, caches: map[string]*cache{}}
}

// Enabled says whether the chart lets the console ask for metrics.
func (s *Service) Enabled() bool { return s.o.Enabled }

// Repo keeps the saved sources.
func (s *Service) Repo() Repo { return s.o.Repo }

// Limits are the limits every request is held to.
func (s *Service) Limits() Limits { return s.o.Limits }

// Where a cluster's source comes from.
const (
	FromSaved = "saved"
	FromChart = "chart"
	FromNone  = "none"
)

// ChartSource is the source the chart names for its own cluster, if any.
func (s *Service) ChartSource(cluster string) (Source, bool) {
	if s.o.Chart.Kind == "" || cluster != s.o.Chart.Cluster {
		return Source{}, false
	}
	return s.o.Chart, true
}

// Effective is the source a cluster's metrics are read from: the one a
// SuperAdmin saved, else the chart's for its own cluster, else none. A
// detected store is only proposed: it is not read until it is confirmed.
func (s *Service) Effective(ctx context.Context, cluster string) (Source, string, error) {
	saved, ok, err := s.o.Repo.Get(ctx, cluster)
	if err != nil {
		return Source{}, "", err
	}
	if ok {
		return saved, FromSaved, nil
	}
	if c, ok := s.ChartSource(cluster); ok {
		c.Test = s.chartLastTest()
		return c, FromChart, nil
	}
	return Source{Cluster: cluster, Kind: KindNone}, FromNone, nil
}

// NoteChartTest keeps the last test of the chart's source, when src is it:
// the chart's source is no saved row, so its test is kept in this
// replica's memory, and a restart forgets it.
func (s *Service) NoteChartTest(cluster string, src Source, t LastTest) bool {
	c, ok := s.ChartSource(cluster)
	if !ok || !SameReach(c, src) {
		return false
	}
	s.mu.Lock()
	s.chartTest = &t
	s.mu.Unlock()
	return true
}

func (s *Service) chartLastTest() *LastTest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chartTest == nil {
		return nil
	}
	t := *s.chartTest
	return &t
}

// Client asks a cluster's store, reached as its source says; cfg is the
// cluster's REST configuration, with the console's own account (never a
// person's). ErrDisabled with metrics off, ErrNoSource with none.
func (s *Service) Client(ctx context.Context, cluster string, cfg *rest.Config) (*Client, Source, error) {
	if !s.o.Enabled {
		return nil, Source{}, ErrDisabled
	}
	src, _, err := s.Effective(ctx, cluster)
	if err != nil {
		return nil, Source{}, err
	}
	c, err := s.ClientFor(ctx, src, cfg)
	return c, src, err
}

// ClientFor asks the store src names, within the cluster's limits; a
// source being tested before it is saved is reached the same way.
func (s *Service) ClientFor(ctx context.Context, src Source, cfg *rest.Config) (*Client, error) {
	if !s.o.Enabled {
		return nil, ErrDisabled
	}
	var t Transport
	var err error
	switch src.Kind {
	case KindProxy:
		if cfg == nil {
			return nil, errNotRunning
		}
		t, err = NewProxyTransport(cfg, src, s.o.Limits.MaxBody)
	case KindDirect:
		var use *credentials.Use
		if src.Credential != "" {
			if s.o.Credentials == nil {
				return nil, errNoCredentials
			}
			if use, err = s.o.Credentials.Resolve(ctx, src.Credential, credentials.UseHTTP, src.Address); err != nil {
				return nil, err
			}
		}
		t, err = NewDirectTransport(src, use, s.o.Limits.MaxBody)
	default:
		return nil, ErrNoSource
	}
	if err != nil {
		return nil, err
	}
	g, c := s.of(src.Cluster)
	return NewClient(t, s.o.Limits, g, c, s.o.Now), nil
}

type errText string

func (e errText) Error() string { return string(e) }

const (
	errNotRunning    = errText("the connection to this cluster is not running: see the cluster's page")
	errNoCredentials = errText("this console has no credentials to send")
)

// of is a cluster's limit on requests in flight and its cache.
func (s *Service) of(cluster string) (*gate, *cache) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.gates[cluster]
	if !ok {
		g = newGate(s.o.Limits.InFlight)
		s.gates[cluster] = g
	}
	c, ok := s.caches[cluster]
	if !ok {
		c = newCache(s.o.Limits.CacheEntries, s.o.Limits.CacheBytes)
		s.caches[cluster] = c
	}
	return g, c
}

// TestSource tests src as it would be read: env carries the cluster's
// cache and the scoper; the review and the client are made here from cfg.
func (s *Service) TestSource(ctx context.Context, src Source, cfg *rest.Config, env TestEnv) TestResult {
	if !s.o.Enabled {
		return TestResult{Steps: []Step{{Key: StepPrometheus, Tone: "err", Text: sentence(ErrDisabled.Error())}}, Summary: sentence(ErrDisabled.Error()),
			FailedStep: StepPrometheus, Error: sentence(ErrDisabled.Error())}
	}
	if env.Now == nil {
		env.Now = s.o.Now
	}
	if src.Kind == KindProxy && env.Review == nil && cfg != nil {
		env.Review = ServiceProxyReview(cfg)
	}
	if src.Kind != KindNone && env.Client == nil && env.ClientErr == nil {
		env.Client, env.ClientErr = s.ClientFor(ctx, src, cfg)
	}
	// What the store answers now: a credential or a Role removed a moment
	// ago fails the test, which the cache's answers would hide.
	if env.Client != nil {
		env.Client = env.Client.Fresh()
	}
	return Test(ctx, src, env)
}

// ServiceProxyReview asks the API server cfg names, as cfg's account,
// whether it may get services/proxy for a resource name: the one right a
// proxy source needs (a SelfSubjectAccessReview, which changes nothing).
func ServiceProxyReview(cfg *rest.Config) AccessReview {
	return func(ctx context.Context, namespace, name string) (bool, string, error) {
		cs, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			return false, "", err
		}
		rev, err := cs.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authzv1.SelfSubjectAccessReview{Spec: authzv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authzv1.ResourceAttributes{Namespace: namespace, Verb: "get", Resource: "services", Subresource: "proxy", Name: name},
		}}, metav1.CreateOptions{})
		if err != nil {
			return false, "", err
		}
		return rev.Status.Allowed, rev.Status.Reason, nil
	}
}
