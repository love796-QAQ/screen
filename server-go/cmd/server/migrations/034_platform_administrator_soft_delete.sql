-- Keep foreign-key-backed audit and operational history while deleting access.
ALTER TABLE users ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
CREATE INDEX IF NOT EXISTS idx_users_active_username ON users(username) WHERE deleted_at IS NULL;
