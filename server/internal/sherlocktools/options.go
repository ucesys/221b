package sherlocktools

import "github.com/ucesys/221b/server/internal/options"

// HideHelmOption hides from Sherlock and the agents the settings that
// people see in Helm values and notes, and that were masked for everyone
// before (kube.ShowValues; owner-52). On, and while it cannot be read,
// they are hidden.
const HideHelmOption = "sherlock.hide_helm_settings"

// HideAppMetricsOption keeps the metric tools to the catalogue's metrics
// (MX-08; docs/observability.md, "What an AI provider sees"): on, Sherlock
// and the agents read only node exporter's, kube-state-metrics' and the
// kubelet's (CatalogueFamilies) and, from M2, those a live signature
// names. Off as built in (decided December 4, 2026): they read
// application metrics too, scrubbed. While it cannot be read they are
// hidden.
const HideAppMetricsOption = "sherlock.hide_app_metrics"

// OptionGroup is the options of what the tools read, in All options.
var OptionGroup = &options.Group{ID: "sherlock-reads", Name: "What Sherlock and the agents read", Sets: []options.Set{{
	ID: HideHelmOption,
	Options: []options.Option{{
		ID: HideHelmOption, Name: "Hide Helm settings from AI", Kind: options.Bool, Default: true,
		Description: "People see the sign-in settings in Helm values and release notes: what is under auth and is clearly a setting, and the name in existingSecret. On, they are hidden from Sherlock and every agent. Off, agents can read them in the output of helm get values and helm status in Watson, with the rights of the person asking, and they are sent to the AI provider: the sign-in mode, the directory's address, bind DN, base DNs, search filters and attribute names, group names, the sign-in provider's address, the proxies' network ranges, and the names of existing Secrets. Passwords, tokens, keys and everything else that is masked for people stay hidden from AI either way. A change holds from the next read, also for what Watson already shows.",
	}},
}, {
	ID: HideAppMetricsOption,
	Options: []options.Option{{
		ID: HideAppMetricsOption, Name: "Hide application metrics from AI", Kind: options.Bool, Default: false,
		Description: "Sherlock and the agents read the clusters' metrics with the tools list_metrics and query_metrics, each narrowed to what the person asking may see. Off, they read every metric there, the organisation's own applications' among them, and the metrics' names, label values and help text are sent to the AI provider, with label values that look like a credential or a signed address masked. On, they read only the metrics of node exporter, kube-state-metrics and the kubelet: list_metrics lists only those, and query_metrics refuses a query that names any other metric, or names none. An anomaly on open files, which may be read from an application's own metrics, is then given to Sherlock and the agents without its figures. A change holds from the next call.",
	}},
}}}
