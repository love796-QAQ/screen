ALTER TABLE network_scan_tasks
  ADD COLUMN IF NOT EXISTS scan_ports integer[] NOT NULL DEFAULT '{}',
  ADD COLUMN IF NOT EXISTS hosts_found integer NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS services_found integer NOT NULL DEFAULT 0;

ALTER TABLE network_scan_tasks
  ADD CONSTRAINT network_scan_tasks_scan_ports_limit
  CHECK (cardinality(scan_ports) <= 32) NOT VALID;

ALTER TABLE network_scan_tasks
  VALIDATE CONSTRAINT network_scan_tasks_scan_ports_limit;
