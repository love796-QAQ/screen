ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS ended_at timestamptz;
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS session_id uuid;
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS action text;
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS outcome text;
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS started_at timestamptz;
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS ended_at timestamptz;
CREATE INDEX IF NOT EXISTS idx_sessions_user_created ON remote_sessions(user_id,created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_session ON audit_logs(session_id);
CREATE INDEX IF NOT EXISTS idx_audit_user_created ON audit_logs(user_id,created_at DESC);
