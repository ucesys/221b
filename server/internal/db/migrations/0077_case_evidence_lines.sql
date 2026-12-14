-- Cases: the lines of a case's evidence snapshot (Phase 14 M3, MX-28) keep what they were
-- drawn from and how, so that the snapshot is drawn as the drawers' charts were, and can be
-- extended to the case's completion by asking each line again.
--
-- line_role: 0076 let a line be the series itself (main), its limit or its request; a
-- node's chart also draws what its pods request (requested), what it can give
-- (allocatable) and a filesystem's size (size), and a chart of counts draws bars.
-- query_text: the line's own query as the catalogue or the finding writes it, never
-- narrowed (the chart's query_text is its main line's). split_label: the label that tells
-- the query's series apart (pod, container); empty for one series.
--
-- The step only adds two columns with defaults and widens a check: a replica of an
-- earlier release reads and writes none of these rows.
ALTER TABLE case_evidence_series DROP CONSTRAINT case_evidence_series_line_role_check;
ALTER TABLE case_evidence_series ADD CONSTRAINT case_evidence_series_line_role_check
    CHECK (line_role IN ('main', 'limit', 'request', 'requested', 'allocatable', 'size', 'bars'));
ALTER TABLE case_evidence_series ADD COLUMN query_text text NOT NULL DEFAULT '';
ALTER TABLE case_evidence_series ADD COLUMN split_label text NOT NULL DEFAULT '';
