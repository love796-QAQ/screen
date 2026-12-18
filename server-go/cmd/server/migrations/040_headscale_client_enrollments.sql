CREATE TABLE headscale_client_enrollments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    origin text NOT NULL,
    user_id uuid NOT NULL REFERENCES users(id),
    preauth_key_id text,
    preauth_expires_at timestamptz,
    node_id text,
    machine_key text,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (origin, preauth_key_id),
    UNIQUE (origin, node_id),
    UNIQUE (origin, machine_key),
    CHECK ((preauth_key_id IS NULL) = (preauth_expires_at IS NULL)),
    CHECK ((node_id IS NULL) = (machine_key IS NULL))
);

CREATE INDEX headscale_client_enrollments_owner_idx ON headscale_client_enrollments (origin, user_id);
