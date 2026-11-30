-- The hardening release 0.14.0, a failed page request shows in the Inbox (owner-38): the
-- requests that Mycroft write a page from a source's item (Write a page from it), one an
-- item: the one under way, and the last one when it failed. One that failed stays until
-- it is dismissed, its item is asked again, or a page is written from the item; one whose
-- console stopped under way is taken for failed once its time is over. A replica of an
-- earlier release leaves the table alone.
CREATE TABLE wiki_page_asks (
    wiki_page_ask_id uuid PRIMARY KEY,
    -- The source the item is listed under, and the item's id in it.
    knowledge_source_id text NOT NULL,
    item_id text NOT NULL,
    title text NOT NULL DEFAULT '',
    asked_by text NOT NULL DEFAULT '',
    asked_by_name text NOT NULL DEFAULT '',
    asked_at timestamptz NOT NULL,
    -- When it failed; none while Mycroft writes.
    failed_at timestamptz,
    -- Why it failed, one of the console's own sentences: never an error's text, which may
    -- quote the document or a credential.
    reason text NOT NULL DEFAULT ''
);
COMMENT ON TABLE wiki_page_asks IS 'The requests that Mycroft write a page from an item: the one under way, and those that failed';
