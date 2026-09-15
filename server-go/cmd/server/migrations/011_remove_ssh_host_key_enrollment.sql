-- A bound Gateway's enrolled Agent key authenticates the Server-to-Gateway
-- tunnel. SSH target host-key enrollment is intentionally not part of this
-- platform's connection workflow.
DROP TABLE IF EXISTS gateway_temporary_ssh_host_keys;
DROP TABLE IF EXISTS device_ssh_host_keys;
DROP TABLE IF EXISTS user_gateway_self_permissions;
ALTER TABLE gateways DROP COLUMN IF EXISTS ssh_host_key_fingerprint;
DROP FUNCTION IF EXISTS ops_can_access_gateway_self(uuid,uuid);

CREATE OR REPLACE FUNCTION ops_can_access_session(who uuid, target uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM remote_sessions s WHERE s.id=target AND (
    ops_is_admin(who) OR (s.user_id=who AND (
      (s.device_id IS NULL AND ops_can_operate_gateway(who,s.gateway_id))
      OR (s.device_id IS NOT NULL AND ops_can_access_device(who,s.device_id) AND EXISTS(
        SELECT 1 FROM devices d WHERE d.id=s.device_id AND d.gateway_id=s.gateway_id AND host(d.current_ip)=host(s.target_host)
      ))
    ))
  ))
$$;
