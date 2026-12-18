ALTER TABLE headscale_client_enrollments
 ADD COLUMN device_name text NOT NULL DEFAULT '',
 ADD COLUMN application_state text,
 ADD COLUMN auth_cipher bytea,
 ADD COLUMN auth_hash text,
 ADD COLUMN decided_at timestamptz,
 ADD CONSTRAINT headscale_application_state CHECK (application_state IS NULL OR application_state IN ('pending','registered','rejected','cancelled','revoked')),
 ADD CONSTRAINT headscale_pending_secret CHECK (application_state IS DISTINCT FROM 'pending' OR (auth_cipher IS NOT NULL AND auth_hash IS NOT NULL));
CREATE UNIQUE INDEX headscale_pending_auth_unique ON headscale_client_enrollments(origin,auth_hash) WHERE application_state='pending';
