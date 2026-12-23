-- Signatures and their firings (Phase 14 M2, MX-13, MX-17 to MX-20, MX-22, MX-23; decisions 4,
-- 7 and 8 of docs/observability.md): a signature is a rule about a metric that the watch,
-- Lestrade, evaluates; each of its texts is a version; a backtest replays a version over the
-- store's history; a firing of a pilot or live signature is a row of alert_history of kind
-- early-warning plus what it adds here, keyed by alert_history_id. 221B keeps no sample:
-- a firing keeps the one value that fired it, as an alert keeps its message.
--
-- The score survives the sweep of the history: a version's counts are columns of its row,
-- incremented in the transaction that gives a firing its result, so they stay when the
-- firings are swept with their alert_history rows.
--
-- A case is kept by the id people read (C-12), as every domain below the cases keeps it:
-- Observability is of the engines' tier, and keys only into the foundation.
--
-- alert_history.alert_kind has no check of its values: a row of kind early-warning needs
-- no change to it, and the unique index on open alerts covers only pod, node and pvc.
--
-- The step only adds tables, which no release before reads: a replica of the release
-- before, still running during the rolling update, is not affected.

-- A signature: its check name, its state and where it came from. Its texts are its
-- versions; the one Lestrade evaluates is live_signature_version_id.
CREATE TABLE signatures (
    signature_id uuid PRIMARY KEY,
    -- Its check id (engine.fabric-drop): what it finds is named like any finding, so that
    -- exceptions and known issues work for it.
    check_name text NOT NULL UNIQUE,
    state text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'test', 'pilot', 'live', 'retired')),
    origin text NOT NULL DEFAULT 'operator' CHECK (origin IN ('operator', 'builtin', 'suggested', 'pack')),
    -- The case it was mined from (C-41); '' for none.
    origin_case_key text NOT NULL DEFAULT '',
    -- The version the watch evaluates while it is in pilot or live: set when it goes to
    -- pilot or live; null before. The key is checked when the transaction ends, so that a
    -- signature and its first version can be written in either order.
    live_signature_version_id uuid,
    state_changed_at timestamptz NOT NULL,
    state_changed_by text NOT NULL DEFAULT '',
    -- Why: required when a draft or a signature in test goes live untested (decision 8).
    state_reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    created_by text NOT NULL DEFAULT ''
);

-- Each text of a signature, numbered from 1, never changed once saved: an edit saves a new
-- version. What the form says is kept as written (form_text) and, field by field, as
-- columns.
CREATE TABLE signature_versions (
    signature_version_id uuid PRIMARY KEY,
    signature_id uuid NOT NULL REFERENCES signatures (signature_id) ON DELETE CASCADE,
    version_number integer NOT NULL CHECK (version_number > 0),
    form_text text NOT NULL DEFAULT '',
    title text NOT NULL DEFAULT '',
    -- What it watches: the objects it applies to (a kind, a namespace, a label selector;
    -- '' for any), how it fires, and on which metric.
    applies_kind text NOT NULL DEFAULT '',
    applies_namespace text NOT NULL DEFAULT '',
    applies_selector text NOT NULL DEFAULT '',
    detector text NOT NULL CHECK (detector IN ('invariant-break', 'query', 'target-not-scraped')),
    metric_name text NOT NULL DEFAULT '',
    -- The PromQL condition of a detector of kind query; '' for the others.
    condition_query text NOT NULL DEFAULT '',
    -- When it fires, as the form says it (at once).
    fires text NOT NULL DEFAULT '',
    during_change text NOT NULL DEFAULT 'record' CHECK (during_change IN ('record', 'warn', 'fire')),
    -- How long a warning stays with no news: the form's, else twice the upper lead time.
    hold_seconds integer NOT NULL DEFAULT 0 CHECK (hold_seconds >= 0),
    -- What it predicts, in words for people, within how long, how likely as its author
    -- says (null: no figure was stated), and how much warning it gives, in words.
    predicts text NOT NULL DEFAULT '',
    within_seconds integer NOT NULL DEFAULT 0 CHECK (within_seconds >= 0),
    likelihood_percent integer CHECK (likelihood_percent BETWEEN 0 AND 100),
    lead_time_text text NOT NULL DEFAULT '',
    severity text NOT NULL DEFAULT 'warning' CHECK (severity IN ('error', 'warning')),
    -- The known issue it is (KI-12); '' for none.
    known_issue_key text NOT NULL DEFAULT '',
    -- Its score: the results of its firings, counted when each is given (decision 1).
    followed_count integer NOT NULL DEFAULT 0 CHECK (followed_count >= 0),
    prevented_count integer NOT NULL DEFAULT 0 CHECK (prevented_count >= 0),
    not_followed_count integer NOT NULL DEFAULT 0 CHECK (not_followed_count >= 0),
    during_change_count integer NOT NULL DEFAULT 0 CHECK (during_change_count >= 0),
    created_at timestamptz NOT NULL,
    created_by text NOT NULL DEFAULT '',
    UNIQUE (signature_id, version_number)
);

