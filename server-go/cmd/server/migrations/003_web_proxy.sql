ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS protocol text NOT NULL DEFAULT 'http' CHECK(protocol IN ('http','https'));
ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS tls_fingerprint text NOT NULL DEFAULT '';
