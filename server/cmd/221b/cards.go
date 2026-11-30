package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/ai"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/config"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/settings"
)

// The agents' proposals as durable Watson cards (Phase 12, ADR-99 to
// ADR-102): their ConfigMap, the Secret of the notification channels'
// addresses, and what the console actions work on.

type cardsOptions struct {
	// wrap gives the keys the database keeps them under.
	wrap     func() kv.Backend
	auditLog *audit.Log
	manager  *clusters.Manager
	shared   *settings.Service
	agents   *ai.Service
	leads    func() bool
	log      *slog.Logger
}

// cardLimits are what the cards fit their records to.
func cardLimits() cards.Limits {
	return cards.Limits{StandingBytes: cards.DefaultStandingBytes, NotifyBytes: cards.DefaultNotifyBytes}
}

// openCards opens the cards: their records where o.wrap keeps them, the
// database; the channels' addresses in the Secret <release>-cases beside
// the connections.
func openCards(cfg config.Config, restCfg *rest.Config, o cardsOptions) (*cards.Store, error) {
	var backend kv.Backend
	var secrets cards.SecretStore
	if cfg.ConnectionsSecrets != "" {
		ns, prefix, _ := strings.Cut(cfg.ConnectionsSecrets, "/")
		sk, err := kube.NewSecretKey(restCfg, ns, prefix+"-cases", map[string]string{"app.kubernetes.io/name": "221b", "app.kubernetes.io/component": "cases", "app.kubernetes.io/managed-by": "221b"})
		if err != nil {
			return nil, fmt.Errorf("the notification channels' Secret: %w", err)
		}
		secrets = sk
	}
	// Everything the store keeps is kept in the database; a caller that
	// gives no wrap (a test) keeps it in memory.
	if o.wrap != nil {
		backend = o.wrap()
	} else {
		backend = &kv.Memory{}
	}
	st := cards.New(cards.Options{
		Backend: backend,
		Secrets: secrets,
		Audit:   o.auditLog,
		Logger:  o.log,
		Limits:  cardLimits(),
		Leads:   o.leads,
		Cluster: func(id string) (cards.ClusterInfo, bool) {
			sum, ok := o.manager.Summary(id)
			if !ok {
				return cards.ClusterInfo{}, false
			}
			prod := sum.Env == clusters.EnvProduction
			return cards.ClusterInfo{Name: sum.Name, Production: prod, TwoPerson: prod && o.shared.Current().WatsonOrDefault().TwoPerson}, true
		},
		ModelOf: func(agent string) string {
			if o.agents == nil {
				return ""
			}
			for _, a := range o.agents.View(context.Background()).Agents {
				if a.ID == agent {
					return a.Model
				}
			}
			return ""
		},
		AgentName: func(agent string) string {
			for _, a := range ai.Catalog {
				if a.ID == agent {
					return a.Name
				}
			}
			return agent
		},
	})
	return st, nil
}

// fleetBook is the fleets of the console's settings, for the cards.
type fleetBook struct{ shared *settings.Service }

func (f fleetBook) Fleets(cluster string) []fleets.Fleet { return f.shared.Current().Fleets[cluster] }

func (f fleetBook) SetFleets(ctx context.Context, cluster string, list []fleets.Fleet) error {
	_, err := f.shared.UpdateFleets(ctx, cluster, list)
	return err
}

// cardRoles are the chart's cases.approverRoles.
func cardRoles(cfg config.Config) []roles.ID {
	var out []roles.ID
	for _, r := range cfg.CasesApproverRoles {
		out = append(out, roles.ID(r))
	}
	return out
}

// wireCards opens the Watson cards: the changes the agents propose.
func (w *wiring) wireCards(ctx context.Context) error {
	cfg, log := w.cfg, w.log
	// Watson cards (Phase 12, ADR-99 to ADR-102): the agents'
	// proposals, durable in the database, with the console actions they
	// may carry; expired on the leader.
	cardStore, err := openCards(cfg, w.restCfg, cardsOptions{wrap: func() kv.Backend {
		// Everything the store keeps is rows (Phase 13): the standing
		// approvals and the notification channels (approval_policies,
		// notification_channels), the proposed changes (changes and the
		// tables that hang from it, DB-45) and the waiting changes'
		// conversations with Sherlock (chats, chat_messages, DB-46).
		w.inDatabase = append(w.inDatabase, "changes")
		d := w.database
		w.cardsBackend = keptIn(map[string]kv.Backend{cards.StandingKey: cards.NewStandingPG(d), cards.NotifyKey: cards.NewNotifyPG(d),
			cards.CardsKey: cards.NewCardsPG(d), cards.ChatsKey: cards.NewChatsPG(d)})
		return w.cardsBackend
	}, auditLog: w.auditLog, manager: w.manager, shared: w.shared, agents: w.aiSvc.Service, leads: w.elector.IsLeader, log: log.With("component", "cards")})
	if err != nil {
		return err
	}
	cardConsole := cards.Console{Fleets: fleetBook{w.shared}, Members: fleetMembers{manager: w.manager, hosts: w.hosts}, Audit: w.auditLog, LoginUser: func() string { return w.toolboxCfg.SSH.LoginUser }}
	if w.autoStore != nil {
		cardConsole.Params = w.autoStore
	}
	if w.autoEngine != nil && w.toolboxCfg.SSH.Enabled {
		cardConsole.Hosts = w.sshSvc
	}
	cardStore.RegisterConsole(cardConsole)
	go cardStore.Run(ctx, 30*time.Second)
	// What the jobs propose waits as cards (JB-15, WC-01).
	w.jobsW.svc.SetProposer(jobsProposer{cardsProposer{cardStore}})
	w.mycroftProposals.cards.Store(&cardsProposer{cardStore})
	registerKnowledgeJobs(ctx, w.knowledgeSvc, w.jobsW.svc)
	// The cases hear of the changes too, once they are open (casework.go).
	cardStore.OnChange(cardChanged(w.knowledgeSvc, log, nil))
	w.cardStore = cardStore
	return nil
}
