-- The script review's verdict in a field of its own (PT-17; the owner, December 30, 2026).
--
-- script_versions.review_verdict is what the Script reviewer says the approver should do:
-- approve, fix first or do not approve. It was the end of review_summary's text. '' is a
-- version not reviewed, one reviewed before, or an answer that gave none of the three. It
-- is advice: nothing reads it to allow or refuse an approval.

ALTER TABLE script_versions ADD COLUMN review_verdict text NOT NULL DEFAULT ''
    CHECK (review_verdict IN ('', 'approve', 'fix first', 'do not approve'));
