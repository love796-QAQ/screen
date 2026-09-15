-- Isolated PostgreSQL regression fixture for migration 032.  Run after
-- migrations 001-031 and before migration 032 has been applied.
BEGIN;

DO $$
DECLARE
  school uuid;
  role uuid;
  untouched_role uuid;
BEGIN
  INSERT INTO schools(name) VALUES ('migration-032-fixture') RETURNING id INTO school;
  INSERT INTO organization_roles(school_id,name,default_scope,scope_overrides)
  VALUES (school,'obsolete-actions','subtree','["gateway.operate","gateway.read","sftp_delete"]'::jsonb)
  RETURNING id INTO role;
  INSERT INTO organization_role_permissions(role_id,action,scope) VALUES
    (role,'gateway.operate','organization'),(role,'gateway.read','subtree'),
    (role,'sftp_delete','self_department'),(role,'sftp_remove','organization');

  INSERT INTO organization_roles(school_id,name,default_scope,scope_overrides)
  VALUES (school,'unrelated-actions','organization','["gateway.read"]'::jsonb)
  RETURNING id INTO untouched_role;
  INSERT INTO organization_role_permissions(role_id,action,scope)
  VALUES (untouched_role,'gateway.read','organization');
END $$;

\i /tmp/032_remove_inactive_role_actions.sql

DO $$
DECLARE
  role uuid;
  untouched_role uuid;
  overrides jsonb;
BEGIN
  SELECT id,scope_overrides INTO role,overrides FROM organization_roles WHERE name='obsolete-actions';
  IF overrides <> '["gateway.read"]'::jsonb THEN RAISE EXCEPTION 'obsolete overrides were not removed exactly: %', overrides; END IF;
  IF EXISTS (SELECT 1 FROM organization_role_permissions WHERE role_id=role AND action IN ('gateway.operate','sftp_delete')) THEN RAISE EXCEPTION 'inactive action tuple remains'; END IF;
  IF NOT EXISTS (SELECT 1 FROM organization_role_permissions WHERE role_id=role AND action='gateway.read' AND scope='subtree') THEN RAISE EXCEPTION 'gateway.read scope changed'; END IF;
  IF NOT EXISTS (SELECT 1 FROM organization_role_permissions WHERE role_id=role AND action='sftp_remove' AND scope='organization') THEN RAISE EXCEPTION 'sftp_remove scope changed or was lost'; END IF;
  SELECT id INTO untouched_role FROM organization_roles WHERE name='unrelated-actions';
  IF (SELECT scope_overrides FROM organization_roles WHERE id=untouched_role) <> '["gateway.read"]'::jsonb OR NOT EXISTS (SELECT 1 FROM organization_role_permissions WHERE role_id=untouched_role AND action='gateway.read' AND scope='organization') THEN RAISE EXCEPTION 'unrelated role changed'; END IF;
END $$;

ROLLBACK;
