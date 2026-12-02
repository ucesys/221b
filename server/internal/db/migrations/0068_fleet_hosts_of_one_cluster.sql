-- A list fleet's members are hosts of its own cluster (owner-56). Fleets belong to one
-- cluster and are never shared, and so does a host; the console looks a member up by the
-- fleet's cluster and the host's name, but nothing in the database said so. A host with
-- no cluster is only in a fleet with none (both cluster rows were deleted).
--
-- The rule is checked when a transaction ends, so that the deletion of a cluster's row,
-- which empties the cluster of its fleets and then of its hosts, is not refused halfway.

-- The writers of fleets and hosts wait for this step (package inventory's turn).
SELECT pg_advisory_xact_lock(hashtextextended('221b/inventory', 0));

CREATE FUNCTION fleet_hosts_of_one_cluster() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    wrong record;
BEGIN
    SELECT f.fleet_key, coalesce(f.cluster_id, '') AS fleet_cluster, h.name, coalesce(h.cluster_id, '') AS host_cluster INTO wrong
        FROM fleet_hosts m JOIN fleets f ON f.fleet_id = m.fleet_id JOIN hosts h ON h.host_id = m.host_id
        WHERE coalesce(f.cluster_id, '') <> coalesce(h.cluster_id, '')
            AND CASE TG_TABLE_NAME
                WHEN 'fleets' THEN m.fleet_id = (to_jsonb(NEW)->>'fleet_id')::uuid
                WHEN 'hosts' THEN m.host_id = (to_jsonb(NEW)->>'host_id')::uuid
                ELSE m.fleet_id = (to_jsonb(NEW)->>'fleet_id')::uuid AND m.host_id = (to_jsonb(NEW)->>'host_id')::uuid END
        LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION 'the host % of cluster "%" is not a member of the fleet % of cluster "%": a fleet''s hosts are of its own cluster',
            wrong.name, wrong.host_cluster, wrong.fleet_key, wrong.fleet_cluster USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER fleets_of_one_cluster AFTER UPDATE OF cluster_id ON fleets
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fleet_hosts_of_one_cluster();
CREATE CONSTRAINT TRIGGER hosts_of_one_cluster AFTER UPDATE OF cluster_id ON hosts
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fleet_hosts_of_one_cluster();
CREATE CONSTRAINT TRIGGER fleet_hosts_of_one_cluster AFTER INSERT OR UPDATE ON fleet_hosts
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fleet_hosts_of_one_cluster();

-- Members that break the rule, which no release made. The console shows a list as its
-- hosts' names, and takes each for the fleet's own cluster's host of that name. So such
-- a member becomes that: the fleet's cluster's host of the same name, given a row with
-- its name alone when it has none, as a node listed for the first time is. Every list
-- keeps its names and their order, and a run reaches what it reached; a list that had
-- one name twice, once of each cluster, has it once. The other cluster's host, its
-- pairing and its facts stay as they are.
DO $$
DECLARE
    member record;
    own_host uuid;
BEGIN
    FOR member IN
        SELECT m.fleet_id, m.host_id, m.position, f.cluster_id, h.name
            FROM fleet_hosts m JOIN fleets f ON f.fleet_id = m.fleet_id JOIN hosts h ON h.host_id = m.host_id
            WHERE coalesce(f.cluster_id, '') <> coalesce(h.cluster_id, '')
            ORDER BY m.fleet_id, m.position, h.name, m.host_id
    LOOP
        SELECT h.host_id INTO own_host FROM hosts h
            WHERE coalesce(h.cluster_id, '') = coalesce(member.cluster_id, '') AND h.name = member.name;
        IF NOT FOUND THEN
            own_host := gen_random_uuid();
            INSERT INTO hosts (host_id, cluster_id, name, is_kubernetes_node) VALUES (own_host, member.cluster_id, member.name, true);
        END IF;
        DELETE FROM fleet_hosts WHERE fleet_id = member.fleet_id AND host_id = member.host_id;
        INSERT INTO fleet_hosts AS m (fleet_id, host_id, position) VALUES (member.fleet_id, own_host, member.position)
            ON CONFLICT (fleet_id, host_id) DO UPDATE SET position = least(m.position, excluded.position);
    END LOOP;
END $$;
