CREATE TABLE IF NOT EXISTS device_tls_trusts (
  gateway_id uuid NOT NULL REFERENCES gateways(id) ON DELETE CASCADE,
  device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  target_host inet NOT NULL,
  target_port integer NOT NULL CHECK(target_port BETWEEN 1 AND 65535),
  fingerprint text NOT NULL CHECK(fingerprint ~ '^[0-9a-f]{64}$'),
  confirmed_by uuid REFERENCES users(id) ON DELETE SET NULL,
  confirmed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(gateway_id,device_id,target_host,target_port)
);
