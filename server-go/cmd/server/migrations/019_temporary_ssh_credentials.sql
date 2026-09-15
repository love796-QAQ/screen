CREATE TABLE temporary_ssh_credentials (
 session_id uuid PRIMARY KEY REFERENCES remote_sessions(id) ON DELETE CASCADE,
 username text NOT NULL,
 auth_type text NOT NULL CHECK (auth_type IN ('password','private_key')),
 secret_ciphertext bytea NOT NULL
);
CREATE FUNCTION cleanup_temporary_ssh_credentials() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status NOT IN ('created','active') THEN
  DELETE FROM temporary_ssh_credentials WHERE session_id=NEW.id;
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER temporary_ssh_credentials_cleanup AFTER UPDATE OF status ON remote_sessions
FOR EACH ROW EXECUTE FUNCTION cleanup_temporary_ssh_credentials();
