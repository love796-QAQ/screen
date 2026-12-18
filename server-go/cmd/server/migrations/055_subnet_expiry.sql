ALTER TABLE headscale_subnet_grants ADD COLUMN expires_at timestamptz;
CREATE INDEX headscale_subnet_grants_expiry ON headscale_subnet_grants(expires_at) WHERE expires_at IS NOT NULL;
