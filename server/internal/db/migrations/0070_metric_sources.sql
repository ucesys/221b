-- Observability (Phase 14, MX-01, MX-03): each cluster's metrics source, where the
-- console reads the cluster's metrics from. 221B asks the store and keeps no sample;
-- this is how it is reached, how it was found, who confirmed it, and what its last test
-- found. One row a cluster at most: a cluster with none has no source, unless the
-- chart names one for its own cluster (metrics.source). A new table: a replica of the
-- release before neither reads nor writes it.

CREATE TABLE metric_sources (
    metric_source_id uuid PRIMARY KEY,
    cluster_id text NOT NULL UNIQUE REFERENCES clusters (cluster_id) ON DELETE CASCADE,
    -- How it is reached: proxy (the API server's service proxy, with the console's own
    -- account for the cluster), direct (an address, with a credential) or none (the
    -- cluster has no store: charts and early warnings are off for it).
    kind text NOT NULL DEFAULT '' CHECK (kind IN ('proxy', 'direct', 'none')),
    -- A proxy source's Service, its port, and where the API is under it ('' for
    -- Prometheus, /select/0/prometheus for VictoriaMetrics' vmselect).
    namespace text NOT NULL DEFAULT '',
    service text NOT NULL DEFAULT '',
    port integer NOT NULL DEFAULT 0,
    path_prefix text NOT NULL DEFAULT '',
    -- A direct source's address, its path included, and the credential of
    -- Administration › Credentials sent with each request; null for none. Never a
    -- secret: the credential's stays in the credentials' Secret.
    address text NOT NULL DEFAULT '',
    credential_id text REFERENCES credentials (credential_id) ON DELETE SET NULL,
    -- On a store several clusters share, the label that tells them apart (commonly
    -- cluster) and this cluster's value of it; both empty for a store of its own.
    cluster_label text NOT NULL DEFAULT '',
    cluster_label_value text NOT NULL DEFAULT '',
    -- How it was found: the stack detection named (operator, kube-prometheus-stack,
    -- rancher-monitoring, prometheus, victoriametrics, thanos); '' when set by hand.
    detected_stack text NOT NULL DEFAULT '',
    -- The SuperAdmin who confirmed it, and when: a source is used only once saved.
    confirmed_by text NOT NULL DEFAULT '',
    confirmed_at timestamptz,
    created_at timestamptz,
    -- Counts the row's saves: an edit is saved only over the version it read. A test
    -- does not count.
    version integer NOT NULL DEFAULT 0,
    -- The last test: when, by whom, whether every step passed, the first step that
    -- failed (service, address, access, prometheus, retention or interval) and its text,
    -- and what it found: how far back the store keeps data and how often it scrapes,
    -- in seconds (0: not found). Emptied when the source is changed to read elsewhere.
    tested_at timestamptz,
    tested_by text NOT NULL DEFAULT '',
    is_test_ok boolean NOT NULL DEFAULT false,
    test_failed_step text NOT NULL DEFAULT '',
    test_error text NOT NULL DEFAULT '',
    retention_seconds bigint NOT NULL DEFAULT 0,
    scrape_interval_seconds integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE metric_sources IS 'Each cluster''s metrics source: how the console reaches the store that keeps its metrics, how it was found, who confirmed it, and its last test; never a sample';
