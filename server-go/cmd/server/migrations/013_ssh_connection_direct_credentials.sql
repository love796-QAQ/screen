ALTER TABLE ssh_connection_settings ALTER COLUMN identity_id DROP NOT NULL;
ALTER TABLE ssh_connection_settings ADD COLUMN IF NOT EXISTS direct_username text;
ALTER TABLE ssh_connection_settings ADD COLUMN IF NOT EXISTS direct_auth_type text;
ALTER TABLE ssh_connection_settings ADD COLUMN IF NOT EXISTS direct_secret_ciphertext bytea;
ALTER TABLE ssh_connection_settings DROP CONSTRAINT IF EXISTS ssh_connection_settings_credential_check;
ALTER TABLE ssh_connection_settings ADD CONSTRAINT ssh_connection_settings_credential_check CHECK (
  (identity_id IS NOT NULL AND direct_username IS NULL AND direct_auth_type IS NULL AND direct_secret_ciphertext IS NULL)
  OR
  (identity_id IS NULL AND length(btrim(COALESCE(direct_username,''))) BETWEEN 1 AND 256
   AND direct_auth_type IN ('password','private_key') AND direct_secret_ciphertext IS NOT NULL)
);
