-- The history of alerts (MX-35, decision 19 of docs/observability.md): one row for each
-- alert raised, from when it began to when it ended, so that the console can show what was
-- active at a past moment. The recorder on the replica that reads the clusters writes a row
-- when an alert appears, and completes it when the alert clears; rows older than the
-- option observability.history_days are swept.
--
-- The cluster is kept by its id, as every domain but Platform and Inventory keeps it, so
-- the history outlives a removed connection. The object is kept by its kind, namespace,
-- name and UID: it may be gone while its alerts are still history.
--
-- A firing of a signature (M2) will be a row too, of its own kind, with what it adds in a
-- table keyed by alert_history_id. The unique index below holds for the kinds kept now
-- (one open alert per object); a kind of later keeps its own rule.
--
-- The step only adds a table, which no release before reads: a replica of 0.14 still
-- running during the rolling update is not affected.

CREATE TABLE alert_history (
    alert_history_id uuid PRIMARY KEY,
    cluster_id text NOT NULL,
    alert_kind text NOT NULL,
    object_kind text NOT NULL,
    object_namespace text NOT NULL DEFAULT '',
    object_name text NOT NULL,
    object_uid text NOT NULL DEFAULT '',
    severity text NOT NULL,
    reason text NOT NULL DEFAULT '',
    message text NOT NULL DEFAULT '',
    is_from_pods boolean NOT NULL DEFAULT false,
    began_at timestamptz NOT NULL,
    ended_at timestamptz,
    seen_at timestamptz NOT NULL,
    CONSTRAINT alert_history_ends_after_it_began CHECK (ended_at IS NULL OR ended_at >= began_at)
);

-- One open alert per object, of the kinds the recorder keeps: two replicas that both look
-- for the moment the Lease changes hands record an alert once.
CREATE UNIQUE INDEX alert_history_open ON alert_history (cluster_id, alert_kind, object_namespace, object_name)
    WHERE ended_at IS NULL AND alert_kind IN ('pod', 'node', 'pvc');

-- What was active at a moment, of some clusters; and the sweep.
CREATE INDEX alert_history_cluster_began ON alert_history (cluster_id, began_at);
CREATE INDEX alert_history_began ON alert_history (began_at);
CREATE INDEX alert_history_swept ON alert_history ((coalesce(ended_at, seen_at)));
