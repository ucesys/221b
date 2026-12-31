-- A run request keeps where in the directory its asker is (FU-05a; the owner, December 30, 2026).
--
-- script_runs.request_directory_ref is the asker's distinguished name when they signed in
-- through LDAP, so that approving the request reads them and their groups again. '' is an
-- asker who signed in another way, or a request made before this step.

ALTER TABLE script_runs ADD COLUMN request_directory_ref text NOT NULL DEFAULT '';
