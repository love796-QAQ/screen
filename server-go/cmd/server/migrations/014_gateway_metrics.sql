ALTER TABLE gateways
  ADD COLUMN IF NOT EXISTS uptime_seconds bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS cpu_percent double precision NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS memory_total_bytes bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS memory_used_bytes bigint NOT NULL DEFAULT 0;
