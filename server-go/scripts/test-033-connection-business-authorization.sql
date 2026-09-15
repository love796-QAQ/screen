BEGIN;
DO $$ DECLARE school uuid; role uuid; gateway uuid; legacy uuid; expired uuid; keep uuid; BEGIN
 INSERT INTO schools(name) VALUES('migration-033-fixture') RETURNING id INTO school;
 INSERT INTO canteens(school_id,name) VALUES(school,'dept') RETURNING id INTO gateway;
 INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES('migration-033-gateway',gateway,'key','online') RETURNING id INTO gateway;
 INSERT INTO organization_roles(school_id,name,scope_overrides) VALUES(school,'role','["session.create","legacy.unknown","session.close"]') RETURNING id INTO role;
 INSERT INTO organization_role_permissions(role_id,action,scope) VALUES(role,'session.create','organization'),(role,'session.read','subtree'),(role,'session.use','organization'),(role,'session.close','self_department'),(role,'ssh_terminal','subtree');
 INSERT INTO remote_sessions(gateway_id,session_type,target_host,target_port,status,expires_at) VALUES(gateway,'ssh','192.0.2.1',22,'created',now()+interval '1 hour') RETURNING id INTO legacy;
 INSERT INTO remote_sessions(gateway_id,session_type,target_host,target_port,status,expires_at) VALUES(gateway,'ssh','192.0.2.2',22,'active',now()-interval '1 hour') RETURNING id INTO expired;
END $$;
\i /tmp/033_connection_business_authorization.sql
INSERT INTO remote_sessions(gateway_id,session_type,target_host,target_port,status,expires_at,access_action)
SELECT g.id,'ssh','192.0.2.3',22,'active',now()+interval '1 hour','ssh_terminal' FROM gateways g WHERE g.gateway_id='migration-033-gateway';
DO $$ DECLARE role uuid; legacy text; expired text; keep text; overrides jsonb; BEGIN
 SELECT id,scope_overrides INTO role,overrides FROM organization_roles WHERE name='role';
 IF overrides <> '["legacy.unknown"]'::jsonb THEN RAISE EXCEPTION 'scope overrides changed incorrectly: %',overrides; END IF;
 IF EXISTS(SELECT 1 FROM organization_role_permissions WHERE role_id=role AND action LIKE 'session.%') THEN RAISE EXCEPTION 'session grant remains'; END IF;
 IF NOT EXISTS(SELECT 1 FROM organization_role_permissions WHERE role_id=role AND action='ssh_terminal') THEN RAISE EXCEPTION 'business grant lost'; END IF;
 SELECT status INTO legacy FROM remote_sessions WHERE target_host='192.0.2.1'; IF legacy <> 'closed' THEN RAISE EXCEPTION 'live legacy row not closed: %',legacy; END IF;
 SELECT status INTO expired FROM remote_sessions WHERE target_host='192.0.2.2'; IF expired <> 'expired' THEN RAISE EXCEPTION 'expired legacy row not expired: %',expired; END IF;
 SELECT status INTO keep FROM remote_sessions WHERE target_host='192.0.2.3'; IF keep <> 'active' THEN RAISE EXCEPTION 'explicit purpose row changed: %',keep; END IF;
END $$;
ROLLBACK;
