-- A Catalog autoscaler can come from a Git repository instead of a published image: every
-- run builds the latest commit of the branch, or the pinned one. permissions are those the
-- person who connected the repository approved; a commit asking for more stops the run.
ALTER TABLE strategy_catalog ADD COLUMN source jsonb;

-- The access token of a private repository is a credential that only its owner sees and
-- changes. It is removed with the Catalog entry it belongs to.
ALTER TABLE credentials ADD COLUMN owner_user_id text;
ALTER TABLE strategy_catalog ADD COLUMN source_credential_id text REFERENCES credentials(id) ON DELETE SET NULL;
