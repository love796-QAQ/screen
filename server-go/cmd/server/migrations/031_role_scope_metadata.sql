ALTER TABLE organization_roles ADD COLUMN IF NOT EXISTS default_scope text;
ALTER TABLE organization_roles ADD COLUMN IF NOT EXISTS scope_overrides jsonb NOT NULL DEFAULT '[]'::jsonb;
