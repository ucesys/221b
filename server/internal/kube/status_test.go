package kube_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/sim"
)

// status writes a Kubernetes Status answer.
func status(w http.ResponseWriter, code int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"`+reason+`","code":`+strconv.Itoa(code)+`,"message":"`+message+`"}`)
}

// A refusal keeps the API server's reason (kube#15): the YAML view says
// what RBAC said.
func TestARefusalKeepsTheAPIServersReason(t *testing.T) {
	s := sim.New(sim.Options{Nodes: 2, Pods: 4})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/namespaces/shop/pods/web":
			status(w, 403, "Forbidden", `pods \"web\" is forbidden: User \"alice\" cannot get resource \"pods\" in the namespace \"shop\"`)
			return
		}
		s.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg := &rest.Config{Host: srv.URL}
	cl, err := kube.New(cfg, kube.Options{Name: "sim", Mode: kube.ModeURL, HealthInterval: time.Hour, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	pods, _ := kube.KindOf("Pod")
	_, err = cl.ObjectYAML(context.Background(), kube.Person{}, pods, "shop", "web")
	if err == nil || !strings.Contains(err.Error(), `User "alice" cannot get resource "pods"`) {
		t.Errorf("the YAML read's error: %v", err)
	}
}
