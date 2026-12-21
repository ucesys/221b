-- What an anomaly carries since the detection was made precise (MX-61, MX-63, MX-64; the
-- owner, December 21, 2026).
--
-- metric_anomalies.finding_kind gains 'leak': the memory or the threads of some of a
-- workload's pods climb without stopping, not following vCPU, to a ceiling.
-- metric_anomalies: what the leak test found, its stage, how long it climbed, the restarts
-- and kills meanwhile, the ceiling it stays at, how many of the workload's pods climb and of
-- how many, and whether their vCPU followed; what the workload's other metric did over the
-- same span, by how much and whether the same way; and the cluster event it is part of: the
-- first anomaly of its cluster whose same check fired with an onset within 5 minutes of the
-- others', which points at itself.
--
-- The step changes one check and adds columns that are empty or have a default: what was
-- kept before has no leak, no other metric and no event, and a replica of an earlier build
-- reads and writes none of them.

ALTER TABLE metric_anomalies DROP CONSTRAINT metric_anomalies_finding_kind_check;
ALTER TABLE metric_anomalies ADD CONSTRAINT metric_anomalies_finding_kind_check
    CHECK (finding_kind IN ('constant-break', 'rate-above-history', 'seasonal-departure', 'level-shift', 'rising-floor', 'not-coming-back', 'flat-top', 'trend-to-limit', 'leak'));

ALTER TABLE metric_anomalies ADD COLUMN leak_stage text NOT NULL DEFAULT ''
    CHECK (leak_stage IN ('', 'climbing', 'arriving', 'at-ceiling', 'sawtooth'));
ALTER TABLE metric_anomalies ADD COLUMN leak_climb_seconds bigint NOT NULL DEFAULT 0 CHECK (leak_climb_seconds >= 0);
ALTER TABLE metric_anomalies ADD COLUMN leak_restarts_count integer NOT NULL DEFAULT 0 CHECK (leak_restarts_count >= 0);
ALTER TABLE metric_anomalies ADD COLUMN leak_ceiling_value double precision;
ALTER TABLE metric_anomalies ADD COLUMN leak_pods_count integer NOT NULL DEFAULT 0 CHECK (leak_pods_count >= 0);
ALTER TABLE metric_anomalies ADD COLUMN leak_pods_of_count integer NOT NULL DEFAULT 0 CHECK (leak_pods_of_count >= 0);
ALTER TABLE metric_anomalies ADD COLUMN leak_is_following_vcpu boolean NOT NULL DEFAULT false;

ALTER TABLE metric_anomalies ADD COLUMN together_metric text NOT NULL DEFAULT '';
ALTER TABLE metric_anomalies ADD COLUMN together_change double precision;
ALTER TABLE metric_anomalies ADD COLUMN together_is_same boolean NOT NULL DEFAULT false;

ALTER TABLE metric_anomalies ADD COLUMN event_alert_history_id uuid REFERENCES metric_anomalies (alert_history_id) ON DELETE SET NULL;

-- An anomaly's drawer lists the others of its event.
CREATE INDEX metric_anomalies_event ON metric_anomalies (event_alert_history_id) WHERE event_alert_history_id IS NOT NULL;
