-- The hardening release 0.14.0, terminals open when recording fails (owner-29): since
-- when a session went on without its transcript, which could not be started or written,
-- and why; none for one recorded throughout, or whose transcripts are not kept. With
-- is_recorded, what was recorded until then is kept, incomplete. A replica of an earlier
-- release, which ends such a session instead, leaves both columns as they are by default.
ALTER TABLE toolbox_sessions ADD COLUMN unrecorded_at timestamptz;
ALTER TABLE toolbox_sessions ADD COLUMN unrecorded_reason text NOT NULL DEFAULT '';
