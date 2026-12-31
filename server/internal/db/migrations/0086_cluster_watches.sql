-- When 221B was watching each cluster (HM-19, ADR-185).
--
-- One row for each unbroken stretch in which the console looked at a cluster's alerts: the
-- recorder of alert_history looks every 30 seconds and moves seen_at on, and begins a new
-- row when more than 2 minutes have passed since its last look, because the console was
-- stopped, the connection was lost or not every kind was listed yet. A quiet day is one
-- row. alert_history says which alerts were on; without this a night in which nothing
-- looked is just like a healthy one, and Home would draw it so. A row whose seen_at is
-- older than the days the history of alerts is kept is deleted with it.

CREATE TABLE cluster_watches (
    cluster_watch_id uuid PRIMARY KEY,
    cluster_id       text NOT NULL,
    began_at         timestamptz NOT NULL,
    seen_at          timestamptz NOT NULL,
    CHECK (seen_at >= began_at)
);

CREATE INDEX cluster_watches_cluster ON cluster_watches (cluster_id, seen_at);
CREATE INDEX cluster_watches_seen ON cluster_watches (seen_at);
