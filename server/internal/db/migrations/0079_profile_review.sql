-- The profiles' review and the nightly pass's turns (MX-43; after Phase 14 M3, the owner,
-- December 17, 2026): the cap of 2,000 profiles a cluster becomes an option, the pass has a
-- time budget, and a person reviews what the passes made.
--
-- series_profiles: the kind a profile had before it last changed, and when; when it was first
-- made; and how many passes in a row passed it over. series_profile_parts: when each part of
-- a cluster's pass was last asked, so that the parts a pass did not reach go first in the next.
--
-- The step only adds a table, and columns that are empty or have a default: a replica of an
-- earlier build reads and writes none of them.

-- The kind before the last change ('' for none), and the pass that changed it, by its start.
ALTER TABLE series_profiles ADD COLUMN previous_profile_kind text NOT NULL DEFAULT ''
    CHECK (previous_profile_kind IN ('', 'constant', 'quiet-counter', 'seasonal', 'oscillating', 'noisy', 'trending', 'too-little-history'));
ALTER TABLE series_profiles ADD COLUMN kind_changed_at timestamptz;
-- None for a profile made before this step.
ALTER TABLE series_profiles ADD COLUMN first_profiled_at timestamptz;
-- The passes in a row that asked for its part and did not renew it; at three it is removed.
ALTER TABLE series_profiles ADD COLUMN passed_over_count integer NOT NULL DEFAULT 0 CHECK (passed_over_count >= 0);

-- A part of a cluster's pass: a catalogue item in a namespace (a node's item has none), the
-- metric a signature names, or a watched namespace's constant series.
CREATE TABLE series_profile_parts (
    cluster_id text NOT NULL,
    watched_for text NOT NULL CHECK (watched_for IN ('catalogue', 'signature', 'namespace')),
    catalogue_key text NOT NULL DEFAULT '',
    -- The signature's metric, as it names it (a name or a selector).
    metric_selector text NOT NULL DEFAULT '',
    part_namespace text NOT NULL DEFAULT '',
    -- The start of the pass that last asked it, whether it answered or not.
    asked_at timestamptz NOT NULL,
    PRIMARY KEY (cluster_id, watched_for, catalogue_key, metric_selector, part_namespace)
);

COMMENT ON TABLE series_profile_parts IS 'When each part of a cluster''s nightly pass was last asked, so that the parts a pass did not reach go first in the next';
