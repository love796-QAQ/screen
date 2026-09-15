-- Opt-in PostgreSQL regression fixture for migration 030. Run it against a
-- database initialized through migration 029, from this scripts directory:
--   psql "$TEST_TENANT_DATABASE_URL" -v ON_ERROR_STOP=1 -f test-030-safe-defaults.sql
BEGIN;

DO $$
DECLARE
  school_id uuid;
  exact_operator uuid;
  exact_readonly uuid;
  renamed_operator uuid;
  extra_operator uuid;
  short_operator uuid;
  scoped_operator uuid;
  custom_operator uuid;
  action_name text;
  old_operator text[] := ARRAY['organization.read','department.read','gateway.read','gateway.scan','device.read','session.read','session.create','session.use','web_request','ssh_terminal','sftp_list','sftp_download','sftp_upload','sftp_delete','gateway.ssh','device.settings.manage','gateway.settings.manage','ssh.identity.read','ssh.identity.manage','audit.read'];
  old_readonly text[] := ARRAY['organization.read','department.read','gateway.read','device.read','session.read','ssh.identity.read','audit.read'];
BEGIN
  INSERT INTO schools(name) VALUES ('migration-030-fixture') RETURNING id INTO school_id;
  INSERT INTO organization_roles(school_id,name,system_key) VALUES (school_id,'Operator','operator') RETURNING id INTO exact_operator;
  INSERT INTO organization_roles(school_id,name,system_key) VALUES (school_id,'Read only','readonly') RETURNING id INTO exact_readonly;
  INSERT INTO organization_roles(school_id,name,system_key) VALUES (school_id,'Operator renamed','operator') RETURNING id INTO renamed_operator;
  INSERT INTO organization_roles(school_id,name,system_key) VALUES (school_id,'Custom operator','custom_operator') RETURNING id INTO custom_operator;
  INSERT INTO organization_roles(school_id,name,system_key) VALUES (school_id,'Operator with extra','operator') RETURNING id INTO extra_operator;
  INSERT INTO organization_roles(school_id,name,system_key) VALUES (school_id,'Operator short','operator') RETURNING id INTO short_operator;
  INSERT INTO organization_roles(school_id,name,system_key) VALUES (school_id,'Operator scoped','operator') RETURNING id INTO scoped_operator;
  FOREACH action_name IN ARRAY old_operator LOOP
    INSERT INTO organization_role_permissions VALUES (exact_operator,action_name,'organization');
    INSERT INTO organization_role_permissions VALUES (renamed_operator,action_name,'organization');
    INSERT INTO organization_role_permissions VALUES (custom_operator,action_name,'organization');
    INSERT INTO organization_role_permissions VALUES (extra_operator,action_name,'organization');
    INSERT INTO organization_role_permissions VALUES (scoped_operator,action_name,CASE WHEN action_name='gateway.scan' THEN 'subtree' ELSE 'organization' END);
    IF action_name <> 'audit.read' THEN
      INSERT INTO organization_role_permissions VALUES (short_operator,action_name,'organization');
    END IF;
  END LOOP;
  INSERT INTO organization_role_permissions VALUES (extra_operator,'custom.action','organization');
  FOREACH action_name IN ARRAY old_readonly LOOP
    INSERT INTO organization_role_permissions VALUES (exact_readonly,action_name,'organization');
  END LOOP;
END $$;

\i /tmp/030_builtin_role_safe_defaults.sql

DO $$
DECLARE
  fixture_school uuid;
  tested_role uuid;
BEGIN
  SELECT id INTO fixture_school FROM schools WHERE name='migration-030-fixture';
  SELECT id INTO tested_role FROM organization_roles WHERE school_id=fixture_school AND system_key='operator' AND name='Operator';
  IF (SELECT count(*) FROM organization_role_permissions WHERE role_id=tested_role AND scope='subtree') <> 18
     OR EXISTS(SELECT 1 FROM organization_role_permissions WHERE role_id=tested_role AND scope<>'subtree') THEN RAISE EXCEPTION 'exact operator did not become 18 subtree permissions'; END IF;
  SELECT id INTO tested_role FROM organization_roles WHERE school_id=fixture_school AND system_key='readonly' AND name='Read only';
  IF (SELECT count(*) FROM organization_role_permissions WHERE role_id=tested_role AND scope='subtree') <> 6
     OR EXISTS(SELECT 1 FROM organization_role_permissions WHERE role_id=tested_role AND scope<>'subtree') THEN RAISE EXCEPTION 'exact readonly did not become 6 subtree permissions'; END IF;
  FOR tested_role IN SELECT id FROM organization_roles WHERE school_id=fixture_school AND name IN ('Operator renamed','Operator with extra','Operator short','Operator scoped') LOOP
    IF NOT EXISTS(SELECT 1 FROM organization_role_permissions WHERE role_id=tested_role AND scope='organization') THEN RAISE EXCEPTION 'customized role % unexpectedly migrated', tested_role; END IF;
  END LOOP;
  SELECT id INTO tested_role FROM organization_roles WHERE school_id=fixture_school AND system_key='custom_operator';
  IF (SELECT count(*) FROM organization_role_permissions WHERE role_id=tested_role) <> 20
     OR EXISTS(SELECT 1 FROM organization_role_permissions WHERE role_id=tested_role AND scope<>'organization') THEN RAISE EXCEPTION 'different system key unexpectedly migrated'; END IF;
END $$;
ROLLBACK;
