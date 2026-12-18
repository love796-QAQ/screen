CREATE TABLE device_shares (
 id text PRIMARY KEY,
 gateway text NOT NULL REFERENCES gateways(gateway_id) ON DELETE CASCADE,
 department uuid NOT NULL,
 gateway_key text NOT NULL,
 owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 owner_version integer NOT NULL,
 target text NOT NULL,
 web_addr text,
 web_port integer NOT NULL,
 web_tls boolean NOT NULL,
 ssh_port integer NOT NULL,
 secret_hash text NOT NULL,
 web_hash text NOT NULL,
 expires_at timestamptz,
 revoked_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX device_shares_web_addr ON device_shares(web_addr) WHERE revoked_at IS NULL;
CREATE INDEX device_shares_gateway ON device_shares(gateway) WHERE revoked_at IS NULL;

-- A previous link must never reactivate after a gateway is detached and rebound.
CREATE FUNCTION revoke_rebound_shares() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE device_shares SET revoked_at=now() WHERE gateway=OLD.gateway_id AND revoked_at IS NULL;
 RETURN NEW;
END;
$$;
CREATE TRIGGER revoke_rebound_shares AFTER UPDATE OF canteen_id,public_key,deleted_at ON gateways
 FOR EACH ROW WHEN (OLD.canteen_id IS DISTINCT FROM NEW.canteen_id OR OLD.public_key IS DISTINCT FROM NEW.public_key OR NEW.deleted_at IS NOT NULL)
 EXECUTE FUNCTION revoke_rebound_shares();
