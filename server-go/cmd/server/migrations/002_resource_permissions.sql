ALTER TABLE users ADD COLUMN IF NOT EXISTS disabled boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN IF NOT EXISTS auth_version integer NOT NULL DEFAULT 1;
ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS device_id uuid REFERENCES devices(id) ON DELETE SET NULL;
ALTER TABLE network_scan_tasks ADD COLUMN IF NOT EXISTS user_id uuid REFERENCES users(id);
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS target_user_id uuid;

CREATE TABLE user_school_permissions (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  school_id uuid NOT NULL REFERENCES schools(id) ON DELETE CASCADE,
  PRIMARY KEY(user_id,school_id)
);
CREATE TABLE user_canteen_permissions (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  canteen_id uuid NOT NULL REFERENCES canteens(id) ON DELETE CASCADE,
  PRIMARY KEY(user_id,canteen_id)
);
CREATE TABLE user_gateway_permissions (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  gateway_id uuid NOT NULL REFERENCES gateways(id) ON DELETE CASCADE,
  PRIMARY KEY(user_id,gateway_id)
);
CREATE TABLE user_device_permissions (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  device_id uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  PRIMARY KEY(user_id,device_id)
);

CREATE FUNCTION ops_is_admin(who uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM users WHERE id=who AND NOT disabled AND role='admin')
$$;

CREATE FUNCTION ops_can_operate_gateway(who uuid, target uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM users u CROSS JOIN gateways g LEFT JOIN canteens c ON c.id=g.canteen_id
    WHERE u.id=who AND NOT u.disabled AND g.id=target AND (
      u.role='admin'
      OR EXISTS(SELECT 1 FROM user_school_permissions p WHERE p.user_id=who AND p.school_id=c.school_id)
      OR EXISTS(SELECT 1 FROM user_canteen_permissions p WHERE p.user_id=who AND p.canteen_id=g.canteen_id)
      OR EXISTS(SELECT 1 FROM user_gateway_permissions p WHERE p.user_id=who AND p.gateway_id=g.id)
    ))
$$;

CREATE FUNCTION ops_can_access_device(who uuid, target uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM devices d JOIN users u ON u.id=who AND NOT u.disabled WHERE d.id=target AND (
    ops_can_operate_gateway(who,d.gateway_id)
    OR EXISTS(SELECT 1 FROM user_device_permissions p WHERE p.user_id=who AND p.device_id=d.id)
  ))
$$;

CREATE FUNCTION ops_can_view_gateway(who uuid, target uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT ops_can_operate_gateway(who,target) OR EXISTS(
    SELECT 1 FROM user_device_permissions p JOIN devices d ON d.id=p.device_id JOIN users u ON u.id=p.user_id
    WHERE p.user_id=who AND NOT u.disabled AND d.gateway_id=target)
$$;

CREATE FUNCTION ops_can_view_canteen(who uuid, target uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM canteens c JOIN users u ON u.id=who AND NOT u.disabled WHERE c.id=target AND (
    u.role='admin'
    OR EXISTS(SELECT 1 FROM user_school_permissions p WHERE p.user_id=who AND p.school_id=c.school_id)
    OR EXISTS(SELECT 1 FROM user_canteen_permissions p WHERE p.user_id=who AND p.canteen_id=c.id)
    OR EXISTS(SELECT 1 FROM gateways g WHERE g.canteen_id=c.id AND ops_can_view_gateway(who,g.id))
  ))
$$;

CREATE FUNCTION ops_can_view_school(who uuid, target uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM schools s JOIN users u ON u.id=who AND NOT u.disabled WHERE s.id=target AND (
    u.role='admin'
    OR EXISTS(SELECT 1 FROM user_school_permissions p WHERE p.user_id=who AND p.school_id=s.id)
    OR EXISTS(SELECT 1 FROM canteens c WHERE c.school_id=s.id AND ops_can_view_canteen(who,c.id))
  ))
$$;

CREATE FUNCTION ops_can_access_session(who uuid, target uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM remote_sessions s WHERE s.id=target AND (
    ops_is_admin(who) OR (s.user_id=who AND (
      (s.device_id IS NULL AND ops_can_operate_gateway(who,s.gateway_id))
      OR (s.device_id IS NOT NULL AND ops_can_access_device(who,s.device_id) AND EXISTS(
        SELECT 1 FROM devices d WHERE d.id=s.device_id AND d.gateway_id=s.gateway_id AND host(d.current_ip)=host(s.target_host)
      ))
    ))
  ))
$$;
