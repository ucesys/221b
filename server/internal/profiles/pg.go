package profiles

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// PG is the profiles in the database: series_profile_passes,
// series_profiles and series_profile_exclusions, the Observability
// domain's. A cluster is kept by its id, with no key into the clusters, as
// the rest of the domain keeps it.
type PG struct{ d *db.DB }

// NewPG is the profiles kept in d.
func NewPG(d *db.DB) *PG { return &PG{d: d} }

var _ Store = (*PG)(nil)

const profileColumns = `p.series_profile_id, coalesce(p.series_profile_pass_id::text, ''), p.cluster_id, p.watched_for, p.catalogue_key, p.metric_name,
	p.series_query, p.object_kind, p.object_namespace, p.object_name, p.profile_kind, p.is_counter, p.constant_value, p.median_value, p.mad_value,
	p.low_value, p.high_value, p.min_value, p.max_value, p.max_hourly_increase, p.cycle_seconds, p.season_seconds, p.longest_median_gap_seconds,
	p.slope_per_hour, p.limit_value, p.limit_text, p.is_limit_below, p.history_start_at, p.history_end_at, p.sample_count, p.series_count,
	p.excluded_seconds, p.profiled_at`

func scanProfile(r pgx.CollectableRow) (stats.Profile, error) {
	var p stats.Profile
	var cycle, season, gap, excluded int
	var limit *float64
	var limitText string
	var below bool
	err := r.Scan(&p.ID, &p.PassID, &p.Object.Cluster, &p.WatchedFor, &p.CatalogueKey, &p.Metric,
		&p.Query, &p.Object.Kind, &p.Object.Namespace, &p.Object.Name, &p.Kind, &p.Counter, &p.Constant, &p.Median, &p.MAD,
		&p.Low, &p.High, &p.Min, &p.Max, &p.MaxHourlyIncrease, &cycle, &season, &gap,
		&p.SlopePerHour, &limit, &limitText, &below, &p.HistoryStart, &p.HistoryEnd, &p.Samples, &p.Series,
		&excluded, &p.ProfiledAt)
	p.Cycle, p.Season, p.LongestMedianGap = seconds(cycle), seconds(season), seconds(gap)
	p.Excluded = seconds(excluded)
	if limit != nil {
		p.Limit = &stats.Limit{Value: *limit, Text: limitText, Below: below}
	}
	p.HistoryStart, p.HistoryEnd, p.ProfiledAt = p.HistoryStart.UTC(), p.HistoryEnd.UTC(), p.ProfiledAt.UTC()
	return p, err
}

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }

func secondsOf(d time.Duration) int { return max(int(d/time.Second), 0) }

