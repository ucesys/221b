-- Anomaly triage (after Phase 14 M3, the owner, December 16, 2026): Wiggins, a light agent
-- with no tools, says of each confirmed anomaly whether it is worth a case; a person may open
-- a case, ask for a diagnosis, dismiss and restore one; and what a person did is kept with
-- the triage, for Wiggins to learn from.
--
-- anomaly_triages: each triage of an anomaly, its mode, its answer, what it ran on and cost,
-- and a second opinion when the job asks one. It goes with its anomaly when the history is
-- swept. anomaly_triage_outcomes: what a person did that tells whether Wiggins was right.
-- metric_anomalies: who dismissed an anomaly (a person or Wiggins), when and why.
-- jobs: the mode of a job that has one (Pilot or Live), and its second opinion.
--
-- The step only adds tables, and columns with defaults: a replica of an earlier release
-- reads and writes none of them.

CREATE TABLE anomaly_triages (
    anomaly_triage_id uuid PRIMARY KEY,
    alert_history_id uuid NOT NULL REFERENCES metric_anomalies (alert_history_id) ON DELETE CASCADE,
    -- When it was made, first asked and answered; none before.
    created_at timestamptz NOT NULL,
    asked_at timestamptz,
    answered_at timestamptz,
    -- waiting (to be asked, or its provider did not answer), asked (a run is on it),
    -- answered, failed (Wiggins could not answer), or capped (not asked: a cap was reached).
    state text NOT NULL CHECK (state IN ('waiting', 'asked', 'answered', 'failed', 'capped')),
    -- The job's mode when it was made: a pilot's verdict does nothing.
    mode text NOT NULL CHECK (mode IN ('pilot', 'live')),
    -- The answer, checked: its verdict, why, how sure, and for a case its title and priority.
    verdict text NOT NULL DEFAULT '' CHECK (verdict IN ('', 'case', 'watch', 'dismiss')),
    reason_text text NOT NULL DEFAULT '',
    confidence text NOT NULL DEFAULT '' CHECK (confidence IN ('', 'low', 'medium', 'high')),
    title text NOT NULL DEFAULT '',
    priority text NOT NULL DEFAULT '' CHECK (priority IN ('', 'P2', 'P3', 'P4')),
    -- What it ran on (the provider by name, as a run keeps it), what it cost, how often it
    -- was asked, the run that asked last (run-12), and why it waits, failed or was capped.
    model text NOT NULL DEFAULT '',
    ai_provider_name text NOT NULL DEFAULT '',
    cost_usd numeric(14,6) NOT NULL DEFAULT 0 CHECK (cost_usd >= 0),
    attempts_count integer NOT NULL DEFAULT 0 CHECK (attempts_count >= 0),
    job_run_key text NOT NULL DEFAULT '',
    error_text text NOT NULL DEFAULT '',
    -- The case a live verdict opened (C-12); '' for none.
    case_key text NOT NULL DEFAULT '',
    -- The second opinion, in a pilot: its verdict and why, what it ran on, why it has none.
    second_verdict text NOT NULL DEFAULT '' CHECK (second_verdict IN ('', 'case', 'watch', 'dismiss')),
    second_reason_text text NOT NULL DEFAULT '',
    second_model text NOT NULL DEFAULT '',
    second_ai_provider_name text NOT NULL DEFAULT '',
    second_error_text text NOT NULL DEFAULT ''
);
CREATE INDEX anomaly_triages_anomaly ON anomaly_triages (alert_history_id, created_at DESC);
CREATE INDEX anomaly_triages_asked ON anomaly_triages (asked_at);
CREATE INDEX anomaly_triages_created ON anomaly_triages (created_at);

-- What a person did that says whether Wiggins was right: dismissed the anomaly, opened a case
-- from one it dismissed or watched, restored one it dismissed, or closed a case it opened as
-- not a problem. is_overruled says the person went against its verdict.
CREATE TABLE anomaly_triage_outcomes (
    anomaly_triage_outcome_id uuid PRIMARY KEY,
    anomaly_triage_id uuid NOT NULL REFERENCES anomaly_triages (anomaly_triage_id) ON DELETE CASCADE,
    outcome_kind text NOT NULL CHECK (outcome_kind IN ('dismissed', 'case-opened', 'restored', 'closed-not-a-problem')),
    is_overruled boolean NOT NULL DEFAULT false,
    given_by text NOT NULL DEFAULT '',
    given_at timestamptz NOT NULL,
    -- The case it opened or closed (C-12); '' for none.
    case_key text NOT NULL DEFAULT ''
);
CREATE INDEX anomaly_triage_outcomes_triage ON anomaly_triage_outcomes (anomaly_triage_id, given_at);
CREATE INDEX anomaly_triage_outcomes_given ON anomaly_triage_outcomes (given_at);

-- An anomaly's dismissal: when, by whom (a person by the label the records name them by, or
-- Wiggins), and why; none while it is not dismissed. A dismissed anomaly is listed only
-- behind Show dismissed.
ALTER TABLE metric_anomalies ADD COLUMN dismissed_at timestamptz;
ALTER TABLE metric_anomalies ADD COLUMN dismissed_by text NOT NULL DEFAULT '';
ALTER TABLE metric_anomalies ADD COLUMN dismissed_by_kind text NOT NULL DEFAULT '' CHECK (dismissed_by_kind IN ('', 'person', 'wiggins'));
ALTER TABLE metric_anomalies ADD COLUMN dismissed_reason text NOT NULL DEFAULT '';

-- The mode of a job whose kind has one (the Anomaly triage job): pilot or live; '' for a
-- kind with none, or the kind's first mode. Its second opinion, asked in a pilot: a
-- provider by its id and a model; '' for none.
ALTER TABLE jobs ADD COLUMN mode text NOT NULL DEFAULT '' CHECK (mode IN ('', 'pilot', 'live'));
ALTER TABLE jobs ADD COLUMN second_ai_provider_id text NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN second_model text NOT NULL DEFAULT '';

COMMENT ON TABLE anomaly_triages IS 'Each triage of an anomaly by Wiggins: its mode, its verdict, what it ran on and cost, and a second opinion in a pilot';
COMMENT ON TABLE anomaly_triage_outcomes IS 'What a person did with a triaged anomaly that says whether Wiggins was right';
