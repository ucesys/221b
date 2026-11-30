package casework

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// NewSettingsPG keeps Administration › AI › Cases in d, each a row of
// options (owner-40), with the counter, the analyses under way and the
// retention's day in the scope "cases".
func NewSettingsPG(d *db.DB) *db.Doc[record] {
	return &db.Doc[record]{DB: d, Key: SettingsKey, Lock: OptionGroup.Lock,
		Read: func(ctx context.Context, q db.Querier) (record, bool, error) {
			var rec record
			found, err := OptionGroup.Read(ctx, q, &rec)
			return rec, found, err
		},
		Write: func(ctx context.Context, tx pgx.Tx, _, next record) error { return OptionGroup.Write(ctx, tx, next) }}
}
