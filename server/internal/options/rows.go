package options

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// Row is an option's row as it was read.
type Row struct {
	ID string
	// Value is nil where the option was set back to its default.
	Value json.RawMessage
	// Version counts the row's writes; 0 is no row.
	Version int
	By      string
	At      time.Time
}

// loadRows reads the rows of ids, locked against other writers until the
// transaction ends when lock is set. Writers lock them in one order.
func loadRows(ctx context.Context, q db.Querier, ids []string, lock bool) (map[string]Row, error) {
	sql := "SELECT option_id, value, version, updated_by, updated_at FROM options WHERE option_id = ANY($1) ORDER BY option_id"
	if lock {
		sql += " FOR UPDATE"
	}
	rows, err := q.Query(ctx, sql, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]Row{}
	var r Row
	var value []byte
	_, err = pgx.ForEachRow(rows, []any{&r.ID, &value, &r.Version, &r.By, &r.At}, func() error {
		x := r
		x.Value, x.At = nil, r.At.UTC()
		if value != nil && string(value) != "null" {
			x.Value = append(json.RawMessage(nil), value...)
		}
		out[x.ID] = x
		return nil
	})
	return out, err
}

// putRow writes an option's row over the version it was read at (0: no
// row), a nil value for the default; db.ErrConflict when another writer
// came first.
func putRow(ctx context.Context, q db.Querier, id string, value json.RawMessage, version int, by string) error {
	var v []byte
	if value != nil {
		v = value
	}
	var next int
	var err error
	if version == 0 {
		err = q.QueryRow(ctx, `INSERT INTO options (option_id, value, version, updated_by, updated_at) VALUES ($1, $2, 1, $3, now())
			ON CONFLICT (option_id) DO NOTHING RETURNING version`, id, v, by).Scan(&next)
	} else {
		err = q.QueryRow(ctx, `UPDATE options SET value = $2, version = version + 1, updated_by = $4, updated_at = now()
			WHERE option_id = $1 AND version = $3 RETURNING version`, id, v, version, by).Scan(&next)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ErrConflict
	}
	return err
}

// warned are the values this console refused and said so, by the option
// and the row's version: each is said once, not at every read.
var warned sync.Map

// value is an option's value in effect: the row's, or the default when
// there is none or this console refuses it, which is logged. set says the
// row's value is the one.
func (o Option) value(row Row) (v json.RawMessage, set bool) {
	if row.Value == nil {
		return o.DefaultValue(), false
	}
	row.Value = o.clean(row.Value)
	if err := o.Check(row.Value); err != nil {
		type seen struct {
			id      string
			version int
			at      time.Time
		}
		if _, said := warned.LoadOrStore(seen{o.ID, row.Version, row.At}, true); !said {
			slog.Default().Warn("a saved option is not one this console takes; its default is used until it is changed", "component", "options", "option", o.ID, "version", row.Version, "default", string(o.DefaultValue()), "err", err)
		}
		return o.DefaultValue(), false
	}
	return row.Value, true
}

// save writes, inside tx, the options of g that next gives another value
// than they have: over the rows as they were locked, every one or none. It
// is what every save of an option comes to, whichever page, part of the
// API or restore it is from, so what holds for every option is held here:
// a person's edit in All options is made only over the versions they saw
// (ErrChanged), only who may change an option changes it (ErrDenied), and
// no value its declaration refuses is kept (ErrInvalid). It returns the
// ids of the options it changed.
func (g *Group) save(ctx context.Context, tx pgx.Tx, rows map[string]Row, next map[string]json.RawMessage) ([]string, error) {
	edit := editOf(ctx, g)
	if edit != nil && edit.Versions != nil {
		set, _ := g.Set(edit.Set)
		for _, o := range set.Options {
			if rows[o.ID].Version != edit.Versions[o.ID] {
				return nil, errChanged(set)
			}
		}
	}
	by, person := AuthorOf(ctx)
	var changed []string
	for _, set := range g.Sets {
		for _, o := range set.Options {
			raw, ok := next[o.ID]
			if !ok {
				continue
			}
			row := rows[o.ID]
			was, kept := o.value(row)
			var value json.RawMessage
			switch {
			case edit.resets(o.ID), o.Unset != nil && same(raw, rawOf(o.Unset)):
				if row.Value == nil {
					continue
				}
			case kept && (same(row.Value, raw) || len(o.Retired) > 0 && same(was, raw)):
				// A choice that is retired is no change: it stays in the row,
				// and counts for nothing, until the option is changed.
				continue
			case !kept && same(was, raw) && (row.Value == nil || !edit.sets(o.ID)):
				// What is in effect already, with no row of its own. A saved
				// value this console refuses stays until it is changed.
				continue
			default:
				value = raw
			}
			if person && !by.SuperAdmin {
				return nil, errDenied(set)
			}
			if value != nil {
				if err := o.Check(value); err != nil {
					return nil, err
				}
				if !same(o.clean(value), value) {
					return nil, invalid("%s may not have a user or a password in it", o.Name)
				}
			}
			if err := putRow(ctx, tx, o.ID, value, row.Version, by.Label()); err != nil {
				if errors.Is(err, db.ErrConflict) && edit != nil && edit.Versions != nil {
					return nil, errChanged(set)
				}
				return nil, err
			}
			changed = append(changed, o.ID)
		}
	}
	return changed, nil
}
