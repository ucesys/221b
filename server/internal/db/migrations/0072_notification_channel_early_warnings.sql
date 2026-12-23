-- Early warnings on the notification channels (Phase 14 M2, MX-22, MX-36; decision 2 of
-- the M2 contract): each channel gains a second switch, for early warnings. is_enabled keeps
-- meaning the proposed changes that wait for approval. A signature that names channels
-- tells those of them switched on here; one that names none tells every channel switched
-- on here; with none switched on, a warning is told to nobody and listed under Anomalies.
--
-- The step only adds a column with a default. A replica of the release before, still
-- running during the rolling update, names its columns and never reads this one; a save of
-- the channels there writes each row anew, which takes the switch back to its default
-- (off) for a save made in that minute.

ALTER TABLE notification_channels ADD COLUMN is_early_warning_enabled boolean NOT NULL DEFAULT false;

COMMENT ON COLUMN notification_channels.is_early_warning_enabled IS 'Told of early warnings: of each whose signature names it, and of each whose signature names no channel; is_enabled is for proposed changes';
