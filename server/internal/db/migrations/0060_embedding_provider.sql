-- The hardening release 0.14.0, embeddings of one provider never answer for another
-- (check-7): the provider of Administration › AI that made each embedding, by id, beside
-- its model's name. The same name on another provider is another model. The embeddings
-- there by the model chosen now are its provider's; any other's are of no known provider
-- ('') and are made again when their passages are embedded. A replica of an earlier
-- release that works on while this one starts leaves the column '' in what it adds, which
-- this release makes again. The column's default fills the rows there, so that no row,
-- and no entry of the embeddings' index, is written again.
DO $$
DECLARE
    chosen text;
    chosen_model text;
BEGIN
    SELECT value -> 'embeddings' ->> 'provider', value -> 'embeddings' ->> 'model' INTO chosen, chosen_model
        FROM settings WHERE scope = 'knowledge';
    EXECUTE format('ALTER TABLE knowledge_embeddings ADD COLUMN provider text NOT NULL DEFAULT %L', coalesce(chosen, ''));
    ALTER TABLE knowledge_embeddings ALTER COLUMN provider SET DEFAULT '';
    UPDATE knowledge_embeddings SET provider = '' WHERE provider <> '' AND model IS DISTINCT FROM chosen_model;
END
$$;
