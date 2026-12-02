package issues

import (
	"fmt"
	"strconv"

	"github.com/ucesys/221b/server/internal/options"
)

const (
	issuesPage = "Administration › AI › Issues"
	issuesLink = "#/admin/ai/issues"
)

func issueOption(id, name, path, unit, what string, def, lo, hi int) options.Set {
	o := options.Option{ID: id, Name: name, Description: what, Kind: options.Int, Default: def, Unit: unit, Path: path}
	if hi > 0 {
		o.Bounded, o.Min, o.Max, o.Unset = true, float64(lo), float64(hi), 0
	}
	return options.Set{ID: id, Page: issuesPage, Link: issuesLink, Options: []options.Option{o}}
}

// OptionGroup is the issue service's (owner-40). The webhook stays in the
// document: its address may carry a token, and no option is a secret. So
// do the addresses saved before 0.12.1.
var OptionGroup = func() *options.Group {
	d := DefaultSettings()
	g := &options.Group{ID: "issues", Name: "Issues and the SLA", Scope: issuesScope, Prefix: "settings.",
		State: []string{"settings.webhook", "settings.reportURL", "settings.statusPage"}, Sets: []options.Set{
			{ID: "issues.company", Page: "Administration › Settings › General", Link: "#/admin/settings/general", Options: []options.Option{{
				ID: "issues.company", Name: "Company or IT name", Kind: options.Text, Default: "", MaxLen: 120, Path: "company", Description: "The name in the report page's header."}}},
			issueOption("issues.match_threshold", "Match threshold", "matchThreshold", "", "The confidence, of 100, at which a report is linked to a known issue without asking.", d.MatchThreshold, 1, 100),
			issueOption("issues.retention_days", "Keep a closed report's text", "retentionDays", "days", "How long a closed report's text is kept.", d.RetentionDays, 1, 3650),
			issueOption("issues.rate_per_hour", "Reports an hour", "ratePerHour", "", "How many reports one reporter may send in an hour.", d.RatePerHour, 1, 1000),
			issueOption("issues.reopen_days", "Reopening", "reopenDays", "days", "How long a closed report may be reopened.", d.ReopenDays, 1, 90),
			issueOption("issues.fixed_days", "Closing a fixed report", "fixedDays", "days", "After how long a fixed report is closed.", d.FixedDays, 1, 90),
			issueOption("issues.need_info_days", "Closing an unanswered question", "needInfoDays", "days", "After how long a report whose question went unanswered is closed.", d.NeedInfoDays, 1, 90),
			issueOption("issues.duplicate_hours", "Duplicate window", "duplicateHours", "hours", "Within how long alike reports on one service are taken for duplicates.", d.DuplicateHours, 1, 24*14),
			issueOption("issues.bump_p2_at", "Reports that raise to P2", "bumpP2At", "", "How many open reports on one known issue raise them all to P2; 0 is never.", d.BumpP2At, 0, 0),
			issueOption("issues.bump_p1_at", "Reports that raise to P1", "bumpP1At", "", "How many open reports on one known issue raise them all to P1; 0 is never.", d.BumpP1At, 0, 0),
		}}
	sla := options.Set{ID: "issues.sla", Name: "SLA", Page: "Administration › AI › SLA", Link: "#/admin/ai/sla"}
	for p := MinPriority; p <= MaxPriority; p++ {
		t, at := d.target(p), "targets."+strconv.Itoa(p)+"."
		sla.Options = append(sla.Options,
			options.Option{ID: fmt.Sprintf("issues.p%d_response_minutes", p), Name: fmt.Sprintf("P%d first response", p), Kind: options.Int, Default: t.ResponseMinutes, Unit: "minutes", Path: at + "responseMinutes", Description: "0 is no target."},
			options.Option{ID: fmt.Sprintf("issues.p%d_resolve_minutes", p), Name: fmt.Sprintf("P%d resolved", p), Kind: options.Int, Default: t.ResolveMinutes, Unit: "minutes", Path: at + "resolveMinutes", Description: "0 is no target."})
	}
	g.Sets = append(g.Sets, sla)
	return g
}()
