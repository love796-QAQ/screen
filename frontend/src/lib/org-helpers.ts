import type { Department, Organization, TrashItem } from '@/types/api';

// Compare with the values shown when the editor opened, even if a background
// refresh has since brought in another administrator's changes.
export function buildDirectoryPatch(
  original: Pick<Organization, 'name' | 'state'>,
  name: string,
  state: 'active' | 'suspended',
) {
  const initialState = original.state === 'suspended' ? 'suspended' : 'active';
  return {
    ...(name.trim() !== original.name ? { name: name.trim() } : {}),
    ...(state !== initialState ? { state } : {}),
  };
}

export function isDepartmentAssignable(dept: Pick<Department, 'state' | 'effectiveActive' | 'deletedAt'>) {
  return !dept.deletedAt && (!dept.state || dept.state === 'active') && dept.effectiveActive !== false;
}

export function departmentOptionLabel(dept: Department) {
  if (isDepartmentAssignable(dept)) return dept.name;
  return dept.name + (dept.state === 'active' ? '（上级已暂停）' : '（已暂停）');
}

export function isOrganizationActive(org: Pick<Organization, 'state' | 'active'>): boolean {
  return org.state !== 'suspended' && org.state !== 'disabled' && org.active !== false;
}

export function pickActiveOrganizationId(
  activeOrgs: Organization[],
  current: string,
  urlOrg: string | null,
  savedOrg: string | null,
): string {
  if (activeOrgs.length === 0) return '';
  if (current && activeOrgs.some((o) => o.id === current)) return current;
  if (urlOrg && activeOrgs.some((o) => o.id === urlOrg)) return urlOrg;
  if (savedOrg && activeOrgs.some((o) => o.id === savedOrg)) return savedOrg;
  const explicitActive = activeOrgs.find((o) => o.active);
  return explicitActive?.id || activeOrgs[0]?.id || '';
}

export function canActOnOrgTrashItem(
  item: Pick<TrashItem, 'kind'>,
  canManageOrg: boolean,
  isPlatformAdmin: boolean,
): boolean {
  const kind = item.kind || 'department';
  if (kind === 'gateway') return isPlatformAdmin;
  return canManageOrg;
}

export function buildOrgTrashActionRequest(
  activeOrgId: string,
  item: Pick<TrashItem, 'kind' | 'id' | 'gatewayId'>,
  op: 'restore' | 'purge',
): { url: string; method: 'POST' | 'DELETE' } {
  const id = item.id || item.gatewayId || '';
  const kind = item.kind || 'department';
  const method = op === 'restore' ? 'POST' : 'DELETE';
  if (kind === 'gateway') {
    return {
      url: `/api/v1/gateways/${encodeURIComponent(id)}/${op}`,
      method,
    };
  }
  return {
    url: `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/trash/${encodeURIComponent(kind)}/${encodeURIComponent(id)}/${op}`,
    method,
  };
}
