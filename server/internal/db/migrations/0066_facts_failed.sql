-- The hardening release 0.14.0, node facts (owner-44): when the last read of a node or a
-- host failed. error says why, and the facts and when they were read stay as they were:
-- until now a failed read replaced them, its time in read_at. Both are empty once a read
-- works. The failed reads there get their time here; their older facts are gone. A
-- replica of an earlier release keeps its own form of a failed read (no facts, its time
-- in read_at) and leaves this column as it is, which this release reads as meant.
ALTER TABLE host_facts ADD COLUMN failed_at timestamptz;
UPDATE host_facts SET failed_at = read_at, read_at = NULL
WHERE error <> '' AND (facts IS NULL OR facts = '{}'::jsonb);
