package sessions

import (
	"context"

	"github.com/ucesys/221b/server/internal/options"
)

// RefuseOption says whether a terminal whose recording fails is refused
// (check-26), rather than open or go on unrecorded (owner-29, its default).
const RefuseOption = "toolbox.refuse_unrecorded"

// OptionGroup is the sessions' options, in All options.
var OptionGroup = &options.Group{ID: "toolbox", Name: "Toolbox", Sets: []options.Set{{
	ID: RefuseOption,
	Options: []options.Option{{
		ID: RefuseOption, Name: "Refuse a terminal that cannot be recorded", Kind: options.Bool, Default: false,
		Description: "For every kind of terminal that is recorded (a pod's shell, a debug container or pod, a node's shell, SSH to a node or a host), where the chart keeps transcripts (toolbox.transcripts: pvc). Off, one whose recording fails opens or goes on unrecorded, and says so. On, it does not open when its recording cannot start, and ends when its recording stops while it is open: what was typed until that was noticed, at most some seconds, may not be recorded. Both are in the audit log with why. While the volume fails, nobody opens a terminal, an administrator neither: turn this off to open one unrecorded. A change is for the recordings that fail after it; a terminal that goes on unrecorded already is left open.",
	}},
}}}

// refuses says whether a terminal whose recording failed is refused.
func (m *Manager) refuses() bool {
	return m.opts.RefuseUnrecorded != nil && m.opts.RefuseUnrecorded(context.Background())
}
