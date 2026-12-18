-- Never reuse a site after deletion: stale routes must not identify a new school.
ALTER TABLE gateway_headscale_nodes ADD COLUMN via_site integer GENERATED ALWAYS AS IDENTITY (MAXVALUE 65535) UNIQUE;
CREATE TABLE headscale_device_grants (
 client_id uuid NOT NULL REFERENCES headscale_client_enrollments(id) ON DELETE CASCADE,
 device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
 gateway_db_id uuid NOT NULL REFERENCES gateways(id) ON DELETE CASCADE,
 service_kind text NOT NULL CHECK(service_kind IN ('web','ssh','tcp')),
 target_ip inet NOT NULL,
 target_port integer NOT NULL CHECK(target_port BETWEEN 1 AND 65535),
 PRIMARY KEY(client_id,device_id,service_kind,target_port)
);
INSERT INTO headscale_device_grants
 SELECT p.client_id,m.device_id,m.gateway_db_id,m.service_kind,m.target_ip,m.target_port
 FROM headscale_client_lan_grants p JOIN headscale_lan_mappings m ON p.mapping_id=m.id
 WHERE m.retired_at IS NULL AND m.device_id IS NOT NULL AND m.gateway_db_id IS NOT NULL;
DROP TABLE headscale_client_lan_grants,headscale_lan_mappings;
ALTER TABLE headscale_client_gateway_grants DROP CONSTRAINT headscale_client_gateway_grants_port_check,
 ADD CHECK(port BETWEEN 1 AND 65535);
