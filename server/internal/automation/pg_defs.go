package automation

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// Automation's script groups and execution profiles in the database
// (Phase 13, DB-30): each group a row of script_groups, each profile a row
// of run_profiles. is_limited there says it reaches only the fleets that
// are its rows of run_profile_limits, each with its cluster (owner-56):
// with no row it reaches nothing. The store is unchanged and reaches them
// through db.Doc.
//
// run_profile_fleets was the limit before owner-56, and is what a replica
// of the release before reads and writes during a rolling update. No rows
// there is every fleet to it, so a limited profile always has one. The
// rows of before stay as they were; each that this release writes names
// no fleet to that replica (olderFleetKey): it then refuses a run that this release might allow,
// and allows none that this one refuses. What such a replica saves there
// a trigger carries to run_profile_limits; it refuses to lift a limit.
// Nothing else reads the table, and a step of a later release drops it.

// limitsKept tells that trigger that a save is this release's, which
// writes the limits itself. It lasts for the transaction, at whose end the
// trigger runs.
const limitsKept = "SELECT set_config('b221.limits_kept', 'yes', true)"

// olderFleetKey names a limit's fleet in run_profile_fleets. A fleet's id
// holds no slash, so a replica of the release before takes it for no
// cluster's fleet.
func olderFleetKey(f FleetRef) string { return f.Cluster + "/" + f.Fleet }

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// NewGroupsPG keeps the script groups in d.
func NewGroupsPG(d *db.DB) *db.Doc[[]Group] {
	return &db.Doc[[]Group]{DB: d, Key: GroupsKey,
		Read: func(ctx context.Context, q db.Querier) ([]Group, bool, error) {
			rows, err := q.Query(ctx, "SELECT name, description FROM script_groups ORDER BY position, name")
			if err != nil {
				return nil, false, err
			}
			list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Group, error) {
				var g Group
				err := row.Scan(&g.Name, &g.Desc)
				return g, err
			})
			return list, len(list) > 0, err
		},
		// The list is short and its order is the page's: a group keeps its
		// row, which scripts will point at, by its name.
		Write: func(ctx context.Context, tx pgx.Tx, old, next []Group) error {
			if sameJSON(old, next) {
				return nil
			}
			names := make([]string, 0, len(next))
			for i, g := range next {
				names = append(names, g.Name)
				tag, err := tx.Exec(ctx, "UPDATE script_groups SET position = $2, description = $3 WHERE name = $1", g.Name, i, g.Desc)
				if err != nil {
					return err
				}
				if tag.RowsAffected() == 0 {
					if _, err := tx.Exec(ctx, "INSERT INTO script_groups (script_group_id, position, name, description) VALUES ($1, $2, $3, $4)", db.NewID(), i, g.Name, g.Desc); err != nil {
						return err
					}
				}
			}
			// A group scripts are in stays, as it does in the store's list.
			_, err := tx.Exec(ctx, `DELETE FROM script_groups g WHERE NOT (g.name = ANY($1))
				AND NOT EXISTS (SELECT 1 FROM scripts s WHERE s.script_group_id = g.script_group_id)`, names)
			return err
		}}
}

// NewProfilesPG keeps the execution profiles in d.
func NewProfilesPG(d *db.DB) *db.Doc[[]RunProfile] {
	return &db.Doc[[]RunProfile]{DB: d, Key: ProfilesKey,
		Read: func(ctx context.Context, q db.Querier) ([]RunProfile, bool, error) {
			rows, err := q.Query(ctx, `SELECT p.run_profile_id, p.name, p.kind, p.description, p.privilege, p.namespace, p.service_account, p.is_built_in, p.is_limited,
					coalesce((SELECT array_agg(l.cluster_id ORDER BY l.cluster_id, l.fleet_key) FROM run_profile_limits l WHERE l.run_profile_id = p.run_profile_id), '{}'),
					coalesce((SELECT array_agg(l.fleet_key ORDER BY l.cluster_id, l.fleet_key) FROM run_profile_limits l WHERE l.run_profile_id = p.run_profile_id), '{}')
				FROM run_profiles p ORDER BY p.position, p.run_profile_id`)
			if err != nil {
				return nil, false, err
			}
			list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (RunProfile, error) {
				var p RunProfile
				var clusters, fleets []string
				err := row.Scan(&p.ID, &p.Name, &p.Kind, &p.Desc, &p.Privilege, &p.Namespace, &p.ServiceAccount, &p.Builtin, &p.Limited, &clusters, &fleets)
				for i, fleet := range fleets {
					p.Fleets = append(p.Fleets, FleetRef{Cluster: clusters[i], Fleet: fleet})
				}
				p.settle()
				return p, err
			})
			return list, len(list) > 0, err
		},
		Write: func(ctx context.Context, tx pgx.Tx, old, next []RunProfile) error {
			if sameJSON(old, next) {
				return nil
			}
			if _, err := tx.Exec(ctx, limitsKept); err != nil {
				return err
			}
			was := make(map[string]RunProfile, len(old))
			for _, p := range old {
				was[p.ID] = p
			}
			ids := make([]string, 0, len(next))
			for i, p := range next {
				p.settle()
				ids = append(ids, p.ID)
				if _, err := tx.Exec(ctx, `INSERT INTO run_profiles (run_profile_id, position, name, kind, description, privilege, namespace, service_account, is_built_in, is_limited)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
					ON CONFLICT (run_profile_id) DO UPDATE SET position = excluded.position, name = excluded.name, kind = excluded.kind,
						description = excluded.description, privilege = excluded.privilege, namespace = excluded.namespace,
						service_account = excluded.service_account, is_built_in = excluded.is_built_in,
						is_limited = excluded.is_limited`,
					p.ID, i, p.Name, p.Kind, p.Desc, p.Privilege, p.Namespace, p.ServiceAccount, p.Builtin, p.Limited); err != nil {
					return err
				}
				// Another profile's limit is left as it is.
				if o, ok := was[p.ID]; ok && o.Limited == p.Limited && slices.Equal(o.Fleets, p.Fleets) {
					continue
				}
				if err := writeLimit(ctx, tx, p); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, "DELETE FROM run_profiles WHERE NOT (run_profile_id = ANY($1))", ids)
			return err
		}}
}

// writeLimit replaces a profile's limit, and what a replica of the release
// before reads of it.
func writeLimit(ctx context.Context, tx pgx.Tx, p RunProfile) error {
	for _, table := range []string{"run_profile_limits", "run_profile_fleets"} {
		if _, err := tx.Exec(ctx, "DELETE FROM "+table+" WHERE run_profile_id = $1", p.ID); err != nil {
			return err
		}
	}
	for _, f := range p.Fleets {
		if _, err := tx.Exec(ctx, "INSERT INTO run_profile_limits (run_profile_id, cluster_id, fleet_key) VALUES ($1, $2, $3)", p.ID, f.Cluster, f.Fleet); err != nil {
			return err
		}
	}
	older := p.Fleets
	if p.Limited && len(older) == 0 {
		older = []FleetRef{{}}
	}
	for _, f := range older {
		if _, err := tx.Exec(ctx, "INSERT INTO run_profile_fleets (run_profile_id, fleet_key) VALUES ($1, $2)", p.ID, olderFleetKey(f)); err != nil {
			return err
		}
	}
	return nil
}
