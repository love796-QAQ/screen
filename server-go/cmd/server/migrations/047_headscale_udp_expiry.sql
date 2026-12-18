ALTER TABLE headscale_device_grants
 DROP CONSTRAINT headscale_device_grants_service_kind_check,
 ADD CONSTRAINT headscale_device_grants_service_kind_check CHECK(service_kind IN ('web','ssh','tcp','udp')),
 ADD COLUMN expires_at timestamptz;
CREATE INDEX headscale_device_grants_expiry ON headscale_device_grants(expires_at) WHERE expires_at IS NOT NULL;
