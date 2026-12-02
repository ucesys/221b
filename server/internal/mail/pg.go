package mail

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// NewPG keeps Administration › Settings › General › Email in d: each
// option a row of options (owner-40), with the generation, the last test
// and who saved it in the scope "email".
func NewPG(d *db.DB) *db.Doc[Config] {
	return &db.Doc[Config]{DB: d, Key: ConfigKey, Lock: OptionGroup.Lock,
		Read: func(ctx context.Context, q db.Querier) (Config, bool, error) {
			var c Config
			found, err := OptionGroup.Read(ctx, q, &c)
			return c, found, err
		},
		Write: func(ctx context.Context, tx pgx.Tx, _, next Config) error { return OptionGroup.Write(ctx, tx, next) }}
}
