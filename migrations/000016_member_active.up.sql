ALTER TABLE organization_members ADD COLUMN IF NOT EXISTS is_active boolean NOT NULL DEFAULT true;
