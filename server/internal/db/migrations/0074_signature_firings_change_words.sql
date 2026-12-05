-- Observability (Phase 14 M2, MX-14, MX-20): the planned change a firing fell during, in
-- the words the planned changes say it ("node w-07 draining", "rollout of StatefulSet
-- engine-executor"), so that Observability › Anomalies and the early warning's page say
-- it as it was found, beside its kind (change_kind) and its record (change_ref). Empty
-- for a firing that fell during none.
--
-- The step only adds a column with a default to a table no release before reads: a
-- replica of the release before is not affected, and one of this release that has not
-- written it reads it empty.

ALTER TABLE signature_firings ADD COLUMN change_words text NOT NULL DEFAULT '';
