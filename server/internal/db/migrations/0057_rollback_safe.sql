-- The hardening release 0.14.0, the database theme: what a console of 0.13.0 does on
-- this schema after a rollback breaks nothing and loses no setting (db#1, db#3, db#4,
-- db-cut-2), and two indexes no query reads go (db-cut-4).
--
-- An agent set to Model Auto is marked on a column of its own, its model left empty
-- (its provider's default): 0.13.0 sends whatever model it finds to the provider, and
-- the word 'auto' failed every chat and run of the agent there (db#1). A model a
-- console of 0.13.0 sets later is the agent's again (the mark counts only while the
-- model is empty).
ALTER TABLE agents ADD COLUMN is_model_auto boolean NOT NULL DEFAULT false;
UPDATE agents SET is_model_auto = true, model = '' WHERE model = 'auto';

-- The models chosen for a provider name it by its id, with no key that deletes them
-- with its row: 0.13.0 deletes the default provider's row 'default' at almost every
-- save of the providers (it keeps it for a name, a window, a test or limits alone),
-- and the models chosen for it went with it (db#4). The console deletes a provider's
-- models with the provider, and takes models there for a provider whose row is gone
-- for models chosen.
ALTER TABLE ai_provider_models DROP CONSTRAINT ai_provider_models_ai_provider_id_fkey;

-- A source that 0.13.0 writes again (it deletes a changed source's row and inserts it
-- in one transaction) keeps its search index and its index settings: the excerpts'
-- documents name their source by its id, and go with it at the end of the transaction
-- that deleted it only when it was not written again; and a row written again with no
-- index settings takes back those the deleted row had (db#3, db-cut-2). Before, the
-- delete took the source's index with it (embeddings that were paid for), and its
-- trust, product and version were reset to their defaults.
ALTER TABLE knowledge_documents DROP CONSTRAINT knowledge_documents_knowledge_source_id_fkey;
CREATE FUNCTION knowledge_source_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM knowledge_sources s WHERE s.knowledge_source_id = OLD.knowledge_source_id) THEN
        UPDATE knowledge_sources s SET trust = OLD.trust, product = OLD.product, product_version = OLD.product_version,
                follows_cluster_versions = OLD.follows_cluster_versions
            WHERE s.knowledge_source_id = OLD.knowledge_source_id
                AND s.trust = '' AND s.product = '' AND s.product_version = '' AND NOT s.follows_cluster_versions;
    ELSE
        DELETE FROM knowledge_documents d WHERE d.knowledge_source_id = OLD.knowledge_source_id;
    END IF;
    RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER knowledge_sources_deleted AFTER DELETE ON knowledge_sources
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION knowledge_source_deleted();

-- Nothing looks a case's alerts up by their key, nor the cases by their correlation
-- key, in the database: the safety net reads them from the cases it holds (db-cut-4).
DROP INDEX case_signals_alert_idx;
DROP INDEX cases_correlation_key_idx;
