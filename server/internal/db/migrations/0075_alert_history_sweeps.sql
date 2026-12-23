-- The daily sweeps of the history of alerts (Phase 14, MX-35): when each ran, what it
-- deleted older than and how many rows, so that Administration › Observability › History
-- says when the history was last swept. Only the replica holding the sweep's lock runs it,
-- so a sweep is one row; a sweep deletes the sweeps older than what it deletes.
--
-- The step only adds a table, which no release before reads: a replica of the release
-- before, still running during the rolling update, is not affected.

CREATE TABLE alert_history_sweeps (
    alert_history_sweep_id uuid PRIMARY KEY,
    swept_at timestamptz NOT NULL,
    -- The alerts that ended, or were last seen, before it were deleted.
    swept_before timestamptz NOT NULL,
    alerts_deleted bigint NOT NULL CHECK (alerts_deleted >= 0)
);

CREATE INDEX alert_history_sweeps_swept ON alert_history_sweeps (swept_at);

COMMENT ON TABLE alert_history_sweeps IS 'Each daily sweep of the history of alerts: when it ran, what it deleted older than, and how many';
