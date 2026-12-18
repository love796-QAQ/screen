CREATE TABLE gateway_headscale_nodes (
    gateway_db_id uuid REFERENCES gateways(id) ON DELETE CASCADE,
    origin text NOT NULL,
    preauth_key_id text NOT NULL,
    preauth_expires_at timestamptz NOT NULL,
    node_id text,
    machine_key text,
    PRIMARY KEY (gateway_db_id, origin),
    UNIQUE (origin, preauth_key_id),
    UNIQUE (origin, node_id),
    UNIQUE (origin, machine_key)
);
