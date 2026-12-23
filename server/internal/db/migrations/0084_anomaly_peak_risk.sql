-- An anomaly's highest risk (MX-70; the owner, December 21, 2026): "High risk anomaly
-- should stay in Needs attention even after it's back to normal until 'Dismissed'".
--
-- metric_anomalies.risk_peak_level is the highest level Lestrade rated an anomaly at any
-- look, where risk_level is the last. A person's mark (Expected for this workload) lowers
-- risk_level and never this, so what an anomaly was rated stays known. '' is an anomaly
-- not rated, as risk_level's own ''.
--
-- What was kept before takes its last rating as its highest: the earlier looks' ratings
-- were not kept.

ALTER TABLE metric_anomalies ADD COLUMN risk_peak_level text NOT NULL DEFAULT ''
    CHECK (risk_peak_level IN ('', 'low', 'medium', 'high'));
UPDATE metric_anomalies SET risk_peak_level = risk_level;
