-- Observability, Explain (Phase 14 M3, MX-10, MX-11, MX-16, MX-21, MX-24, MX-26, MX-28; the
-- decisions of the M3 contract): what the watch, Lestrade, learns and finds beyond M2's
-- signatures, the snapshot a case keeps of its evidence, and the lanes a job runs.
--
-- Observability: each nightly pass of the profiles on a cluster, the profile of each metric
-- watched on a workload, node or claim with the spans known to be abnormal that were left
-- out of it, the AI judge's verdict on a metric name, and what an anomaly or a trend adds
-- to its row of alert_history (of kind anomaly or trend), with the channels a trend that
-- became an error was told. 221B keeps no sample here: a profile and a finding keep a few
-- figures each, never the points. The cluster is kept by its id and a case by the id people
-- read, as the rest of the domain keeps them: Observability is of the engines' tier and
-- keys only into the foundation.
--
-- Cases: the snapshot of a case's evidence (the owner's one exception to keeping no
-- sample, decision 3 of docs/observability.md): a few charts, each a few lines of at most a
-- few hundred points, keyed to the case, so that a case still shows its charts after the
-- store has forgotten the data.
--
-- Jobs: the lanes a job of a kind that offers them runs.
--
-- alert_history.alert_kind has no check of its values: rows of kind anomaly, trend
-- and prometheus need no change to it. One anomaly or trend is open at a time for each
-- cluster, check, kind and object: the unique index below, beside M2's for pod, node and
-- pvc.
--
-- signature_versions.detector also takes the profile tests (decision 33): the check of the
-- step that made it is dropped and added again, by its name, with them.
--
-- The step only adds tables, columns with defaults, an index and wider checks. A replica of
-- M2, still running during the rolling update, names its columns, never reads these, and
-- writes only values the checks took before; a save of a job there writes the job's row
-- anew, which leaves lanes at its default, every lane.

-- Each nightly pass of the profiles on a cluster.
CREATE TABLE series_profile_passes (
    series_profile_pass_id uuid PRIMARY KEY,
    cluster_id text NOT NULL,
    started_at timestamptz NOT NULL,
    -- None while it runs.
    ended_at timestamptz,
    -- partial: some catalogue items or namespaces could not be read; failed: none could.
    state text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'done', 'partial', 'failed')),
    -- The profiles it wrote, those it removed (not renewed in three passes), the series it
    -- left out for the cap of profiles a cluster, and the queries it asked.
    profiled_count integer NOT NULL DEFAULT 0 CHECK (profiled_count >= 0),
    removed_count integer NOT NULL DEFAULT 0 CHECK (removed_count >= 0),
    capped_count integer NOT NULL DEFAULT 0 CHECK (capped_count >= 0),
    query_count integer NOT NULL DEFAULT 0 CHECK (query_count >= 0),
    -- Why it was partial or failed; '' otherwise.
    error_text text NOT NULL DEFAULT '',
    CONSTRAINT series_profile_passes_ends_after_it_began CHECK (ended_at IS NULL OR ended_at >= started_at)
);
CREATE INDEX series_profile_passes_cluster_started ON series_profile_passes (cluster_id, started_at);

