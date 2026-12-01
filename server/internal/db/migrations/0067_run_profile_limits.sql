-- A run profile's limit names each fleet with its cluster (owner-56). A profile is every
-- cluster's, and its limit named a fleet by its id alone, which is made from the fleet's
-- name and is unique only within a cluster: a profile limited to gpu reached the fleet
-- gpu of every cluster, one added later too. No fleets listed meant every fleet, so a
-- limit that lost its rows reached everything: is_limited now says that a profile is
-- limited, and a limited profile with no row reaches nothing.
--
-- A limit that is there is carried to each cluster that has the fleet now, so it
-- reaches what it reaches now, and no cluster added later. Only the fleets people made
-- (a selector or a list) count: no run is on a fleet that only variables name, and no
-- limit reaches every node of a cluster. A fleet no cluster has keeps its row, with no
-- cluster: it reaches nothing, the page says so, and the profile stays limited.
ALTER TABLE run_profiles ADD COLUMN is_limited boolean NOT NULL DEFAULT false;

CREATE TABLE run_profile_limits (
    run_profile_id text NOT NULL REFERENCES run_profiles (run_profile_id) ON DELETE CASCADE,
    -- Empty for a fleet that could be given no cluster.
    cluster_id text NOT NULL,
    fleet_key text NOT NULL,
    PRIMARY KEY (run_profile_id, cluster_id, fleet_key)
);
COMMENT ON TABLE run_profile_limits IS 'The fleets a limited profile may run on, each with its cluster';
COMMENT ON COLUMN run_profiles.is_limited IS 'It reaches the fleets of run_profile_limits alone, and nothing with none there; false is every fleet';
COMMENT ON TABLE run_profile_fleets IS 'A profile''s fleets as a replica of the release before reads and writes them; run_profile_limits is the limit';

-- During a rolling update a replica of the release before still reads and writes
-- run_profile_fleets, where no row means every fleet. The rows there stay, so it reads
-- its limits as it did; a limit this release saves is written there as
-- "cluster/fleet", which is no fleet's id, so that replica refuses what it cannot tell
-- apart. When it saves any profile it deletes and writes again the rows of all of them,
-- and this trigger takes over what it left at the end of its transaction:
--   - no row of a profile that is limited: the save is refused, and lifts no limit;
--   - a fleet that is in the limit, under either name: stays as it is there, with the
--     clusters it has and no other;
--   - a fleet that is new there: carried as the limits below;
--   - a fleet that is gone: goes from the limit, whose other fleets stay.
-- A step of a later release drops the trigger, its functions and run_profile_fleets.
CREATE FUNCTION carry_run_profile_limit(profile text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    UPDATE run_profiles SET is_limited = true WHERE run_profile_id = profile AND NOT is_limited;
    DELETE FROM run_profile_limits l WHERE l.run_profile_id = profile AND NOT EXISTS (
        SELECT FROM run_profile_fleets f WHERE f.run_profile_id = profile
            AND f.fleet_key IN (l.fleet_key, l.cluster_id || '/' || l.fleet_key));
    WITH named AS (
        SELECT f.fleet_key FROM run_profile_fleets f
        WHERE f.run_profile_id = profile AND f.fleet_key <> '/' AND NOT EXISTS (
            SELECT FROM run_profile_limits l WHERE l.run_profile_id = profile
                AND f.fleet_key IN (l.fleet_key, l.cluster_id || '/' || l.fleet_key)))
    INSERT INTO run_profile_limits (run_profile_id, cluster_id, fleet_key)
        SELECT profile, coalesce(x.cluster_id, ''), named.fleet_key
        FROM named LEFT JOIN fleets x ON x.fleet_key = named.fleet_key AND x.cluster_id <> '' AND x.kind IN ('selector', 'list');
END $$;

CREATE FUNCTION run_profile_fleets_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    profile text := CASE WHEN TG_OP = 'DELETE' THEN OLD.run_profile_id ELSE NEW.run_profile_id END;
    limited boolean;
BEGIN
    -- A save of this release, which writes the limit itself.
    IF current_setting('b221.limits_kept', true) = 'yes' THEN
        RETURN NULL;
    END IF;
    SELECT p.is_limited OR EXISTS (SELECT FROM run_profile_limits l WHERE l.run_profile_id = profile)
        INTO limited FROM run_profiles p WHERE p.run_profile_id = profile;
    IF NOT FOUND THEN
        RETURN NULL; -- The profile was deleted.
    END IF;
    IF EXISTS (SELECT FROM run_profile_fleets f WHERE f.run_profile_id = profile) THEN
        PERFORM carry_run_profile_limit(profile);
    ELSIF limited THEN
        RAISE EXCEPTION 'the run profile % is limited to fleets, and its limit is not lifted while the console updates: try again when the update is done', profile
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END $$;

-- The trigger first: it takes the lock that keeps a replica of the release before from
-- saving a profile between the copy and the trigger.
CREATE CONSTRAINT TRIGGER run_profile_fleets_changed AFTER INSERT OR UPDATE OR DELETE ON run_profile_fleets
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION run_profile_fleets_changed();

SELECT carry_run_profile_limit(p.run_profile_id) FROM run_profiles p
    WHERE EXISTS (SELECT FROM run_profile_fleets f WHERE f.run_profile_id = p.run_profile_id);
