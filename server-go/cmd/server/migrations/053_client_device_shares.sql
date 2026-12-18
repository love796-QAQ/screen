ALTER TABLE device_shares
 ALTER COLUMN gateway DROP NOT NULL,
 ALTER COLUMN department DROP NOT NULL,
 ALTER COLUMN gateway_key DROP NOT NULL,
 ADD COLUMN client_id uuid REFERENCES headscale_client_enrollments(id) ON DELETE CASCADE,
 ADD COLUMN client_node text,
 ADD COLUMN client_key text,
 ADD COLUMN subnet text NOT NULL DEFAULT '',
 ADD CONSTRAINT share_target_owner CHECK (
 (gateway IS NOT NULL AND department IS NOT NULL AND gateway_key IS NOT NULL AND client_id IS NULL AND subnet='')
 OR (gateway IS NULL AND client_id IS NOT NULL AND client_node IS NOT NULL AND client_key IS NOT NULL));
CREATE INDEX device_shares_client ON device_shares(client_id,subnet) WHERE revoked_at IS NULL;

CREATE FUNCTION revoke_client_shares() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE device_shares SET revoked_at=now()
 WHERE client_id=OLD.id AND revoked_at IS NULL AND
 (NEW.revoked_at IS NOT NULL OR NEW.application_state IS DISTINCT FROM 'registered'
 OR NEW.node_id IS DISTINCT FROM OLD.node_id OR NEW.machine_key IS DISTINCT FROM OLD.machine_key
 OR (subnet<>'' AND NEW.gateway_scope<>'mesh'));
 RETURN NEW;
END;
$$;
CREATE TRIGGER revoke_client_shares AFTER UPDATE OF revoked_at,application_state,node_id,machine_key,gateway_scope
 ON headscale_client_enrollments FOR EACH ROW EXECUTE FUNCTION revoke_client_shares();