// profiles reads profiles by a condition on p, with their exclusions.
func (s *PG) profiles(ctx context.Context, q db.Querier, where string, args ...any) ([]stats.Profile, error) {
	rows, err := q.Query(ctx, `SELECT `+profileColumns+` FROM series_profiles p WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scanProfile)
	if err != nil || len(list) == 0 {
		return list, err
	}
	ids := make([]string, len(list))
	at := map[string]int{}
	for i, p := range list {
		ids[i], at[p.ID] = p.ID, i
	}
	rows, err = q.Query(ctx, `SELECT series_profile_id, excluded_from_at, excluded_to_at, reason, ref FROM series_profile_exclusions
		WHERE series_profile_id = ANY($1::uuid[]) ORDER BY series_profile_id, position`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var sp stats.Span
		if err := rows.Scan(&id, &sp.From, &sp.To, &sp.Reason, &sp.Ref); err != nil {
			return nil, err
		}
		sp.From, sp.To = sp.From.UTC(), sp.To.UTC()
		list[at[id]].Exclusions = append(list[at[id]].Exclusions, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(list, compareProfiles)
	return list, nil
}

func (s *PG) List(ctx context.Context, cluster string) ([]stats.Profile, error) {
	var out []stats.Profile
	err := s.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = s.profiles(ctx, q, `p.cluster_id = $1`, cluster)
		return err
	})
	return out, err
}

func (s *PG) Profile(ctx context.Context, cluster, catalogueKey, metric string, obj firetest.Object) (stats.Profile, bool, error) {
	var out []stats.Profile
	err := s.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = s.profiles(ctx, q, `p.cluster_id = $1 AND p.catalogue_key = $2 AND p.metric_name = $3 AND p.object_kind = $4
			AND p.object_namespace = $5 AND p.object_name = $6`, cluster, catalogueKey, metric, obj.Kind, obj.Namespace, obj.Name)
		return err
	})
	if err != nil || len(out) == 0 {
		return stats.Profile{}, false, err
	}
	return out[0], true, nil
}

func (s *PG) Of(ctx context.Context, cluster string, obj firetest.Object) ([]stats.Profile, error) {
	var out []stats.Profile
	err := s.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = s.profiles(ctx, q, `p.cluster_id = $1 AND p.object_kind = $2 AND p.object_namespace = $3 AND p.object_name = $4`,
			cluster, obj.Kind, obj.Namespace, obj.Name)
		return err
	})
	return out, err
}

const passColumns = `series_profile_pass_id, cluster_id, started_at, ended_at, state, profiled_count, removed_count, capped_count, query_count, error_text`

func scanPass(r pgx.CollectableRow) (Pass, error) {
	var p Pass
	err := r.Scan(&p.ID, &p.Cluster, &p.Started, &p.Ended, &p.State, &p.Profiled, &p.Removed, &p.Capped, &p.Queries, &p.Error)
	p.Started = p.Started.UTC()
	if p.Ended != nil {
		e := p.Ended.UTC()
		p.Ended = &e
	}
	return p, err
}

func (s *PG) Watched(ctx context.Context, cluster string) (int, *Pass, error) {
	var n int
	var last *Pass
	err := s.d.Do(ctx, func(q db.Querier) error {
		if err := q.QueryRow(ctx, `SELECT count(*) FROM series_profiles WHERE cluster_id = $1`, cluster).Scan(&n); err != nil {
			return err
		}
		rows, err := q.Query(ctx, `SELECT `+passColumns+` FROM series_profile_passes WHERE cluster_id = $1
			ORDER BY started_at DESC, series_profile_pass_id LIMIT 1`, cluster)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, scanPass)
		if err != nil {
			return err
		}
		if len(list) > 0 {
			last = &list[0]
		}
		return nil
	})
	return n, last, err
}

func (s *PG) Newest(ctx context.Context, cluster string) (time.Time, error) {
	var t *time.Time
	err := s.d.Do(ctx, func(q db.Querier) error {
		return q.QueryRow(ctx, `SELECT greatest((SELECT max(profiled_at) FROM series_profiles WHERE cluster_id = $1),
			(SELECT max(started_at) FROM series_profile_passes WHERE cluster_id = $1))`, cluster).Scan(&t)
	})
	if err != nil || t == nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func (s *PG) StartPass(ctx context.Context, p Pass) error {
	if p.ID == "" {
		return errors.New("a pass needs its id")
	}
	return s.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO series_profile_passes (series_profile_pass_id, cluster_id, started_at, state) VALUES ($1, $2, $3, 'running')`,
			p.ID, p.Cluster, p.Started.UTC())
		return err
	})
}

func (s *PG) EndPass(ctx context.Context, p Pass) error {
	ended := time.Now().UTC()
	if p.Ended != nil {
		ended = p.Ended.UTC()
	}
	return s.d.Tx(ctx, func(tx pgx.Tx) error {
		var cluster string
		err := tx.QueryRow(ctx, `UPDATE series_profile_passes SET ended_at = greatest(started_at, $2), state = $3, profiled_count = $4, removed_count = $5,
			capped_count = $6, query_count = $7, error_text = $8 WHERE series_profile_pass_id = $1 RETURNING cluster_id`,
			p.ID, ended, p.State, p.Profiled, p.Removed, p.Capped, p.Queries, p.Error).Scan(&cluster)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// A cluster's newest KeepPasses passes are kept; a profile renewed
		// by one removed keeps no pass (ON DELETE SET NULL).
		_, err = tx.Exec(ctx, `DELETE FROM series_profile_passes WHERE cluster_id = $1 AND series_profile_pass_id NOT IN (
			SELECT series_profile_pass_id FROM series_profile_passes WHERE cluster_id = $1 ORDER BY started_at DESC, series_profile_pass_id LIMIT $2)`,
			cluster, KeepPasses)
		return err
	})
}

func (s *PG) FailStale(ctx context.Context, cluster string, before, at time.Time) error {
	return s.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `UPDATE series_profile_passes SET state = 'failed', ended_at = greatest(started_at, $3), error_text = $4
			WHERE cluster_id = $1 AND state = 'running' AND started_at < $2`, cluster, before.UTC(), at.UTC(), StaleError)
		return err
	})
}

