-- The hardening release 0.14.0, a decided drift difference stays quiet (owner-36): the
-- differences between the documents and the console that the last drift check found and
-- proposed, each with what a person decided on its card, so the decision outlives the
-- card, a restart and a change of leader. A difference that changes is another row; one
-- that is gone loses its row, and is proposed again should it come back. A replica of an
-- earlier release leaves the table alone; what is decided on one while this release
-- starts is read from the cards at the next check.
CREATE TABLE drift_differences (
    -- A hash of what makes two differences the same: the cluster, the host's name in
    -- lower case, the field, the document's value and the console's.
    drift_difference_id text PRIMARY KEY,
    cluster_id text NOT NULL DEFAULT '',
    -- host or node.
    kind text NOT NULL,
    name text NOT NULL,
    -- address, answering or documented.
    field text NOT NULL,
    document_value text NOT NULL DEFAULT '',
    console_value text NOT NULL DEFAULT '',
    -- Since when the checks have found it: only what is decided from then on counts.
    found_at timestamptz NOT NULL,
    -- approved, rejected, or empty while nothing is decided.
    decision text NOT NULL DEFAULT '',
    decided_at timestamptz,
    -- The proposed change that was decided ("PC-12").
    change_key text NOT NULL DEFAULT ''
);
COMMENT ON TABLE drift_differences IS 'The differences the last drift check found and proposed, with what a person decided on each';
