-- Service discovery is evidence, while these flags are an operator decision.
-- Existing rows retain their effective behaviour without inventing a service
-- for devices which have never had a corresponding port.
ALTER TABLE devices ADD COLUMN IF NOT EXISTS web_enabled boolean;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS ssh_enabled boolean;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS ssh_settings_manual boolean NOT NULL DEFAULT false;

UPDATE devices SET web_enabled = (COALESCE(web_port, 0) > 0) WHERE web_enabled IS NULL;
UPDATE devices SET ssh_enabled = (COALESCE(ssh_port, 0) > 0) WHERE ssh_enabled IS NULL;

ALTER TABLE devices ALTER COLUMN web_enabled SET NOT NULL;
ALTER TABLE devices ALTER COLUMN ssh_enabled SET NOT NULL;
ALTER TABLE devices ALTER COLUMN web_enabled SET DEFAULT false;
ALTER TABLE devices ALTER COLUMN ssh_enabled SET DEFAULT false;
