-- Global profile data only; this does not create tenant memberships or roles.
ALTER TABLE users ADD COLUMN IF NOT EXISTS display_name text NOT NULL DEFAULT '';
