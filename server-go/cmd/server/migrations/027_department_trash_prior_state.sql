ALTER TABLE canteens ADD COLUMN IF NOT EXISTS trash_prior_state text CHECK (trash_prior_state IN ('active','suspended'));
