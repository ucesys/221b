package settings

import (
	"github.com/ucesys/221b/server/internal/options"
)

// The options of the shared settings (owner-40): the general ones,
// Sherlock's and Watson's. What else the documents hold stays in them: the
// default provider's record (its model, address and prices), and what is
// kept of before.

const (
	generalPage = "Administration › Settings › General"
	generalLink = "#/admin/settings/general"
)

func one(page, link string, o options.Option) options.Set {
	return options.Set{ID: o.ID, Page: page, Link: link, Options: []options.Option{o}}
}

// defaultTimeFormat is what every console shows until one is chosen.
var defaultTimeFormat = TimeFormat{Date: "iso", Clock: "12h"}

// GeneralOptions are Administration › Settings › General's, and Show costs.
var GeneralOptions = &options.Group{ID: "general", Name: "General", Scope: scopeGeneral, State: []string{"starPrompt"}, Sets: []options.Set{
	one(generalPage, generalLink, options.Option{ID: "general.refresh_seconds", Name: "Refresh rate", Kind: options.Int, Default: Default.RefreshSeconds, Bounded: true, Min: MinRefresh.Seconds(), Max: MaxRefresh.Seconds(), Unit: "seconds", Path: "refreshSeconds", Unset: 0,
		Description: "How often the server reads what it does not watch, rebuilds the rows that changed and updates every open console. The default is the chart's refresh."}),
	{ID: "general.time_format", Name: "Date and time", Page: generalPage, Link: generalLink, Options: []options.Option{
		{ID: "general.date_format", Name: "Date", Kind: options.Choice, Default: defaultTimeFormat.Date, Sparse: true, Path: "timeFormat.date",
			Choices:     []options.ChoiceOf{{Value: "iso", Label: "2026-05-03"}, {Value: "us", Label: "05/03/2026"}, {Value: "eu", Label: "03/05/2026"}, {Value: "long", Label: "May 3, 2026"}},
			Description: "How dates read in every console."},
		{ID: "general.clock", Name: "Clock", Kind: options.Choice, Default: defaultTimeFormat.Clock, Sparse: true, Path: "timeFormat.clock",
			Choices:     []options.ChoiceOf{{Value: "12h", Label: "1:34pm"}, {Value: "24h", Label: "13:34"}},
			Description: "How times read in every console, each in its browser's time zone."},
	}},
	one(generalPage, generalLink, options.Option{ID: "general.pending_grace_seconds", Name: "Pending pods", Kind: options.Int, Default: int(DefaultPendingGrace.Seconds()), Bounded: true, Min: 0, Max: MaxPendingGrace.Seconds(), Unit: "seconds", Sparse: true, Path: "pendingGraceSeconds",
		Description: "How long a pod may be pending, or running but not ready, before it is an alert; 0 is at once."}),
	one(generalPage, generalLink, options.Option{ID: "general.alert_banners", Name: "Alert banners", Kind: options.Bool, Default: false, Sparse: true, Path: "alertBanners",
		Description: "Whether every tab but Alerts shows the alerts in banners at its top."}),
	one(generalPage, generalLink, options.Option{ID: "general.fleets_page", Name: "Fleets page", Kind: options.Bool, Default: true, Sparse: true, Path: "fleetsPage",
		Description: "Whether the Fleets tab shows; fleets are made and changed from the Nodes tab either way."}),
	one(generalPage, generalLink, options.Option{ID: "general.image_checks", Name: "Newer images", Kind: options.Bool, Default: true, Sparse: true, Path: "imageChecks",
		Description: "Whether the console asks the registries of the images the Helm releases run for newer ones."}),
	one("Administration › AI › Agents", "#/admin/ai/agents", options.Option{ID: "general.hide_costs", Name: "Hide costs", Kind: options.Bool, Default: false, Path: "hideCosts",
		Description: "On, no page shows a dollar amount to anyone but where budgets are set (its page's switch, Show costs, is the other way round). The budgets are kept all the same."}),
}}

// SherlockOptions are where Sherlock is on, whether it changes views, and
// the total limits of every agent.
var SherlockOptions = &options.Group{ID: "sherlock", Name: "Sherlock and the agents", Scope: scopeSherlock,
	State: []string{"model", "provider", "priceIn", "priceOut", "notes", "instructions"}, Sets: []options.Set{
		one("Administration › AI › Agents", "#/admin/ai/agents/sherlock", options.Option{ID: "sherlock.clusters", Name: "Clusters Sherlock is on", Kind: options.Items, Default: map[string]bool{}, From: "clusters", MaxLen: 1000, Path: "clusters",
			Description: "The clusters people may ask Sherlock about."}),
		one("Administration › AI › Agents", "#/admin/ai/agents/sherlock", options.Option{ID: "sherlock.view_control", Name: "Sherlock changes the view", Kind: options.Bool, Default: true, Sparse: true, Path: "viewControl",
			Description: "Whether Sherlock may change the asking person's view."}),
		{ID: "sherlock.limits", Name: "Total spending limits", Page: "Administration › AI › Limits", Link: "#/admin/ai/limits", Options: []options.Option{
			{ID: "sherlock.daily_usd", Name: "Daily limit", Kind: options.Number, Default: DefaultSherlock.DailyUSD, Bounded: true, Min: 0, Max: MaxCapUSD, Unit: "US dollars", Path: "dailyUSD",
				Description: "What every agent may spend together in a day; 0 is no limit. Not above the monthly limit."},
			{ID: "sherlock.monthly_usd", Name: "Monthly limit", Kind: options.Number, Default: DefaultSherlock.MonthlyUSD, Bounded: true, Min: 0, Max: MaxCapUSD, Unit: "US dollars", Path: "monthlyUSD",
				Description: "What every agent may spend together in a month; 0 is no limit."},
		}},
	}}

// WatsonOptions are Administration › Settings › Watson's approvals.
var WatsonOptions = &options.Group{ID: "watson", Name: "Watson", Scope: scopeWatson, Sets: []options.Set{
	one("Administration › Settings › Watson", "#/admin/settings/watson", options.Option{ID: "watson.two_person", Name: "Two-person rule", Kind: options.Bool, Default: false, Path: "twoPerson",
		Description: "Whether every change on a cluster tagged production needs a second person's approval."}),
	one("Administration › Settings › Watson", "#/admin/settings/watson", options.Option{ID: "watson.approve_all_minutes", Name: "Longest Approve all", Kind: options.Int, Default: 0, Bounded: true, Min: 0, Max: MaxApproveAll, Unit: "minutes", Path: "approveAllMinutes",
		Description: "How long a person may have every card they could approve approved as it is ready; 0 offers none."}),
	one("Administration › Settings › Watson", "#/admin/settings/watson", options.Option{ID: "watson.waiting_run_minutes", Name: "Waiting Automation runs", Kind: options.Int, Default: DefaultWaitingRunMinutes, Bounded: true, Min: MinWaitingRunMinutes, Max: MaxWaitingRunMinutes, Unit: "minutes", Path: "waitingRunMinutes", Unset: 0,
		Description: "How long an Automation run whose values wait for approval may wait before it expires."}),
}}
