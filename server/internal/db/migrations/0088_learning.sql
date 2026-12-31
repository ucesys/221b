-- What a completed case teaches (Phase 14 M4, MX-29 to MX-31; docs/observability.md,
-- "Learning from cases").
--
-- An RCA says when the problem really began, which is not when it was noticed, and its
-- root-cause category, of twelve; a draft of one keeps both. A completed case keeps a
-- fingerprint: the metrics of its object that left their usual level before the problem
-- began and around it, each with its direction and when it began to move, in that order. A
-- new anomaly is measured the same way and keeps the past cases it resembles. A signature
-- the Troubleshooter wrote from a case says why its metric would predict the problem. The
-- weekly Capacity review keeps what it found, which Home's Coming up reads.
--
-- The step adds columns with defaults and new tables: a replica of the release before,
-- still running during the rolling update, names its columns and reads none of them.

ALTER TABLE rcas
    -- When the problem really began; none when whoever wrote it did not say.
    ADD COLUMN began_at timestamptz,
    ADD COLUMN category text NOT NULL DEFAULT '' CHECK (category IN ('', 'deployment', 'configuration', 'capacity', 'software-defect', 'node-or-hardware', 'network', 'storage', 'dependency', 'access-or-certificate', 'platform', 'operator-action', 'not-determined'));

ALTER TABLE case_drafts
    ADD COLUMN rca_began_at timestamptz,
    ADD COLUMN rca_category text NOT NULL DEFAULT '';

CREATE TABLE case_fingerprints (
    case_fingerprint_id uuid PRIMARY KEY,
    case_id uuid NOT NULL UNIQUE REFERENCES cases (case_id) ON DELETE CASCADE,
    cluster_id text NOT NULL,
    -- The object the case is about.
    object_kind text NOT NULL,
    object_namespace text NOT NULL DEFAULT '',
    object_name text NOT NULL,
    -- When the problem began, as its RCA says it, else when the case was opened; and the
    -- window its metrics were read over.
    problem_began_at timestamptz NOT NULL,
    window_from_at timestamptz NOT NULL,
    window_to_at timestamptz NOT NULL,
    measured_at timestamptz NOT NULL,
    CHECK (window_to_at > window_from_at)
);
CREATE INDEX case_fingerprints_object_kind_idx ON case_fingerprints (object_kind);
COMMENT ON TABLE case_fingerprints IS 'For a completed case: the object and the window its metrics were read over';

CREATE TABLE case_fingerprint_shifts (
    case_fingerprint_id uuid NOT NULL REFERENCES case_fingerprints (case_fingerprint_id) ON DELETE CASCADE,
    -- The order they began to move in, from 0.
    position integer NOT NULL CHECK (position >= 0),
    -- The metric, by its item of the catalogue (workload.memory-floor), and its name.
    check_name text NOT NULL,
    metric_name text NOT NULL,
    direction text NOT NULL CHECK (direction IN ('up', 'down')),
    began_at timestamptz NOT NULL,
    -- How far it moved, in spreads of what it did before, and its two levels.
    size double precision NOT NULL,
    value_before double precision NOT NULL,
    value_after double precision NOT NULL,
    PRIMARY KEY (case_fingerprint_id, position),
    UNIQUE (case_fingerprint_id, check_name)
);
COMMENT ON TABLE case_fingerprint_shifts IS 'The metrics that shifted in a completed case, which way, in the order they began';

CREATE TABLE metric_anomaly_similar_cases (
    alert_history_id uuid NOT NULL REFERENCES metric_anomalies (alert_history_id) ON DELETE CASCADE,
    case_id uuid NOT NULL REFERENCES cases (case_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    -- How alike the two are, from 0 to 1, and the metrics that moved the same way in both
    -- (workload.memory-floor), in the case's order.
    score double precision NOT NULL CHECK (score >= 0 AND score <= 1),
    shared_check_names text[] NOT NULL,
    compared_at timestamptz NOT NULL,
    PRIMARY KEY (alert_history_id, case_id)
);
CREATE INDEX metric_anomaly_similar_cases_case_id_idx ON metric_anomaly_similar_cases (case_id);
COMMENT ON TABLE metric_anomaly_similar_cases IS 'The completed cases a new anomaly or trend resembled when it was confirmed';

ALTER TABLE signatures
    -- Why the metric would predict the problem, as the agent that suggested it says; '' for
    -- a signature no agent suggested.
    ADD COLUMN suggestion_reason text NOT NULL DEFAULT '',
    ADD COLUMN suggestion_run_key text NOT NULL DEFAULT '',
    -- A SuperAdmin looked at its poor score and kept it: when, who, and how many firings
    -- were not followed by then. It is offered for review again after as many more.
    ADD COLUMN score_reviewed_at timestamptz,
    ADD COLUMN score_reviewed_by text NOT NULL DEFAULT '',
    ADD COLUMN score_reviewed_not_followed integer NOT NULL DEFAULT 0;

CREATE TABLE capacity_findings (
    capacity_finding_id uuid PRIMARY KEY,
    cluster_id text NOT NULL,
    finding_kind text NOT NULL CHECK (finding_kind IN ('trend', 'request', 'node')),
    object_kind text NOT NULL,
    object_namespace text NOT NULL DEFAULT '',
    object_name text NOT NULL,
    -- The catalogue's item for a trend (volume.space); vcpu or memory for a request or a node.
    check_name text NOT NULL,
    -- The level now (a trend), the usual use (a request, a node), and what it is held
    -- against: the limit, the request, the node's size; both in unit_name.
    value_now double precision NOT NULL,
    value_against double precision NOT NULL,
    unit_name text NOT NULL,
    -- A trend's slope an hour, toward its limit, and when it reaches it.
    slope_per_hour double precision,
    arrives_from_at timestamptz,
    arrives_to_at timestamptz,
    detail text NOT NULL,
    -- The span of history it was read from.
    window_from_at timestamptz NOT NULL,
    window_to_at timestamptz NOT NULL,
    run_key text NOT NULL DEFAULT '',
    found_at timestamptz NOT NULL,
    CHECK ((finding_kind = 'trend') = (arrives_from_at IS NOT NULL AND arrives_to_at IS NOT NULL AND slope_per_hour IS NOT NULL)),
    UNIQUE (cluster_id, finding_kind, object_kind, object_namespace, object_name, check_name)
);
COMMENT ON TABLE capacity_findings IS 'What the last Capacity review found on each cluster: limits more than a day away, requests far from use, nodes always full or empty';