func (s *PG) Passes(ctx context.Context, cluster string, n int) ([]Pass, error) {
	var out []Pass
	err := s.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT `+passColumns+` FROM series_profile_passes WHERE cluster_id = $1 AND state IN ('done', 'partial')
			ORDER BY started_at DESC, series_profile_pass_id LIMIT $2`, cluster, n)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanPass)
		return err
	})
	return out, err
}

func nullID(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}

func (s *PG) Upsert(ctx context.Context, list []stats.Profile) error {
	if len(list) == 0 {
		return nil
	}
	return s.d.Tx(ctx, func(tx pgx.Tx) error {
		for _, p := range list {
			var limit *float64
			limitText, below := "", false
			if p.Limit != nil {
				v := p.Limit.Value
				limit, limitText, below = &v, p.Limit.Text, p.Limit.Below
			}
			id := p.ID
			if id == "" {
				id = db.NewID()
			}
			ns := p.Object.Namespace
			if p.Object.Kind == "Node" {
				ns = ""
			}
			var kept string
			if err := tx.QueryRow(ctx, `INSERT INTO series_profiles (series_profile_id, series_profile_pass_id, cluster_id, watched_for, catalogue_key,
				metric_name, series_query, object_kind, object_namespace, object_name, profile_kind, is_counter, constant_value, median_value, mad_value,
				low_value, high_value, min_value, max_value, max_hourly_increase, cycle_seconds, season_seconds, longest_median_gap_seconds,
				slope_per_hour, limit_value, limit_text, is_limit_below, history_start_at, history_end_at, sample_count, series_count,
				excluded_seconds, profiled_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27,
				$28, $29, $30, $31, $32, $33)
				ON CONFLICT (cluster_id, catalogue_key, metric_name, object_kind, object_namespace, object_name) DO UPDATE SET
				series_profile_pass_id = excluded.series_profile_pass_id, watched_for = excluded.watched_for, series_query = excluded.series_query,
				profile_kind = excluded.profile_kind, is_counter = excluded.is_counter, constant_value = excluded.constant_value,
				median_value = excluded.median_value, mad_value = excluded.mad_value, low_value = excluded.low_value, high_value = excluded.high_value,
				min_value = excluded.min_value, max_value = excluded.max_value, max_hourly_increase = excluded.max_hourly_increase,
				cycle_seconds = excluded.cycle_seconds, season_seconds = excluded.season_seconds,
				longest_median_gap_seconds = excluded.longest_median_gap_seconds, slope_per_hour = excluded.slope_per_hour,
				limit_value = excluded.limit_value, limit_text = excluded.limit_text, is_limit_below = excluded.is_limit_below,
				history_start_at = excluded.history_start_at, history_end_at = excluded.history_end_at, sample_count = excluded.sample_count,
				series_count = excluded.series_count, excluded_seconds = excluded.excluded_seconds, profiled_at = excluded.profiled_at
				RETURNING series_profile_id`,
				id, nullID(p.PassID), p.Object.Cluster, p.WatchedFor, p.CatalogueKey, p.Metric, p.Query, p.Object.Kind, ns, p.Object.Name,
				p.Kind, p.Counter, p.Constant, finite(p.Median), finite(p.MAD), finite(p.Low), finite(p.High), finite(p.Min), finite(p.Max),
				finite(p.MaxHourlyIncrease), secondsOf(p.Cycle), secondsOf(p.Season), secondsOf(p.LongestMedianGap), finite(p.SlopePerHour),
				limit, limitText, below, p.HistoryStart.UTC(), later(p.HistoryEnd, p.HistoryStart).UTC(), max(p.Samples, 0), max(p.Series, 0),
				secondsOf(p.Excluded), p.ProfiledAt.UTC()).Scan(&kept); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM series_profile_exclusions WHERE series_profile_id = $1`, kept); err != nil {
				return err
			}
			for i, sp := range p.Exclusions {
				if _, err := tx.Exec(ctx, `INSERT INTO series_profile_exclusions (series_profile_id, position, excluded_from_at, excluded_to_at, reason, ref)
					VALUES ($1, $2, $3, $4, $5, $6)`, kept, i, sp.From.UTC(), later(sp.To, sp.From).UTC(), sp.Reason, sp.Ref); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *PG) Remove(ctx context.Context, cluster string, before time.Time) (int, error) {
	var n int64
	err := s.d.Do(ctx, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `DELETE FROM series_profiles WHERE cluster_id = $1 AND profiled_at < $2`, cluster, before.UTC())
		n = tag.RowsAffected()
		return err
	})
	return int(n), err
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
