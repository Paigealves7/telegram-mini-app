BEGIN;

ALTER TABLE users ADD COLUMN IF NOT EXISTS password_version BIGINT NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS login_alias TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS users_login_unique ON users ((COALESCE(login_alias, username)));
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_username_key;

-- Источник логина определяем только при первом применении миграции.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'users'::regclass AND attname = 'created_organization_id' AND NOT attisdropped
    ) THEN
        ALTER TABLE users ADD COLUMN created_organization_id BIGINT REFERENCES organizations(id) ON DELETE SET NULL;

        -- Владельца назначаем только при единственном членстве.
        UPDATE users u
        SET created_organization_id = origin.organization_id
        FROM (
            SELECT m.user_id, MIN(m.organization_id) AS organization_id
            FROM organization_members m
            JOIN users account ON account.id = m.user_id
            WHERE account.username !~* '^tg_' AND account.password_hash !~ '^tg_'
            GROUP BY m.user_id
            HAVING COUNT(*) = 1
        ) origin
        WHERE u.id = origin.user_id;
    END IF;
END $$;

COMMIT;
