-- Scan-created rows are discovery records until an administrator explicitly
-- adds them to the fixed device ledger.  Do not infer historic ownership.
ALTER TABLE devices ADD COLUMN IF NOT EXISTS is_fixed boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS idx_devices_gateway_fixed_status ON devices(gateway_id,is_fixed,status,last_seen_at DESC);
