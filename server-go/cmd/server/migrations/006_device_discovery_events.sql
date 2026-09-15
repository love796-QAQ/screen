CREATE TABLE IF NOT EXISTS device_discovery_events (
  id bigserial PRIMARY KEY,
  device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  scan_task_id uuid REFERENCES network_scan_tasks(id) ON DELETE SET NULL,
  event_type text NOT NULL CHECK (event_type IN ('discovered','ip_changed','online','offline','web_service_online','ssh_service_online','web_service_offline','ssh_service_offline')),
  old_value jsonb,
  new_value jsonb,
  occurred_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_device_discovery_events_device_time ON device_discovery_events(device_id,occurred_at DESC);

CREATE TABLE IF NOT EXISTS device_discovered_services (
  id bigserial PRIMARY KEY,
  device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  service_kind text NOT NULL CHECK (service_kind IN ('web','ssh')),
  protocol text NOT NULL,
  port integer NOT NULL CHECK (port BETWEEN 1 AND 65535),
  status text NOT NULL DEFAULT 'online' CHECK (status IN ('online','offline')),
  first_seen_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  status_changed_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(device_id,service_kind,protocol,port)
);
CREATE INDEX IF NOT EXISTS idx_device_discovered_services_status ON device_discovered_services(device_id,status,last_seen_at DESC);