BEGIN;
UPDATE users SET username = login_alias WHERE login_alias IS NOT NULL;
ALTER TABLE users ADD CONSTRAINT users_username_key UNIQUE (username);
DROP INDEX users_login_unique;
ALTER TABLE users
    DROP COLUMN IF EXISTS login_alias,
    DROP COLUMN IF EXISTS created_organization_id,
    DROP COLUMN IF EXISTS password_version;
COMMIT;
