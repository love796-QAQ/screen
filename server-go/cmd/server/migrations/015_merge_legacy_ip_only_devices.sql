-- Before MAC-aware discovery was introduced, one host could be persisted once
-- per open port.  Merge those old MAC-less rows into the current Gateway-local
-- MAC identity at the same IP.  Every dependent operational record follows the
-- canonical device, so a saved permission, SSH setting or audit history is not
-- silently discarded during the cleanup.
DO $$
DECLARE
  pair record;
BEGIN
  FOR pair IN
    SELECT stale.id AS stale_id, canonical.id AS canonical_id
    FROM devices AS stale
    CROSS JOIN LATERAL (
      SELECT current.id
      FROM devices AS current
      WHERE current.gateway_id = stale.gateway_id
        AND current.current_ip = stale.current_ip
        AND current.mac IS NOT NULL
      ORDER BY current.last_seen_at DESC, current.id
      LIMIT 1
    ) AS canonical
    WHERE stale.mac IS NULL
  LOOP
    -- A user can have at most one direct grant per device.
    DELETE FROM user_device_permissions AS stale_permission
    USING user_device_permissions AS canonical_permission
    WHERE stale_permission.device_id = pair.stale_id
      AND canonical_permission.device_id = pair.canonical_id
      AND stale_permission.user_id = canonical_permission.user_id;
    UPDATE user_device_permissions SET device_id = pair.canonical_id
    WHERE device_id = pair.stale_id;

    UPDATE remote_sessions SET device_id = pair.canonical_id
    WHERE device_id = pair.stale_id;
    UPDATE device_ip_history SET device_id = pair.canonical_id
    WHERE device_id = pair.stale_id;
    UPDATE device_discovery_events SET device_id = pair.canonical_id
    WHERE device_id = pair.stale_id;

    -- Preserve only one row for a discovered service's unique key.
    DELETE FROM device_discovered_services AS stale_service
    USING device_discovered_services AS canonical_service
    WHERE stale_service.device_id = pair.stale_id
      AND canonical_service.device_id = pair.canonical_id
      AND stale_service.service_kind = canonical_service.service_kind
      AND stale_service.protocol = canonical_service.protocol
      AND stale_service.port = canonical_service.port;
    UPDATE device_discovered_services SET device_id = pair.canonical_id
    WHERE device_id = pair.stale_id;

    -- A device can have at most one SSH setting. Prefer the canonical setting
    -- when both rows have one; otherwise retain the old setting.
    DELETE FROM ssh_connection_settings AS stale_setting
    USING ssh_connection_settings AS canonical_setting
    WHERE stale_setting.device_id = pair.stale_id
      AND canonical_setting.device_id = pair.canonical_id;
    UPDATE ssh_connection_settings SET device_id = pair.canonical_id
    WHERE device_id = pair.stale_id;

    DELETE FROM devices WHERE id = pair.stale_id;
  END LOOP;
END $$;
