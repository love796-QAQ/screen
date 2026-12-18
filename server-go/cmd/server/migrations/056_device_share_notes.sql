ALTER TABLE device_shares ADD COLUMN note text NOT NULL DEFAULT '' CHECK (char_length(note)<=200);
