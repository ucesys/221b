package alerthistory

import "github.com/ucesys/221b/server/internal/options"

// DaysOption is how many days the history of alerts is kept (decision 24
// of docs/observability.md): an option, read at each sweep.
const (
	DaysOption  = "observability.history_days"
	DefaultDays = 90
	MinDays     = 1
	MaxDays     = 3650
)

// OptionGroup is the history's option, in All options.
var OptionGroup = &options.Group{ID: "alert-history", Name: "History of alerts", Sets: []options.Set{{
	ID: DaysOption,
	Options: []options.Option{{
		ID: DaysOption, Name: "Days of history", Kind: options.Int, Default: DefaultDays,
		Bounded: true, Min: MinDays, Max: MaxDays, Unit: "days",
		Description: "How long the console keeps the alerts its clusters raised: a pod that fails or waits, a node with a problem, a volume claim with errors or warnings, each with when it began and when it ended. Observability › Alerts can show what was active at any moment this far back. Once a day, an alert that ended longer ago than this is deleted, and so is one still open that the console has not seen for as long (a cluster no longer connected); an alert still active is kept. A shorter time deletes the older alerts at the next daily pass, and they do not come back.",
	}},
}}}
