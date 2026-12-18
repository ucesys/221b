-- An anomaly or a trend that ended because its series stopped (MX-55; the owner, December
-- 18, 2026).
--
-- metric_anomalies.ended_reason gains 'no-data': the object's series had no point in the
-- last 15 minutes at two looks in a row while the cluster's other series went on (it was
-- scaled to zero, deleted or is no longer scraped), where Lestrade had read the window's old
-- points as current and ended it as 'returned' only when they left the window.
--
-- The step changes one check: what was kept before keeps its reason, and a replica of an
-- earlier build writes none of the new one.

ALTER TABLE metric_anomalies DROP CONSTRAINT metric_anomalies_ended_reason_check;
ALTER TABLE metric_anomalies ADD CONSTRAINT metric_anomalies_ended_reason_check
    CHECK (ended_reason IN ('', 'returned', 'no-data', 'acknowledged', 'arrived'));
