-- The hardening release 0.14.0, Auto's reasons as sentences (owner-6): the tier of the
-- model Auto picked for a job's run (light, standard or strong; '' for none), so the
-- run reads "Auto picked the standard model: a nightly audit, started with Run now"
-- whatever tiers its provider's models have since. A run from before has '' and names
-- its model instead. A console of 0.13.2 after a rollback leaves the column unread.
ALTER TABLE job_runs ADD COLUMN model_pick_tier text NOT NULL DEFAULT '';
