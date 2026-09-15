-- Tenant foundation is intentionally additive. Existing schools/canteens/users
-- remain valid until the application switches reads to memberships and roles.
ALTER TABLE schools ADD COLUMN IF NOT EXISTS suspended_at timestamptz;
ALTER TABLE schools ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE schools ADD COLUMN IF NOT EXISTS deleted_by uuid REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE users ADD COLUMN IF NOT EXISTS platform_admin boolean NOT NULL DEFAULT false;
-- Legacy admins retain their existing operational authority during the
-- compatibility period and are explicitly mapped to the new platform role.
UPDATE users SET platform_admin=true WHERE role='admin';

ALTER TABLE canteens ADD COLUMN IF NOT EXISTS parent_id uuid REFERENCES canteens(id) ON DELETE RESTRICT;
ALTER TABLE canteens ADD COLUMN IF NOT EXISTS state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','suspended','trashed'));
ALTER TABLE canteens ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE canteens ADD COLUMN IF NOT EXISTS deleted_by uuid REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE canteens ADD COLUMN IF NOT EXISTS sort_order integer NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_canteens_school_parent ON canteens(school_id,parent_id) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS organization_memberships (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  school_id uuid NOT NULL REFERENCES schools(id) ON DELETE CASCADE,
  department_id uuid REFERENCES canteens(id) ON DELETE SET NULL,
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','suspended','trashed')),
  deleted_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(user_id,school_id)
);
CREATE INDEX IF NOT EXISTS idx_memberships_user_school ON organization_memberships(user_id,school_id) WHERE deleted_at IS NULL AND state='active';

CREATE TABLE IF NOT EXISTS organization_roles (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  school_id uuid REFERENCES schools(id) ON DELETE CASCADE,
  name text NOT NULL,
  system_key text,
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','suspended','trashed')),
  deleted_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(school_id,name)
);
CREATE TABLE IF NOT EXISTS organization_role_permissions (
  role_id uuid NOT NULL REFERENCES organization_roles(id) ON DELETE CASCADE,
  action text NOT NULL,
  scope text NOT NULL CHECK (scope IN ('self_department','subtree','organization')),
  PRIMARY KEY(role_id,action,scope)
);
CREATE TABLE IF NOT EXISTS organization_membership_roles (
  membership_id uuid NOT NULL REFERENCES organization_memberships(id) ON DELETE CASCADE,
  role_id uuid NOT NULL REFERENCES organization_roles(id) ON DELETE CASCADE,
  PRIMARY KEY(membership_id,role_id)
);

-- Separate a physical registry identity from its mutable organization binding.
ALTER TABLE gateways ADD COLUMN IF NOT EXISTS assignment_generation bigint NOT NULL DEFAULT 1;
ALTER TABLE gateways ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE gateways ADD COLUMN IF NOT EXISTS deleted_by uuid REFERENCES users(id) ON DELETE SET NULL;
CREATE TABLE IF NOT EXISTS gateway_assignment_history (
  id bigserial PRIMARY KEY,
  gateway_id uuid NOT NULL REFERENCES gateways(id) ON DELETE RESTRICT,
  school_id uuid REFERENCES schools(id) ON DELETE SET NULL,
  canteen_id uuid REFERENCES canteens(id) ON DELETE SET NULL,
  generation bigint NOT NULL,
  state text NOT NULL CHECK (state IN ('bound','unbound','trashed')),
  occurred_at timestamptz NOT NULL DEFAULT now(),
  actor_id uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_gateway_assignment_history_gateway ON gateway_assignment_history(gateway_id,generation DESC);

-- Existing SSH identities are global. It is unsafe to silently share them
-- once more than one live organization exists, so fail closed before removing
-- the old global unique constraint.
DO $$
BEGIN
  IF (SELECT count(*) FROM schools WHERE deleted_at IS NULL) > 1
     AND EXISTS(SELECT 1 FROM ssh_identities) THEN
    RAISE EXCEPTION 'tenant migration requires explicit SSH identity ownership review';
  END IF;
END $$;
ALTER TABLE ssh_identities ADD COLUMN IF NOT EXISTS school_id uuid REFERENCES schools(id) ON DELETE RESTRICT;
ALTER TABLE ssh_identities DROP CONSTRAINT IF EXISTS ssh_identities_name_key;
CREATE UNIQUE INDEX IF NOT EXISTS idx_ssh_identities_school_name ON ssh_identities(school_id,name) WHERE school_id IS NOT NULL;
