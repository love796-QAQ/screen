CREATE TABLE headscale_subnet_grants (
 client_id uuid NOT NULL REFERENCES headscale_client_enrollments(id) ON DELETE CASCADE,
 provider_id uuid NOT NULL REFERENCES headscale_client_enrollments(id) ON DELETE CASCADE,
 prefix text NOT NULL,
 PRIMARY KEY(client_id,provider_id,prefix),
 CHECK(client_id<>provider_id)
);
CREATE OR REPLACE FUNCTION revoke_client_shares() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE device_shares SET revoked_at=now()
 WHERE client_id=OLD.id AND revoked_at IS NULL AND
 (NEW.revoked_at IS NOT NULL OR NEW.application_state IS DISTINCT FROM 'registered'
 OR NEW.node_id IS DISTINCT FROM OLD.node_id OR NEW.machine_key IS DISTINCT FROM OLD.machine_key);
 IF NEW.revoked_at IS NOT NULL OR NEW.application_state IS DISTINCT FROM 'registered'
 OR NEW.node_id IS DISTINCT FROM OLD.node_id OR NEW.machine_key IS DISTINCT FROM OLD.machine_key THEN
   DELETE FROM headscale_subnet_grants WHERE client_id=OLD.id OR provider_id=OLD.id;
 END IF;
 RETURN NEW;
END;
$$;
