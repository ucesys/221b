-- An anomaly's own series, for its row of Observability › Anomalies (MX-52; the owner,
-- December 18, 2026).
--
-- metric_anomaly_points: the points of an anomaly's or a trend's own series over its window,
-- as the drawer's chart draws it, taken by Lestrade from what its lane read at the look that
-- found it and at each look that found it again. At most 60 a row of metric_anomalies (the
-- check on position; Lestrade keeps 40), written in time order, and they go with it when
-- the history is swept.
-- metric_anomalies: the usual range the points are drawn against, from the profile the last
-- look judged them by; none without a profile, with too little history, or for a constant.
--
-- The step adds a table and two empty columns: what was kept before has no points, and a
-- replica of an earlier build reads and writes none of them.

CREATE TABLE metric_anomaly_points (
    alert_history_id uuid NOT NULL REFERENCES metric_anomalies (alert_history_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0 AND position < 60),
    sampled_at timestamptz NOT NULL,
    value double precision NOT NULL,
    PRIMARY KEY (alert_history_id, position)
);

-- An anomaly's points are read in time order, one moment once.
CREATE UNIQUE INDEX metric_anomaly_points_sampled ON metric_anomaly_points (alert_history_id, sampled_at);

ALTER TABLE metric_anomalies ADD COLUMN usual_low_value double precision;
ALTER TABLE metric_anomalies ADD COLUMN usual_high_value double precision;

COMMENT ON TABLE metric_anomaly_points IS 'The points of an anomaly''s or a trend''s own series over its window, at most 60, for its row: kept by Lestrade from what its lanes read';
COMMENT ON TABLE metric_anomalies IS 'What an anomaly or a trend adds to its alert_history row: the finding''s figures, its confirmation, its case and its end; its points are rows of metric_anomaly_points';
COMMENT ON TABLE case_evidence_points IS 'The points of a line of a case''s evidence snapshot: with an anomaly''s points, the places 221B keeps samples';
