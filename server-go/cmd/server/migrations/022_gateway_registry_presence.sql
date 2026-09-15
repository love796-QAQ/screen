-- A registry presence is not an assignment. It permits an authenticated Agent
-- to reappear as pending without restoring a trashed organization record.
CREATE TABLE IF NOT EXISTS gateway_registry_presence (
  gateway_id uuid PRIMARY KEY REFERENCES gateways(id) ON DELETE CASCADE,
  status text NOT NULL CHECK (status IN ('pending','online','offline')),
  last_heartbeat timestamptz NOT NULL DEFAULT now(),
  reappeared_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_gateway_registry_presence_status ON gateway_registry_presence(status,last_heartbeat DESC);
