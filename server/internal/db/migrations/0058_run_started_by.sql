-- The hardening release 0.14.0, Jobs › Runs' Started by filter (owner-5): who pressed
-- Run now or Rebuild now, by their sign-in subject as well as the label the run shows
-- (email, else name), so that "Me" matches the person whatever their label is now. A
-- run from before has '' here and is matched by its label. A console of 0.13.2 after a
-- rollback writes '' for the runs it writes again: they are matched by their label.
ALTER TABLE job_runs ADD COLUMN trigger_by_subject text NOT NULL DEFAULT '';
