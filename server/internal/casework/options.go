package casework

import "github.com/ucesys/221b/server/internal/options"

func caseOption(id, name, path, unit, what string, def, lo, hi int, unset any) options.Set {
	return options.Set{ID: id, Page: "Administration › AI › Cases", Link: "#/admin/ai/cases", Options: []options.Option{{
		ID: id, Name: name, Description: what, Kind: options.Int, Default: def, Bounded: true, Min: float64(lo), Max: float64(hi), Unit: unit, Path: path, Unset: unset}}}
}

// OptionGroup is Administration › AI › Cases (owner-40). The counter, the
// analyses under way and the retention's day stay in the document.
var OptionGroup = &options.Group{ID: "cases", Name: "Cases", Scope: "cases", Prefix: "settings.", State: []string{"duplicatesOfAgentCases", "analyzing", "retained"}, Sets: []options.Set{
	caseOption("cases.keep_agent_closed_days", "Keep closed agent-found cases", "keepAgentClosedDays", "days", "How long a closed agent-found case is kept before it is deleted.", DefaultSettings().KeepAgentClosedDays, 1, maxSettingDays, 0),
	caseOption("cases.look_back_days", "New case looks back", "lookBackDays", "days", "How far back New case shows cases closed as fixed or no action needed.", DefaultSettings().LookBackDays, 1, maxSettingDays, 0),
	caseOption("cases.exception_stale_days", "An exception is stale after", "exceptionStaleDays", "days", "After how many days without a match an exception is shown as stale.", DefaultSettings().ExceptionStaleDays, 1, maxSettingDays, 0),
	caseOption("cases.exceptions_per_agent", "Exceptions an agent is told", "exceptionsPerAgent", "", "How many active exceptions an agent's task lists at most.", DefaultSettings().ExceptionsPerAgent, 1, maxSettingCount, 0),
	caseOption("cases.new_cases_per_run", "New cases one run may open", "newCasesPerRun", "", "How many new cases one run opens at most.", DefaultSettings().NewCasesPerRun, 1, maxSettingCount, 0),
	caseOption("cases.critical_alert_minutes", "A case for a critical alert after", "criticalAlertMinutes", "minutes", "After how long a critical alert that no case covers opens one by itself; 0 is never.", DefaultCriticalAlertMinutes, 0, maxAlertMinutes, nil),
}}
