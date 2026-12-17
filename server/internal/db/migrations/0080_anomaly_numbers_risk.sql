-- An anomaly's number, its risk level, and the kind of a dismissal's reason (MX-46; after
-- Phase 14 M3, the owner, December 17, 2026).
--
-- anomaly_numbers: the number people call an anomaly, a trend or an early warning by (A-123),
-- one series for the three. It is a number beside the key, as a case's is, and never a key:
-- the keys stay the ids the console makes.
-- metric_anomalies: its number, how much it matters (low, medium or high) with why, and what
-- kind of reason a person dismissed it for.
-- signature_firings: the number of an early warning, on its first firing; none on the others
-- of its warning, nor on a pilot's, which is listed nowhere.
--
-- What was kept before is numbered from the oldest. The step only adds a sequence, and
-- columns that are empty or have a default: a replica of an earlier build reads none of them,
-- and an anomaly it records is numbered by the default.

CREATE SEQUENCE anomaly_numbers AS bigint;

ALTER TABLE metric_anomalies ADD COLUMN anomaly_number bigint;
ALTER TABLE signature_firings ADD COLUMN anomaly_number bigint;

WITH kept AS (
    SELECT h.alert_history_id, h.began_at FROM alert_history h JOIN metric_anomalies a ON a.alert_history_id = h.alert_history_id
    UNION ALL
    SELECT h.alert_history_id, h.began_at FROM alert_history h JOIN signature_firings f ON f.alert_history_id = h.alert_history_id
        WHERE f.group_alert_history_id = f.alert_history_id AND NOT f.is_pilot
), numbered AS (
    SELECT alert_history_id, row_number() OVER (ORDER BY began_at, alert_history_id) AS n FROM kept
), anomalies AS (
    UPDATE metric_anomalies a SET anomaly_number = numbered.n FROM numbered WHERE numbered.alert_history_id = a.alert_history_id
)
UPDATE signature_firings f SET anomaly_number = numbered.n FROM numbered WHERE numbered.alert_history_id = f.alert_history_id;

-- The next one follows the last given.
SELECT setval('anomaly_numbers', greatest(n, 1), n > 0) FROM (
    SELECT greatest((SELECT coalesce(max(anomaly_number), 0) FROM metric_anomalies), (SELECT coalesce(max(anomaly_number), 0) FROM signature_firings)) AS n
) last;

ALTER TABLE metric_anomalies ALTER COLUMN anomaly_number SET DEFAULT nextval('anomaly_numbers');
ALTER TABLE metric_anomalies ALTER COLUMN anomaly_number SET NOT NULL;
CREATE UNIQUE INDEX metric_anomalies_number ON metric_anomalies (anomaly_number);
CREATE UNIQUE INDEX signature_firings_number ON signature_firings (anomaly_number);

-- How much it matters, worked out at each look that finds it, and why, in words; '' for one
-- of before this step.
ALTER TABLE metric_anomalies ADD COLUMN risk_level text NOT NULL DEFAULT '' CHECK (risk_level IN ('', 'low', 'medium', 'high'));
ALTER TABLE metric_anomalies ADD COLUMN risk_reason_text text NOT NULL DEFAULT '';

-- The kind of reason a person dismissed it for: normal for this workload (the profile then
-- learns from its hours), known and accepted, too small to matter, or another; '' while it is
-- not dismissed, for Wiggins' dismissals, and for those of before this step.
ALTER TABLE metric_anomalies ADD COLUMN dismissed_reason_kind text NOT NULL DEFAULT ''
    CHECK (dismissed_reason_kind IN ('', 'normal', 'accepted', 'too-small', 'other'));

COMMENT ON SEQUENCE anomaly_numbers IS 'The numbers of the anomalies, trends and early warnings, as people read them (A-123)';
