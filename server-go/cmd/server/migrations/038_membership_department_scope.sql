ALTER TABLE organization_memberships ADD COLUMN access_department_ids uuid[];

-- A NULL array uses the existing departmental and organization-wide grants.
-- An explicit array caps every grant to the selected roots or their subtree.
CREATE FUNCTION tenant_permission_scope_allows(
  membership_school uuid, primary_department uuid, access_departments uuid[],
  permission_scope text, target_department text
) RETURNS boolean LANGUAGE sql STABLE AS $$
  WITH RECURSIVE roots AS (
    SELECT id FROM canteens
    WHERE school_id=membership_school
      AND id=ANY(COALESCE(access_departments, ARRAY[primary_department]))
  ), descendants AS (
    SELECT id FROM roots
    UNION
    SELECT c.id FROM canteens c JOIN descendants d ON c.parent_id=d.id
    WHERE c.school_id=membership_school
  )
  SELECT CASE
    WHEN permission_scope='organization' AND access_departments IS NULL THEN true
    WHEN permission_scope='self_department' THEN EXISTS(SELECT 1 FROM roots WHERE id::text=target_department)
    WHEN permission_scope IN ('subtree','organization') THEN EXISTS(SELECT 1 FROM descendants WHERE id::text=target_department)
    ELSE false
  END
$$;
