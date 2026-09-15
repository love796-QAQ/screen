-- A deletion batch distinguishes one recursive organization trash operation
-- from an independently suspended or deleted child.  Restore is allowed to
-- revive only rows carrying the exact batch token.
ALTER TABLE schools ADD COLUMN IF NOT EXISTS trash_batch uuid;
ALTER TABLE canteens ADD COLUMN IF NOT EXISTS trash_batch uuid;
ALTER TABLE organization_memberships ADD COLUMN IF NOT EXISTS trash_batch uuid;
ALTER TABLE organization_roles ADD COLUMN IF NOT EXISTS trash_batch uuid;
ALTER TABLE ssh_identities ADD COLUMN IF NOT EXISTS trash_batch uuid;
CREATE INDEX IF NOT EXISTS idx_schools_trash_batch ON schools(trash_batch) WHERE deleted_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_canteens_trash_batch ON canteens(trash_batch) WHERE deleted_at IS NOT NULL;