ALTER TABLE signatures ADD CONSTRAINT signatures_live_signature_version_id_fkey
    FOREIGN KEY (live_signature_version_id) REFERENCES signature_versions (signature_version_id)
    ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED;

-- The outcomes a version predicts, any of which counts: one of the list, or a query.
CREATE TABLE signature_version_outcomes (
    signature_version_id uuid NOT NULL REFERENCES signature_versions (signature_version_id) ON DELETE CASCADE,
    position integer NOT NULL,
    outcome_kind text NOT NULL CHECK (outcome_kind IN ('restarted', 'oom-killed', 'not-ready', 'gone', 'node-not-ready', 'query')),
    -- The PromQL condition of an outcome of kind query; '' for the others.
    outcome_query text NOT NULL DEFAULT '',
    PRIMARY KEY (signature_version_id, position)
);

-- What the person should look at first, in order.
CREATE TABLE signature_version_checks (
    signature_version_id uuid NOT NULL REFERENCES signature_versions (signature_version_id) ON DELETE CASCADE,
    position integer NOT NULL,
    check_text text NOT NULL,
    PRIMARY KEY (signature_version_id, position)
);

-- The notification channels a version names. A warning of a version that names none is
-- told to every channel switched on for early warnings.
CREATE TABLE signature_version_channels (
    signature_version_id uuid NOT NULL REFERENCES signature_versions (signature_version_id) ON DELETE CASCADE,
    notification_channel_id text NOT NULL REFERENCES notification_channels (notification_channel_id) ON DELETE CASCADE,
    PRIMARY KEY (signature_version_id, notification_channel_id)
);
CREATE INDEX signature_version_channels_channel ON signature_version_channels (notification_channel_id);

-- Each backtest of a version on a cluster, and its four numbers (MX-18).
CREATE TABLE signature_backtests (
    signature_backtest_id uuid PRIMARY KEY,
    signature_version_id uuid NOT NULL REFERENCES signature_versions (signature_version_id) ON DELETE CASCADE,
    cluster_id text NOT NULL,
    state text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'done', 'failed', 'too-little-history')),
    -- The span of the store's history it replayed.
    window_start_at timestamptz NOT NULL,
    window_end_at timestamptz NOT NULL,
    fired_count integer NOT NULL DEFAULT 0 CHECK (fired_count >= 0),
    during_change_count integer NOT NULL DEFAULT 0 CHECK (during_change_count >= 0),
    followed_count integer NOT NULL DEFAULT 0 CHECK (followed_count >= 0),
    -- The median warning of the firings that were followed, in seconds; 0 when none was.
    lead_seconds_median integer NOT NULL DEFAULT 0 CHECK (lead_seconds_median >= 0),
    -- Why it failed, or why the history was too little; '' otherwise.
    error_text text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL,
    ended_at timestamptz,
    started_by text NOT NULL DEFAULT '',
    CONSTRAINT signature_backtests_window CHECK (window_end_at >= window_start_at)
);
CREATE INDEX signature_backtests_version ON signature_backtests (signature_version_id, started_at);

