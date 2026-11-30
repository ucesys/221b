package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/nodessh"
)

// What a node's drawer says of its facts (owner-44): the facts kept, and
// with ?node= whether the console may read the node now, and when the job
// Node facts does.

// factsAnswer is GET …/automation/facts.
type factsAnswer struct {
	Nodes []automation.NodeFacts `json:"nodes"`
	Keys  []string               `json:"keys"`
	SSH   *factsSSH              `json:"ssh,omitempty"`
	Job   *factsJob              `json:"job,omitempty"`
}

// factsSSH is how a node stands for reading its facts.
type factsSSH struct {
	// Off says why nothing is read here from any node: SSH is off.
	Off string `json:"off,omitempty"`
	// Host is a host outside Kubernetes; Paired says it is paired for SSH,
	// and Why, also when it is, why nothing is read from it: not paired,
	// its host key changed, paired with another authority.
	Host   bool   `json:"host,omitempty"`
	Paired bool   `json:"paired"`
	Why    string `json:"why,omitempty"`
}

// factsJob is the job Node facts, as the drawer says it.
type factsJob struct {
	On bool `json:"on"`
	// Covers says it reads this cluster; Next is its next run, when on.
	Covers bool      `json:"covers"`
	Next   time.Time `json:"next,omitzero"`
}

// factsSSH is how the node stands; nothing is contacted.
func (s *Server) factsSSH(r *http.Request, node string) (*factsSSH, error) {
	if off := s.automationOff(); off != "" {
		return &factsSSH{Off: off}, nil
	}
	var pairing *nodessh.Pairing
	list, err := s.opts.SSH.List(r.Context(), clusterID(r))
	if err != nil {
		return nil, fmt.Errorf("the SSH pairings could not be read: %w", err)
	}
	for i := range list {
		if list[i].Node == node {
			pairing = &list[i]
		}
	}
	var host *nodessh.Host
	if s.opts.Hosts != nil {
		hosts, err := s.opts.Hosts.Hosts(r.Context(), clusterID(r))
		if err != nil {
			return nil, fmt.Errorf("the hosts could not be read: %w", err)
		}
		for i := range hosts {
			if hosts[i].Name == node {
				host = &hosts[i]
			}
		}
	}
	return &factsSSH{Host: host != nil, Paired: pairing != nil && (host == nil || host.State == nodessh.HostPaired),
		Why: nodessh.WhyNot(host, pairing, s.opts.SSH.Fingerprint())}, nil
}

// factsJob is the job Node facts; nil when it cannot be read, or this
// console has none.
func (s *Server) factsJob(r *http.Request) *factsJob {
	if s.opts.Jobs == nil {
		return nil
	}
	j, err := s.opts.Jobs.Get(r.Context(), automation.KindFacts)
	if err != nil {
		return nil
	}
	return &factsJob{On: j.On, Covers: j.Covers(clusterID(r)), Next: j.Next}
}
