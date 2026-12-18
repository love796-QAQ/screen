ALTER TABLE headscale_client_gateway_grants
    DROP CONSTRAINT headscale_client_gateway_grants_port_check,
    ADD CONSTRAINT headscale_client_gateway_grants_port_check
    CHECK (port BETWEEN 1 AND 65535 AND port NOT BETWEEN 20000 AND 39999);
