ALTER TABLE gateways ADD COLUMN IF NOT EXISTS trash_batch uuid;
CREATE INDEX IF NOT EXISTS idx_gateways_trash_batch ON gateways(trash_batch) WHERE deleted_at IS NOT NULL;