-- What a firing of a pilot or live signature adds to its row of alert_history: the
-- signature, its warning, where it fired, the change under way, its end and its result.
CREATE TABLE signature_firings (
    alert_history_id uuid PRIMARY KEY REFERENCES alert_history (alert_history_id) ON DELETE CASCADE,
    signature_id uuid NOT NULL REFERENCES signatures (signature_id) ON DELETE CASCADE,
    signature_version_id uuid NOT NULL REFERENCES signature_versions (signature_version_id) ON DELETE CASCADE,
    -- The warning it is part of: the first firing of the warning, its own id for that one.
    group_alert_history_id uuid NOT NULL REFERENCES signature_firings (alert_history_id) ON DELETE CASCADE,
    is_pilot boolean NOT NULL DEFAULT false,
    -- It raised a warning: false for a pilot's and for one recorded during a change.
    is_raised boolean NOT NULL DEFAULT false,
    fired_value double precision NOT NULL DEFAULT 0,
    workload_kind text NOT NULL DEFAULT '',
    workload_name text NOT NULL DEFAULT '',
    node_name text NOT NULL DEFAULT '',
    is_during_change boolean NOT NULL DEFAULT false,
    change_kind text NOT NULL DEFAULT '',
    change_ref text NOT NULL DEFAULT '',
    holds_until timestamptz NOT NULL,
    outcome_due_at timestamptz NOT NULL,
    ended_reason text NOT NULL DEFAULT '' CHECK (ended_reason IN ('', 'outcome', 'hold', 'acknowledged')),
    result text NOT NULL DEFAULT '' CHECK (result IN ('', 'followed', 'prevented', 'not-followed', 'during-change')),
    result_at timestamptz,
    outcome_seen_kind text NOT NULL DEFAULT '',
    outcome_seen_at timestamptz,
    -- What someone did on the object or its node in time (a Watson command, a change, a
    -- script run, a fix): what made it prevented.
    acted_ref text NOT NULL DEFAULT '',
    -- The case the warning opened or joined (C-12); '' for none.
    case_key text NOT NULL DEFAULT ''
);
CREATE INDEX signature_firings_signature ON signature_firings (signature_id);
CREATE INDEX signature_firings_version ON signature_firings (signature_version_id);
CREATE INDEX signature_firings_group ON signature_firings (group_alert_history_id);
-- The firings still waiting for their result.
CREATE INDEX signature_firings_pending ON signature_firings (outcome_due_at) WHERE result = '';

-- Each channel a warning was told to, when, and how it went. The channel is kept by its
-- id: what was told outlives a channel removed since.
CREATE TABLE signature_firing_deliveries (
    alert_history_id uuid NOT NULL REFERENCES signature_firings (alert_history_id) ON DELETE CASCADE,
    notification_channel_id text NOT NULL,
    delivered_at timestamptz NOT NULL,
    error_text text NOT NULL DEFAULT '',
    PRIMARY KEY (alert_history_id, notification_channel_id)
);

-- Whether each pilot or live signature could be evaluated on each cluster at the last look,
-- and why not (MX-13): a signature that matches no series says so in its row.
CREATE TABLE signature_cluster_states (
    signature_id uuid NOT NULL REFERENCES signatures (signature_id) ON DELETE CASCADE,
    cluster_id text NOT NULL,
    state text NOT NULL CHECK (state IN ('evaluated', 'no-series', 'no-object', 'no-source')),
    reason text NOT NULL DEFAULT '',
    checked_at timestamptz NOT NULL,
    PRIMARY KEY (signature_id, cluster_id)
);

COMMENT ON TABLE signatures IS 'The early-warning rules about metrics: each signature''s check name, state and origin; its texts are its versions';
COMMENT ON TABLE signature_firings IS 'What a firing of a pilot or live signature adds to its alert_history row: its warning, the change under way, its end and its result; never a sample';
