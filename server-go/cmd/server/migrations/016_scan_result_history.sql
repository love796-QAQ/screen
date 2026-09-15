-- Immutable per-task network scan snapshots.
CREATE TABLE IF NOT EXISTS network_scan_hosts(
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  scan_task_id uuid NOT NULL REFERENCES network_scan_tasks(id) ON DELETE CASCADE,
  ip inet NOT NULL,
  mac macaddr,
  reachable boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS network_scan_hosts_task_idx ON network_scan_hosts(scan_task_id);
CREATE TABLE IF NOT EXISTS network_scan_services(
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  scan_host_id uuid NOT NULL REFERENCES network_scan_hosts(id) ON DELETE CASCADE,
  port integer NOT NULL,
  protocol text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  http_title text NOT NULL DEFAULT '',
  http_server text NOT NULL DEFAULT '',
  redirect_location text NOT NULL DEFAULT '',
  ssh_banner text NOT NULL DEFAULT '',
  https_cert_subject text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(scan_host_id, port)
);
CREATE INDEX IF NOT EXISTS network_scan_services_host_idx ON network_scan_services(scan_host_id);