-- Agent-reported network is informational only. Authorization remains solely
-- in gateway_allowed_networks and is never changed by register or heartbeat.
ALTER TABLE gateways ADD COLUMN IF NOT EXISTS reported_lan_cidr cidr;
