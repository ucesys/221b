-- The namespaces whose constant metrics are watched (Phase 14 M2, MX-36; decision 15 of
-- docs/observability.md and decision 9 of the M2 contract): for each cluster, the
-- namespaces a SuperAdmin chose under Administration › Observability › Early warnings, in
-- order, since those listed first are watched first when a cluster reaches the cap of
-- watched series. M2 keeps and shows the choice; the watch acts on it once the nightly
-- pass profiles the series (M3).
--
-- The cluster is kept by its id, as every domain but Platform and Inventory keeps it: the
-- choice outlives a removed connection.
--
-- The step only adds a table, which no release before reads: a replica of the release
-- before, still running during the rolling update, is not affected.

CREATE TABLE observability_watched_namespaces (
    cluster_id text NOT NULL,
    namespace_name text NOT NULL CHECK (namespace_name <> ''),
    -- Its place in the cluster's list, from 0: the first are watched first.
    position integer NOT NULL CHECK (position >= 0),
    added_at timestamptz NOT NULL,
    added_by text NOT NULL DEFAULT '',
    PRIMARY KEY (cluster_id, namespace_name)
);

COMMENT ON TABLE observability_watched_namespaces IS 'For each cluster, the namespaces whose constant metrics the watch, Lestrade, also watches, in order; the first are watched first';