-- The profile of one metric on a workload, node or claim (MX-11): the series of all its pods
-- pooled, upserted in place by each nightly pass.
CREATE TABLE series_profiles (
    series_profile_id uuid PRIMARY KEY,
    -- The pass that last renewed it; none once that pass is gone.
    series_profile_pass_id uuid REFERENCES series_profile_passes (series_profile_pass_id) ON DELETE SET NULL,
    cluster_id text NOT NULL,
    -- Why it is watched: an item of the curated catalogue, a metric a signature names, or a
    -- constant series of a watched namespace.
    watched_for text NOT NULL CHECK (watched_for IN ('catalogue', 'signature', 'namespace')),
    -- The catalogue item (workload.memory-floor); '' for the others.
    catalogue_key text NOT NULL DEFAULT '',
    metric_name text NOT NULL CHECK (metric_name <> ''),
    -- The series as the catalogue writes it, never narrowed.
    series_query text NOT NULL DEFAULT '',
    object_kind text NOT NULL CHECK (object_kind IN ('Deployment', 'StatefulSet', 'DaemonSet', 'Node', 'PersistentVolumeClaim', 'Cluster')),
    object_namespace text NOT NULL DEFAULT '',
    object_name text NOT NULL DEFAULT '',
    -- The profile (decision 6).
    profile_kind text NOT NULL CHECK (profile_kind IN ('constant', 'quiet-counter', 'seasonal', 'oscillating', 'noisy', 'trending', 'too-little-history')),
    is_counter boolean NOT NULL DEFAULT false,
    -- The value of a constant profile; none for the others.
    constant_value double precision,
    -- The usual level and spread: median, MAD (× 1.4826), p01, p99, least and greatest.
    median_value double precision NOT NULL DEFAULT 0,
    mad_value double precision NOT NULL DEFAULT 0,
    low_value double precision NOT NULL DEFAULT 0,
    high_value double precision NOT NULL DEFAULT 0,
    min_value double precision NOT NULL DEFAULT 0,
    max_value double precision NOT NULL DEFAULT 0,
    -- A counter's greatest increase in an hour.
    max_hourly_increase double precision NOT NULL DEFAULT 0,
    -- The series' own cycle and season, and the longest it went without crossing its
    -- median, in seconds (0: none).
    cycle_seconds integer NOT NULL DEFAULT 0 CHECK (cycle_seconds >= 0),
    season_seconds integer NOT NULL DEFAULT 0 CHECK (season_seconds >= 0),
    longest_median_gap_seconds integer NOT NULL DEFAULT 0 CHECK (longest_median_gap_seconds >= 0),
    slope_per_hour double precision NOT NULL DEFAULT 0,
    -- The limit it is measured against (the container's memory limit); none when none is
    -- known. is_limit_below: it falls toward the limit (free memory, free disk).
    limit_value double precision,
    limit_text text NOT NULL DEFAULT '',
    is_limit_below boolean NOT NULL DEFAULT false,
    -- What it was worked out from: the history read, its samples and series, and how much
    -- of it was left out as abnormal.
    history_start_at timestamptz NOT NULL,
    history_end_at timestamptz NOT NULL,
    sample_count integer NOT NULL DEFAULT 0 CHECK (sample_count >= 0),
    series_count integer NOT NULL DEFAULT 0 CHECK (series_count >= 0),
    excluded_seconds integer NOT NULL DEFAULT 0 CHECK (excluded_seconds >= 0),
    profiled_at timestamptz NOT NULL,
    CONSTRAINT series_profiles_history CHECK (history_end_at >= history_start_at),
    UNIQUE (cluster_id, catalogue_key, metric_name, object_kind, object_namespace, object_name)
);
CREATE INDEX series_profiles_cluster_profiled ON series_profiles (cluster_id, profiled_at);
CREATE INDEX series_profiles_pass ON series_profiles (series_profile_pass_id);

-- The spans known to be abnormal that were left out of a profile (decision 14).
CREATE TABLE series_profile_exclusions (
    series_profile_id uuid NOT NULL REFERENCES series_profiles (series_profile_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    excluded_from_at timestamptz NOT NULL,
    excluded_to_at timestamptz NOT NULL,
    reason text NOT NULL CHECK (reason IN ('early-warning', 'anomaly', 'alert', 'case', 'change')),
    -- What it was: an alert_history_id, a case as people read it (C-12) or a change's
    -- record; '' for none.
    ref text NOT NULL DEFAULT '',
    PRIMARY KEY (series_profile_id, position),
    CONSTRAINT series_profile_exclusions_span CHECK (excluded_to_at >= excluded_from_at)
);

-- The AI judge's answer for a metric name, console-wide (MX-26, decisions 22 and 23):
-- whether a break of it is a credible sign of trouble. Asked once a name.
CREATE TABLE metric_verdicts (
    metric_verdict_id uuid PRIMARY KEY,
    metric_name text NOT NULL UNIQUE CHECK (metric_name <> ''),
    -- What the store's metadata says of it: its type and help text (at most 500 bytes).
    metric_type text NOT NULL DEFAULT '',
    help_text text NOT NULL DEFAULT '' CHECK (octet_length(help_text) <= 500),
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'asked', 'credible', 'not-credible', 'failed', 'no-ai')),
    -- The cluster and the moment of its first break, and how many breaks were recorded.
    first_cluster_id text NOT NULL DEFAULT '',
    first_seen_at timestamptz NOT NULL,
    breaks_count integer NOT NULL DEFAULT 0 CHECK (breaks_count >= 0),
    -- When it was asked (counted against the day's cap) and answered; none before.
    asked_at timestamptz,
    answered_at timestamptz,
    -- The judge's why.
    reason_text text NOT NULL DEFAULT '',
    -- The Alert diagnosis run that asked it, as people read it (run-12); '' for none.
    job_run_key text NOT NULL DEFAULT '',
    -- Why it failed; '' otherwise.
    error_text text NOT NULL DEFAULT ''
);
CREATE INDEX metric_verdicts_asked ON metric_verdicts (asked_at);

-- What an anomaly or a trend adds to its row of alert_history, of kind anomaly or trend
-- (MX-10, MX-24): the check's name is the row's reason, its sentence the row's message, and
-- its severity the worst it reached. The finding's figures, never a sample.
CREATE TABLE metric_anomalies (
    alert_history_id uuid PRIMARY KEY REFERENCES alert_history (alert_history_id) ON DELETE CASCADE,
    -- The profile it left, and the verdict on its metric; none for none, or once gone.
    series_profile_id uuid REFERENCES series_profiles (series_profile_id) ON DELETE SET NULL,
    metric_verdict_id uuid REFERENCES metric_verdicts (metric_verdict_id) ON DELETE SET NULL,
    -- What was found: the check, the test, the series as the catalogue writes it, never
    -- narrowed, and the object's workload and node.
    check_name text NOT NULL,
    finding_kind text NOT NULL CHECK (finding_kind IN ('constant-break', 'rate-above-history', 'seasonal-departure', 'level-shift', 'rising-floor', 'not-coming-back', 'flat-top', 'trend-to-limit')),
    metric_name text NOT NULL DEFAULT '',
    series_query text NOT NULL DEFAULT '',
    workload_kind text NOT NULL DEFAULT '',
    workload_name text NOT NULL DEFAULT '',
    node_name text NOT NULL DEFAULT '',
    -- The kind of the profile it left, then.
    profile_kind text NOT NULL DEFAULT '',
    -- When it began, the window looked at, in words what was found and on what basis, the
    -- level then and the usual level.
    onset_at timestamptz NOT NULL,
    window_start_at timestamptz NOT NULL,
    window_end_at timestamptz NOT NULL,
    detail_text text NOT NULL DEFAULT '',
    basis_text text NOT NULL DEFAULT '',
    observed_value double precision NOT NULL DEFAULT 0,
    baseline_value double precision NOT NULL DEFAULT 0,
    -- A trend: its slope with its 90% range, the limit, and when it arrives, earliest to
    -- latest; none for none.
    slope_per_hour double precision,
    slope_low_per_hour double precision,
    slope_high_per_hour double precision,
    limit_value double precision,
    limit_text text NOT NULL DEFAULT '',
    is_limit_below boolean NOT NULL DEFAULT false,
    arrives_from_at timestamptz,
    arrives_to_at timestamptz,
    -- Its siblings: how many, how many show it, in words; 0 and '' for none.
    peers_count integer NOT NULL DEFAULT 0 CHECK (peers_count >= 0),
    peers_showing_count integer NOT NULL DEFAULT 0 CHECK (peers_showing_count >= 0),
    peers_words text NOT NULL DEFAULT '',
    -- The planned change it coincides with: its kind, record and words; '' for none.
    change_kind text NOT NULL DEFAULT '',
    change_ref text NOT NULL DEFAULT '',
    change_words text NOT NULL DEFAULT '',
    -- Confirmation (decision 18): when, by what, and how many steady looks found it.
    is_confirmed boolean NOT NULL DEFAULT false,
    confirmed_at timestamptz,
    confirmed_by text NOT NULL DEFAULT '' CHECK (confirmed_by IN ('', 'lasted', 'second-metric', 'early-warning', 'alert', 'event', 'verdict')),
    looks_count integer NOT NULL DEFAULT 0 CHECK (looks_count >= 0),
    -- The case it opened or joined (C-12; '' for none), whether it joined one open already,
    -- and when the diagnosis started (none: not started).
    case_key text NOT NULL DEFAULT '',
    is_case_joined boolean NOT NULL DEFAULT false,
    diagnosis_started_at timestamptz,
    -- Why it ended; '' while it holds.
    ended_reason text NOT NULL DEFAULT '' CHECK (ended_reason IN ('', 'returned', 'acknowledged', 'arrived')),
    CONSTRAINT metric_anomalies_window CHECK (window_end_at >= window_start_at)
);
CREATE INDEX metric_anomalies_profile ON metric_anomalies (series_profile_id);
CREATE INDEX metric_anomalies_verdict ON metric_anomalies (metric_verdict_id);

-- One open anomaly or trend for each cluster, check, kind and object: two replicas that both
-- look for the moment the Lease changes hands record it once. M2's alert_history_open covers
-- only pod, node and pvc.
CREATE UNIQUE INDEX alert_history_open_findings ON alert_history (cluster_id, alert_kind, reason, object_kind, object_namespace, object_name)
    WHERE ended_at IS NULL AND alert_kind IN ('anomaly', 'trend');

-- Each channel a trend that became an error was told, when, and how it went. The channel
-- is kept by its id: what was told outlives a channel removed since.
CREATE TABLE metric_anomaly_deliveries (
    alert_history_id uuid NOT NULL REFERENCES metric_anomalies (alert_history_id) ON DELETE CASCADE,
    notification_channel_id text NOT NULL,
    delivered_at timestamptz NOT NULL,
    error_text text NOT NULL DEFAULT '',
    PRIMARY KEY (alert_history_id, notification_channel_id)
);

-- A detector may be one of the profile tests too (decision 33), beside the three of M2 and a
-- PromQL condition (which is kept as query).
ALTER TABLE signature_versions DROP CONSTRAINT signature_versions_detector_check;
ALTER TABLE signature_versions ADD CONSTRAINT signature_versions_detector_check CHECK (detector IN ('invariant-break', 'query', 'target-not-scraped',
    'constant-break', 'rate-above-history', 'seasonal-departure', 'level-shift', 'rising-floor', 'not-coming-back', 'flat-top', 'trend-to-limit'));

-- How long a signature's condition must have held before it fires (decision 32): 0 is at
-- once, the fast lane; otherwise that many seconds, the steady lane.
ALTER TABLE signature_versions ADD COLUMN fires_after_seconds integer NOT NULL DEFAULT 0 CHECK (fires_after_seconds >= 0);

-- A chart of a case's evidence snapshot (MX-28, decisions 24 and 25).
CREATE TABLE case_evidence_charts (
    case_evidence_chart_id uuid PRIMARY KEY,
    case_id uuid NOT NULL REFERENCES cases (case_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    -- What it draws: the query as the catalogue or the finding writes it, never narrowed.
    cluster_id text NOT NULL DEFAULT '',
    title text NOT NULL DEFAULT '',
    unit text NOT NULL DEFAULT '',
    metric_name text NOT NULL DEFAULT '',
    query_text text NOT NULL DEFAULT '',
    object_kind text NOT NULL DEFAULT '',
    object_namespace text NOT NULL DEFAULT '',
    object_name text NOT NULL DEFAULT '',
    -- Its window and step.
    window_start_at timestamptz NOT NULL,
    window_end_at timestamptz NOT NULL,
    step_seconds integer NOT NULL CHECK (step_seconds > 0),
    -- Why it was taken, the alert_history row it was taken for (none for none), when and
    -- by whom, and when it was extended to the case's completion (none: not since).
    reason text NOT NULL CHECK (reason IN ('early-warning', 'trend', 'anomaly', 'timeline', 'completed')),
    alert_history_id uuid,
    taken_at timestamptz NOT NULL,
    taken_by text NOT NULL DEFAULT '',
    refreshed_at timestamptz,
    UNIQUE (case_id, position),
    CONSTRAINT case_evidence_charts_window CHECK (window_end_at >= window_start_at)
);

-- A line of one of those charts.
CREATE TABLE case_evidence_series (
    case_evidence_series_id uuid PRIMARY KEY,
    case_evidence_chart_id uuid NOT NULL REFERENCES case_evidence_charts (case_evidence_chart_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    line_name text NOT NULL DEFAULT '',
    line_role text NOT NULL DEFAULT 'main' CHECK (line_role IN ('main', 'limit', 'request')),
    -- The namespace of its series, by which it is filtered when read; '' for cluster-wide.
    series_namespace text NOT NULL DEFAULT '',
    UNIQUE (case_evidence_chart_id, position)
);

-- The points of a line.
CREATE TABLE case_evidence_points (
    case_evidence_series_id uuid NOT NULL REFERENCES case_evidence_series (case_evidence_series_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    sampled_at timestamptz NOT NULL,
    value double precision NOT NULL,
    PRIMARY KEY (case_evidence_series_id, position)
);

-- The lanes a job of a kind that offers them runs (decision 15): fast, steady, slow and
-- nightly. Empty is every lane.
ALTER TABLE jobs ADD COLUMN lanes text[] NOT NULL DEFAULT '{}' CHECK (lanes <@ ARRAY['fast', 'steady', 'slow', 'nightly']::text[]);

COMMENT ON TABLE series_profile_passes IS 'Each nightly pass of the profiles on a cluster: when, how it went, and what it wrote, removed and left out for the cap';
COMMENT ON TABLE series_profiles IS 'The profile of each watched metric on a workload, node or claim: its kind, usual range, cycle and limit, and what it was worked out from; never a sample';
COMMENT ON TABLE metric_verdicts IS 'The AI judge''s answer for a metric name: whether a break of it is a credible sign of trouble, asked once a name';
COMMENT ON TABLE metric_anomalies IS 'What an anomaly or a trend adds to its alert_history row: the finding''s figures, its confirmation, its case and its end; never a sample';
COMMENT ON TABLE case_evidence_charts IS 'The charts of a case''s evidence snapshot: what each draws, its window, and why and when it was taken';
COMMENT ON TABLE case_evidence_points IS 'The points of a line of a case''s evidence snapshot: the one place 221B keeps samples';
