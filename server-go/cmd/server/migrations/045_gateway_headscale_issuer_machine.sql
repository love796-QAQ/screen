ALTER TABLE gateway_headscale_nodes
    ADD COLUMN issuer_machine_key text,
    ADD COLUMN recovery_source_key_id text,
    ADD COLUMN recovery_node_id text;
