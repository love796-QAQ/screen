-- Registry presence is intentionally independent from the business assignment.
-- gateway_id remains the legacy physical identifier during the compatibility
-- window; no heartbeat can clear deleted_at or attach a department.
CREATE TABLE IF NOT EXISTS gateway_physical_registry (
  physical_id text PRIMARY KEY,
  public_key text NOT NULL,
  first_seen_at timestamptz NOT NULL DEFAULT now(),
  last_authenticated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO gateway_physical_registry(physical_id,public_key,last_authenticated_at)
SELECT gateway_id,public_key,COALESCE(last_heartbeat,now()) FROM gateways
ON CONFLICT (physical_id) DO UPDATE SET public_key=EXCLUDED.public_key;

-- Every organization has a stable built-in management role.  It deliberately
-- has no action rows: application code recognizes only its immutable key and
-- only after checking an active membership in the same organization.
INSERT INTO organization_roles(school_id,name,system_key)
SELECT s.id,'Organization administrator','org_admin' FROM schools s
WHERE s.deleted_at IS NULL
ON CONFLICT (school_id,name) DO UPDATE SET system_key='org_admin'
WHERE organization_roles.system_key IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_org_roles_one_org_admin
ON organization_roles(school_id) WHERE system_key='org_admin' AND deleted_at IS NULL;
