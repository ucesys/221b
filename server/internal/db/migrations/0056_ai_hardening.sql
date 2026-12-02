-- The hardening release 0.14.0, the AI theme. The context window of each
-- model a provider offers its agents, so an agent whose model Auto picks is
-- sized for the smallest it may be put on (ai#7; 0 is not known, as for
-- ai_providers.context_window); and the reason a job's run's model was
-- picked by Auto, kept apart from the effort's (jobs#3).

ALTER TABLE ai_provider_models ADD COLUMN context_window integer NOT NULL DEFAULT 0;

ALTER TABLE job_runs ADD COLUMN model_pick_why text NOT NULL DEFAULT '';
