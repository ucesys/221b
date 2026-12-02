package auth

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/options"
)

// SyncTimeoutOption is how long one sync of the directory may take, in
// minutes (owner-39). Before it was an option it was 2: the sync asks the
// directory for each member, so a large one ran out of time and kept the
// list of before, or none.
const SyncTimeoutOption = "ldap.sync_timeout"

// How long a sync of the directory may take, in minutes.
const (
	DefaultSyncMinutes = 5
	MinSyncMinutes     = 1
	MaxSyncMinutes     = 30
)

// OptionGroup is the sign-in's options. They have no page but All options.
var OptionGroup = &options.Group{ID: "ldap", Name: "Directory (LDAP)", Sets: []options.Set{{
	ID: SyncTimeoutOption,
	Options: []options.Option{{
		ID: SyncTimeoutOption, Name: "Time limit of a directory sync", Kind: options.Int, Default: DefaultSyncMinutes,
		Bounded: true, Min: MinSyncMinutes, Max: MaxSyncMinutes, Unit: "minutes",
		Description: "With LDAP sign-in, how long one sync of the directory may take. A sync asks the directory for each member of the listed groups; one that runs out of time keeps the list of before, so raise the limit for a very large or slow directory. The next sync takes it.",
	}},
}}}

// syncTimeout is how long one sync may take now.
func (s *Service) syncTimeout(ctx context.Context) time.Duration {
	if s.cfg.SyncTimeout != nil {
		if d := s.cfg.SyncTimeout(ctx); d > 0 {
			return d
		}
	}
	return DefaultSyncMinutes * time.Minute
}
