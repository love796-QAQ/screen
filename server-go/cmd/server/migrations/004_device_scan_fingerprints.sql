ALTER TABLE devices ADD COLUMN IF NOT EXISTS http_title text;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS http_server text;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS redirect_location text;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS ssh_banner text;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS https_cert_subject text;