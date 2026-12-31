import type { MyRoleSummary } from '@/types/api';

/**
 * Checks whether the current caller holds an explicit action grant from my-role-summary.
 * Note: This is strictly a UI hint and must not be treated as target-device authorization.
 * - Actions are matched strictly within each {action, scope} tuple without combining across roles.
 * - When accessDepartmentIds is an explicit empty array ([]), department-scoped grants
 *   (self_department, subtree) do not grant department access.
 * - Organization-wide grants and org_admin / platformAdmin follow backend rules; final enforcement is server-side.
 */
export function hasPermissionGrant(
  summary: MyRoleSummary | null,
  action: string,
  isPlatformAdmin: boolean,
): boolean {
  if (isPlatformAdmin || summary?.platformAdmin) return true;
  if (!summary) return false;

  // The backend lets an unrestricted org_admin (accessDepartmentIds=null) act
  // as organization administrator without explicit permission rows, except for
  // the Headscale TCP grants reserved to platform administration.
  if (
    summary.accessDepartmentIds == null &&
    (summary.roles || []).some((role) => role.systemKey === 'org_admin') &&
    action !== 'gateway.headscale_tcp' &&
    action !== 'device.headscale_tcp'
  ) {
    return true;
  }

  const noDepartmentAccess =
    Array.isArray(summary.accessDepartmentIds) && summary.accessDepartmentIds.length === 0;

  const grants = summary.permissionGrants;
  if (!Array.isArray(grants) || grants.length === 0) return false;

  return grants.some((grant) => {
    if (grant.action !== action) return false;
    // These endpoints have no department target. Match tenant_permission_scope_allows.
    if (action === 'organization.manage' || action === 'ssh.identity.read' || action === 'ssh.identity.manage') {
      return grant.scope === 'organization' && summary.accessDepartmentIds == null;
    }
    if (grant.scope === 'organization') return true;
    if (grant.scope === 'self_department' || grant.scope === 'subtree') {
      return !noDepartmentAccess;
    }
    return false;
  });
}
