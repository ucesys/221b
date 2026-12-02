-- The console's options (owner-39, DB-101): what an administrator chooses, a row an
-- option. Each is declared once, in the console's code (package options), with its
-- type, its default, the range or the choices it is held to and what it does. A
-- missing row, or one whose value is null (the option was set back), is the default.
-- version counts the row's writes, so a save is made only over the version it read.
-- No secret is an option.
CREATE TABLE options (
    option_id text PRIMARY KEY,
    value jsonb,
    version integer NOT NULL DEFAULT 1,
    updated_by text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE options IS 'The console''s options, a row each that has a value of its own: what an administrator chooses; never a secret';
