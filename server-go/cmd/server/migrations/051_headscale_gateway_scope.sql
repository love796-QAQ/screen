ALTER TABLE headscale_client_enrollments ADD COLUMN gateway_scope text NOT NULL DEFAULT ''
 CHECK (gateway_scope IN ('','all','mesh'));
