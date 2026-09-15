CREATE TABLE IF NOT EXISTS ssh_identities (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 120),
  username text NOT NULL CHECK (length(btrim(username)) BETWEEN 1 AND 256),
  auth_type text NOT NULL CHECK (auth_type IN ('password','private_key')),
  secret_ciphertext bytea NOT NULL,
  created_by uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(name)
);

CREATE TABLE IF NOT EXISTS ssh_connection_settings (
  device_id uuid UNIQUE REFERENCES devices(id) ON DELETE CASCADE,
  gateway_id uuid UNIQUE REFERENCES gateways(id) ON DELETE CASCADE,
  port integer NOT NULL CHECK (port BETWEEN 1 AND 65535),
  identity_id uuid NOT NULL REFERENCES ssh_identities(id) ON DELETE RESTRICT,
  updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((device_id IS NULL) <> (gateway_id IS NULL))
);

ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS ssh_identity_id uuid REFERENCES ssh_identities(id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS idx_ssh_connection_settings_device ON ssh_connection_settings(device_id) WHERE device_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ssh_connection_settings_gateway ON ssh_connection_settings(gateway_id) WHERE gateway_id IS NOT NULL;
