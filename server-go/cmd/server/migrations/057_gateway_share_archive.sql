-- Retain revoked shares on the old business record when its gateway ID is archived.
ALTER TABLE device_shares DROP CONSTRAINT device_shares_gateway_fkey,
 ADD CONSTRAINT device_shares_gateway_fkey FOREIGN KEY (gateway)
 REFERENCES gateways(gateway_id) ON UPDATE CASCADE ON DELETE CASCADE;
