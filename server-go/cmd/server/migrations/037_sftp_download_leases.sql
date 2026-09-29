ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS detached_at timestamptz;
CREATE TABLE IF NOT EXISTS sftp_download_leases (
 lease_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 session_id uuid NOT NULL REFERENCES remote_sessions(id) ON DELETE CASCADE,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL DEFAULT now()+interval '1 hour'
);
CREATE INDEX IF NOT EXISTS idx_sftp_download_leases_session_expiry ON sftp_download_leases(session_id,expires_at);
