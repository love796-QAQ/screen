CREATE TABLE IF NOT EXISTS ssh_host_trusts (
	organization_id uuid NOT NULL REFERENCES schools(id) ON DELETE CASCADE,
  gateway_id uuid NOT NULL REFERENCES gateways(id) ON DELETE CASCADE,
  target_ref text NOT NULL,
  target_port integer NOT NULL CHECK(target_port BETWEEN 1 AND 65535),
  public_key text NOT NULL,
  fingerprint text NOT NULL,
  algorithm text NOT NULL,
  confirmed_by uuid REFERENCES users(id) ON DELETE SET NULL,
  confirmed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(organization_id,gateway_id,target_ref,target_port)
);
