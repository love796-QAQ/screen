ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS login_token_hash text;
ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS attachment_id uuid;
-- Existing sessions cannot be associated safely with a particular login.
UPDATE remote_sessions SET status='closed',ended_at=now()
 WHERE login_token_hash IS NULL AND status IN ('created','active');
CREATE INDEX IF NOT EXISTS idx_remote_sessions_login_token_active
 ON remote_sessions(login_token_hash) WHERE status IN ('created','active');
