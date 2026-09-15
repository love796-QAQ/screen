ALTER TABLE devices ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT 'online';
ALTER TABLE devices ADD COLUMN IF NOT EXISTS status_changed_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE devices DROP CONSTRAINT IF EXISTS devices_status_check;
ALTER TABLE devices ADD CONSTRAINT devices_status_check CHECK (status IN ('online','offline'));
ALTER TABLE network_scan_tasks ADD COLUMN IF NOT EXISTS scope cidr;
CREATE INDEX IF NOT EXISTS idx_devices_gateway_status ON devices(gateway_id,status,last_seen_at DESC);