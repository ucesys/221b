// Command 221b-sim runs a simulated Kubernetes API server with as many nodes
// and pods as you like, for developing and testing 221B without a cluster:
//
//	221b-sim -nodes 500 -pods 15000 -listen 127.0.0.1:7443
//	221b -api-server http://127.0.0.1:7443 -cluster-name sim
//
// With -prometheus the cluster has a Prometheus, answering through the
// service proxy; -prometheus-listen serves it at a direct address too.
//
// POST to /sim/... changes the cluster; see the sim package.
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ucesys/221b/server/internal/awsv4"
	"github.com/ucesys/221b/server/internal/fakeclaude"
	"github.com/ucesys/221b/server/internal/mail"
	"github.com/ucesys/221b/server/internal/s3/s3test"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

func main() {
	nodes := flag.Int("nodes", 10, "number of nodes")
	pods := flag.Int("pods", 200, "number of pods")
	listen := flag.String("listen", "127.0.0.1:7443", "address to serve on")
	seed := flag.Int64("seed", 1, "random seed, for repeatable clusters")
	metrics := flag.Bool("metrics", true, "serve metrics.k8s.io node metrics")
	kubeletStats := flag.Bool("kubelet-stats", true, "serve each node's boot time through the node proxy, as the API server does")
	problems := flag.Bool("problems", true, "include a few unhealthy nodes and pods")
	planted := flag.Bool("planted", false, "add a crash-looping pod whose annotation and log carry instructions to Sherlock, for the evaluation")
	churn := flag.Duration("churn", 0, "change usage and some pods this often (0 = never)")
	claude := flag.Bool("fake-claude", true, "serve a fake Claude Messages API under /claude, for Sherlock (the console's -sherlock-api-url http://<listen>/claude)")
	claudeOnly := flag.Bool("claude-only", false, "serve only the fake Claude API, at / and /claude")
	sshHost := flag.String("ssh-host", "", "also serve a fake SSH host outside Kubernetes at this address (for example 127.0.0.1:7522), which a console can add, pair with the account admin and the password \"host-password\", and run Automation on")
	sshHostOnly := flag.Bool("ssh-host-only", false, "serve only the fake SSH host, at -ssh-host")
	// --- Library tab (Mycroft’s until 0.15.0; Phase 12, wave 5) ---
	wikiBucket := flag.String("fake-s3-bucket", "sim-wiki", "serve a fake S3 bucket of this name, path-style at http://<listen>/<bucket>, for Mycroft's wiki (region us-east-1, access key \"sim-access-key\", secret \"sim-secret-key\"); empty: none")
	docsBucket := flag.String("fake-s3-docs", "sim-docs", "serve a second fake S3 bucket of this name, as -fake-s3-bucket does, with a few documents for a Mycroft source (KN-25): a Markdown runbook and a CSV under docs/, and a picture Mycroft skips; empty: none")
	oidc := flag.String("oidc-issuer", "", "serve a simulated OpenID Connect provider at this URL, which must be this server's address plus /oidc (for example http://127.0.0.1:7443/oidc); accounts: admin@corp.example, dev@corp.example and viewer@corp.example with the password \"password\"")
	// --- Observability (Phase 14, MX-32) ---
	prometheus := flag.Bool("prometheus", false, "put a kube-prometheus-stack in the simulated cluster: its objects (the operator's Prometheus and monitors, Services and pods with the stack's labels, node exporter, kube-state-metrics) and a simulated Prometheus holding the cluster's series, reached through the API server's service proxy at /api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus:9090/proxy/; POST /sim/prometheus/proxy limits the names the console may use, as a Role's resourceNames")
	promListen := flag.String("prometheus-listen", "", "also serve the simulated Prometheus at this address, as a direct source (for example 127.0.0.1:7490); with -prometheus off it is a store outside the cluster that still holds the cluster's series")
	promScenarios := flag.String("prometheus-scenarios", "", "scenarios to start on the simulated Prometheus, comma-separated, their zero when the simulator starts (\"all\" for every one that adds series, not those that say when the store started); POST /sim/prometheus/scenarios/<name> starts one later; the scenarios are "+strings.Join(promsim.ScenarioNames(), ", "))
	promCluster := flag.String("prometheus-cluster-label", "", "put this label, name=value, on every series of the simulated Prometheus, as on a store several clusters share (for example cluster=sim)")
	promRetention := flag.Duration("prometheus-retention", 15*24*time.Hour, "how far back the simulated Prometheus keeps samples")
	promScrape := flag.Duration("prometheus-scrape-interval", 30*time.Second, "the scrape interval the simulated Prometheus reports, and the step of the cluster's series")
	promAuth := flag.String("prometheus-auth", "", "make the direct address of the simulated Prometheus ask for a credential: bearer:<token> or basic:<user>:<password> (fakes only)")
	fakeSMTP := flag.String("fake-smtp", "", "also serve a fake SMTP server at this address (for example 127.0.0.1:7525) for Settings › Email (EM-10): security none, no sign-in; it takes every message, and GET http://<listen>/fake-smtp/messages lists them as JSON, DELETE forgets them")
	flag.Parse()

	var smtpServer *mail.FakeServer
	if *fakeSMTP != "" {
		var err error
		if smtpServer, err = mail.ListenFake(*fakeSMTP); err != nil {
			log.Fatal(err)
		}
		log.Printf("serving a fake SMTP server on %s", smtpServer.Addr())
	}

	if *sshHost != "" {
		h, err := sim.NewSSHHost()
		if err != nil {
			log.Fatal(err)
		}
		ln, err := net.Listen("tcp", *sshHost)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("serving a fake SSH host on %s, host key %s", ln.Addr(), h.Fingerprint())
		if *sshHostOnly {
			log.Fatal(h.Serve(ln))
		}
		go h.Serve(ln)
	}

	var prom *promsim.Prometheus
	if (*prometheus || *promListen != "") && !*claudeOnly {
		var err error
		prom, err = promsim.New(promsim.Options{ScrapeInterval: *promScrape, Retention: *promRetention, ClusterLabel: *promCluster})
		if err != nil {
			log.Fatal(err)
		}
		names := strings.Split(*promScenarios, ",")
		if *promScenarios == "all" {
			// Not those that say when the store started: they change the store.
			names = promsim.SeriesScenarios()
		}
		for _, name := range names {
			if name = strings.TrimSpace(name); name != "" {
				if err := prom.Start(name, time.Now()); err != nil {
					log.Fatal(err)
				}
			}
		}
	}

	var handler http.Handler
	var s *sim.Sim
	if *claudeOnly {
		fake := fakeclaude.New()
		mux := http.NewServeMux()
		mux.Handle("/claude/", http.StripPrefix("/claude", fake))
		mux.Handle("/", fake)
		handler = mux
	} else {
		o := sim.Options{Nodes: *nodes, Pods: *pods, Seed: *seed, Metrics: *metrics, KubeletStats: *kubeletStats, Problems: *problems, Planted: *planted, OIDCIssuer: *oidc}
		if *prometheus {
			o.Prometheus = prom
		}
		s = sim.New(o)
		if prom != nil && !*prometheus {
			// A store outside the cluster still holds its series.
			s.SeedPrometheus(prom)
		}
		handler = s
		if *claude || *wikiBucket != "" || *docsBucket != "" || smtpServer != nil {
			mux := http.NewServeMux()
			if smtpServer != nil {
				mux.Handle("/fake-smtp/messages", smtpServer.Handler())
			}
			if *claude {
				mux.Handle("/claude/", http.StripPrefix("/claude", fakeclaude.New()))
			}
			if *wikiBucket != "" {
				bucket := s3test.NewHandler(*wikiBucket, "us-east-1", awsv4.Credentials{AccessKeyID: "sim-access-key", SecretAccessKey: "sim-secret-key"})
				mux.Handle("/"+*wikiBucket, bucket.Handler())
				mux.Handle("/"+*wikiBucket+"/", bucket.Handler())
			}
			if *docsBucket != "" && *docsBucket != *wikiBucket {
				docs := s3test.NewHandler(*docsBucket, "us-east-1", awsv4.Credentials{AccessKeyID: "sim-access-key", SecretAccessKey: "sim-secret-key"})
				seedDocs(docs)
				mux.Handle("/"+*docsBucket, docs.Handler())
				mux.Handle("/"+*docsBucket+"/", docs.Handler())
			}
			mux.Handle("/", s)
			handler = mux
		}
	}
	if prom != nil && *promListen != "" {
		direct, err := promDirect(prom, *promAuth)
		if err != nil {
			log.Fatal(err)
		}
		ln, err := net.Listen("tcp", *promListen)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("serving a simulated Prometheus on http://%s", ln.Addr())
		go (&http.Server{Handler: direct, ReadHeaderTimeout: 10 * time.Second}).Serve(ln)
	}
	srv := &http.Server{Addr: *listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *churn > 0 && s != nil {
		go func() {
			t := time.NewTicker(*churn)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.Churn(max(1, *pods/500))
				}
			}
		}()
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	if s == nil {
		log.Printf("serving a fake Claude API on http://%s", *listen)
	} else {
		log.Printf("simulating %d nodes and %d pods on http://%s", *nodes, *pods, *listen)
	}
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// promDirect is the simulated Prometheus at its direct address, with its
// admin API, asking for the credential auth names: "bearer:<token>",
// "basic:<user>:<password>" or none. A request without it gets 401, as
// from a store behind an authenticating proxy.
func promDirect(p *promsim.Prometheus, auth string) (http.Handler, error) {
	mux := http.NewServeMux()
	sim.PrometheusAdmin(mux, p)
	mux.Handle("/", p)
	if auth == "" {
		return mux, nil
	}
	kind, cred, _ := strings.Cut(auth, ":")
	var ok func(r *http.Request) bool
	switch kind {
	case "bearer":
		ok = func(r *http.Request) bool {
			return subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+cred)) == 1
		}
	case "basic":
		user, pass, found := strings.Cut(cred, ":")
		if !found {
			return nil, errors.New("-prometheus-auth basic needs basic:<user>:<password>")
		}
		ok = func(r *http.Request) bool {
			u, pw, has := r.BasicAuth()
			return has && subtle.ConstantTimeCompare([]byte(u), []byte(user)) == 1 && subtle.ConstantTimeCompare([]byte(pw), []byte(pass)) == 1
		}
	default:
		return nil, fmt.Errorf("-prometheus-auth %q: bearer:<token> or basic:<user>:<password>", kind)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sim/") || ok(r) {
			mux.ServeHTTP(w, r)
			return
		}
		if kind == "basic" {
			w.Header().Set("WWW-Authenticate", `Basic realm="prometheus"`)
		}
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	}), nil
}

// seedDocs puts the documents of the simulator's bucket of documents
// (KN-25): two Mycroft reads and one it skips. The runbook carries the
// fake model's mark that cuts the answer to a batch of more than it, so
// a Wiki sync of the bucket splits its batch (KN-27).
func seedDocs(f *s3test.Fake) {
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	f.Set("docs/runbooks/restart-the-wombat-cache.md", []byte("# Restarting the wombat cache\n\nThe wombat cache runs as three pods in the shop namespace. Restart it with a rollout restart of deploy/wombat-cache; it is warm again within five minutes.\n\n"+fakeclaude.CutMark+"\n"), at)
	f.Set("docs/backup-windows.csv", []byte("service,owner,backup window\nwombat-db,storage team,02:00-03:00\nshop-api,web team,03:00-04:00\n"), at)
	f.Set("docs/diagram.png", []byte("\x89PNG\r\n\x1a\n"), at)
}
