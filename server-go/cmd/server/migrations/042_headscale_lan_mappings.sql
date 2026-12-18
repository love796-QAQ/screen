-- Retired listeners remain reserved so an old policy cannot reach a new target.
CREATE TABLE headscale_lan_mappings (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    gateway_db_id uuid REFERENCES gateways(id) ON DELETE SET NULL,
    gateway_key text NOT NULL,
    device_id uuid REFERENCES devices(id) ON DELETE SET NULL,
    service_kind text NOT NULL CHECK (service_kind IN ('web','ssh','tcp')),
    target_ip inet NOT NULL,
    target_port integer NOT NULL CHECK (target_port BETWEEN 1 AND 65535),
    listen_port integer NOT NULL CHECK (listen_port BETWEEN 20000 AND 39999),
    retired_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (gateway_key,listen_port)
);
CREATE UNIQUE INDEX headscale_lan_mappings_active_device_service
    ON headscale_lan_mappings(device_id,service_kind,target_port) WHERE retired_at IS NULL;
CREATE TABLE headscale_client_lan_grants (
    client_id uuid NOT NULL REFERENCES headscale_client_enrollments(id) ON DELETE CASCADE,
    mapping_id uuid NOT NULL REFERENCES headscale_lan_mappings(id) ON DELETE CASCADE,
    PRIMARY KEY (client_id,mapping_id)
);
