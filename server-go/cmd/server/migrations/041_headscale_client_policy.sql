CREATE TABLE headscale_client_gateway_grants (
    client_id uuid REFERENCES headscale_client_enrollments(id) ON DELETE CASCADE,
    gateway_db_id uuid REFERENCES gateways(id) ON DELETE CASCADE,
    port integer NOT NULL CHECK (port = 22),
    PRIMARY KEY (client_id, gateway_db_id, port)
);

CREATE TABLE headscale_client_policy_state (
    origin text PRIMARY KEY,
    applied_sha256 text NOT NULL DEFAULT '',
    pending_sha256 text NOT NULL DEFAULT '',
    checked_at timestamptz,
    verified_at timestamptz,
    active_grants integer NOT NULL DEFAULT 0,
    last_error text NOT NULL DEFAULT ''
);
