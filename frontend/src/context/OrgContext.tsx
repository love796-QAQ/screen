import * as React from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { hasPermissionGrant } from '@/lib/permissions';
import { isOrganizationActive, pickActiveOrganizationId } from '@/lib/org-helpers';
import type { Department, Device, Gateway, HeadscaleClient, MyRoleSummary, Organization } from '@/types/api';
import { useAuth } from './AuthContext';
import { ROLE_LABELS } from '@/lib/labels';

const ORG_STORAGE_KEY = 'remote-ops.active-organization';
const EMPTY_ORGS: Organization[] = [];
const EMPTY_DEPTS: Department[] = [];
const EMPTY_GWS: Gateway[] = [];
const EMPTY_DEVS: Device[] = [];
const EMPTY_CLIENTS: HeadscaleClient[] = [];

interface OrgContextValue {
  organizations: Organization[];
  allOrganizations: Organization[];
  activeOrgId: string;
  activeOrg: Organization | null;
  departments: Department[];
  gateways: Gateway[];
  devices: Device[];
  meshClients: HeadscaleClient[];
  roleSummary: MyRoleSummary | null;
  roleLoading: boolean;
  canGrant: (action: string) => boolean;
  myRoleLabel: string;
  orgSwitchNonce: number;
  loading: boolean;
  initialLoading: boolean;
  gatewaysError: string;
  devicesError: string;
  setActiveOrgId: (id: string) => void;
  refreshAll: () => Promise<void>;
  refreshGateways: () => Promise<void>;
  refreshGatewaysAndDevices: () => Promise<void>;
  refreshMeshClients: () => Promise<void>;
  refreshOrgMeta: () => Promise<void>;
}

const OrgContext = React.createContext<OrgContextValue | null>(null);

function pickOrgId(orgs: Organization[], current: string): string {
  const hashQuery = window.location.hash.includes('?') ? window.location.hash.split('?')[1] : '';
  const urlOrg = new URLSearchParams(hashQuery).get('org');
  let saved: string | null = null;
  try {
    saved = localStorage.getItem(ORG_STORAGE_KEY);
  } catch {
    saved = null;
  }
  return pickActiveOrganizationId(orgs, current, urlOrg, saved);
}

export function OrgProvider({ children }: { children: React.ReactNode }) {
  const { identity, isPlatformAdmin, authState } = useAuth();
  const qc = useQueryClient();
  const userKey = identity?.id || identity?.userId || identity?.username || '';
  const enabled = Boolean(authState.token && userKey);

  const [selectedOrgId, setSelectedOrgId] = React.useState<string>('');
  const [orgSwitchNonce, setOrgSwitchNonce] = React.useState(0);

  // Reset selectedOrgId when logged out
  React.useEffect(() => {
    if (!enabled) {
      setSelectedOrgId('');
    }
  }, [enabled]);

  // 1. Organization directory
  const orgDirQuery = useQuery({
    queryKey: ['org-directory', userKey],
    enabled,
    queryFn: async ({ signal }) => {
      try {
        const data = await apiJSON<Organization[] | { items?: Organization[] }>('/api/v1/organization-directory', {
          signal,
        });
        return unwrapList(data);
      } catch (err) {
        if (err instanceof DOMException && err.name === 'AbortError') throw err;
        try {
          const legacy = await apiJSON<Organization[]>('/api/v1/schools', { signal });
          return unwrapList(legacy);
        } catch (legacyErr) {
          if (legacyErr instanceof DOMException && legacyErr.name === 'AbortError') throw legacyErr;
          return [];
        }
      }
    },
  });

  const allOrganizations = orgDirQuery.data ?? EMPTY_ORGS;
  const organizations = React.useMemo(() => {
    const active = allOrganizations.filter(isOrganizationActive);
    return active.length > 0 ? active : EMPTY_ORGS;
  }, [allOrganizations]);

  // Derive effective activeOrgId cleanly without effect loops
  const activeOrgId = React.useMemo(() => {
    if (!enabled || organizations.length === 0) return '';
    return pickOrgId(organizations, selectedOrgId);
  }, [enabled, organizations, selectedOrgId]);

  React.useEffect(() => {
    if (activeOrgId) {
      try {
        localStorage.setItem(ORG_STORAGE_KEY, activeOrgId);
      } catch {
        // ignore
      }
    }
  }, [activeOrgId]);

  // 2. Departments (org-scoped)
  const deptQuery = useQuery({
    queryKey: ['org', userKey, activeOrgId, 'departments'],
    enabled: enabled && Boolean(activeOrgId),
    queryFn: async ({ signal }) => {
      try {
        const data = await apiJSON<Department[] | { items?: Department[] }>(
          `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/departments`,
          { signal },
        );
        return unwrapList(data);
      } catch (err) {
        if (err instanceof DOMException && err.name === 'AbortError') throw err;
        try {
          const legacy = await apiJSON<Department[]>('/api/v1/canteens', { signal });
          return unwrapList(legacy);
        } catch (legacyErr) {
          if (legacyErr instanceof DOMException && legacyErr.name === 'AbortError') throw legacyErr;
          return [];
        }
      }
    },
  });

  // 3. My role summary (non-platform admins)
  const roleQuery = useQuery({
    queryKey: ['org', userKey, activeOrgId, 'my-role'],
    enabled: enabled && Boolean(activeOrgId) && !isPlatformAdmin,
    queryFn: async ({ signal }) => {
      return await apiJSON<MyRoleSummary>(
        `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/my-role-summary`,
        { signal },
      );
    },
  });

  // 4. Gateways (org-scoped cache key so org switch cancels stale in-flight requests)
  const gatewaysQuery = useQuery<Gateway[]>({
    queryKey: ['org', userKey, activeOrgId, 'gateways'],
    refetchOnWindowFocus: true,
    refetchInterval: (query) => query.state.data?.some((gw) => gw.meshPending) ? 5_000 : false,
    enabled: enabled && Boolean(activeOrgId || !orgDirQuery.isLoading),
    queryFn: async ({ signal }) => {
      const data = await apiJSON<Gateway[]>('/api/v1/gateways', { signal });
      return unwrapList(data);
    },
  });

  // 5. Devices
  const devicesQuery = useQuery({
    queryKey: ['org', userKey, activeOrgId, 'devices'],
    enabled: enabled && Boolean(activeOrgId || !orgDirQuery.isLoading),
    queryFn: async ({ signal }) => {
      const data = await apiJSON<Device[]>('/api/v1/devices', { signal });
      return unwrapList(data);
    },
  });

  // 6. My mesh clients
  const meshClientsQuery = useQuery({
    queryKey: ['me', userKey, 'mesh-clients'],
    enabled,
    queryFn: async ({ signal }) => {
      try {
        const res = await apiJSON<{ clients?: HeadscaleClient[] }>('/api/v1/me/headscale/clients', { signal });
        return Array.isArray(res?.clients) ? res.clients : [];
      } catch (err) {
        if (err instanceof DOMException && err.name === 'AbortError') throw err;
        return [];
      }
    },
  });

  const departments = deptQuery.data ?? EMPTY_DEPTS;
  const gateways = gatewaysQuery.data ?? EMPTY_GWS;
  const devices = devicesQuery.data ?? EMPTY_DEVS;
  const meshClients = meshClientsQuery.data ?? EMPTY_CLIENTS;

  const roleSummary: MyRoleSummary | null = roleQuery.data ?? null;
  const roleLoading = Boolean(
    enabled && !isPlatformAdmin && (orgDirQuery.isLoading || (Boolean(activeOrgId) && roleQuery.isLoading)),
  );

  const canGrant = React.useCallback(
    (action: string) => hasPermissionGrant(roleSummary, action, isPlatformAdmin),
    [roleSummary, isPlatformAdmin],
  );

  const myRoleLabel = React.useMemo(() => {
    if (isPlatformAdmin) return '管理员';
    const roles = roleSummary?.roles;
    if (roles && roles.length > 0) {
      const joined = roles
        .map((r) => (r.systemKey && ROLE_LABELS[r.systemKey]) || r.name || '')
        .filter(Boolean)
        .join('、');
      if (joined) return joined;
    }
    return identity?.role === 'admin' ? '管理员' : '运维人员';
  }, [isPlatformAdmin, roleSummary, identity?.role]);

  const setActiveOrgId = React.useCallback(
    (nextId: string) => {
      if (!nextId || nextId === activeOrgId || !organizations.some((o) => o.id === nextId)) return;
      if (activeOrgId) {
        void qc.cancelQueries({ queryKey: ['org', userKey, activeOrgId] });
      }
      setSelectedOrgId(nextId);
      setOrgSwitchNonce((n) => n + 1);
      try {
        localStorage.setItem(ORG_STORAGE_KEY, nextId);
      } catch {
        // ignore
      }
    },
    [activeOrgId, organizations, qc, userKey],
  );

  const refreshMeshClients = React.useCallback(async () => {
    await qc.invalidateQueries({ queryKey: ['me', userKey, 'mesh-clients'] });
  }, [qc, userKey]);

  const refreshGateways = React.useCallback(
    () => qc.invalidateQueries({ queryKey: ['org', userKey, activeOrgId, 'gateways'] }),
    [qc, userKey, activeOrgId],
  );

  const refreshGatewaysAndDevices = React.useCallback(async () => {
    await Promise.all([
      refreshGateways(),
      qc.invalidateQueries({ queryKey: ['org', userKey, activeOrgId, 'devices'] }),
    ]);
  }, [qc, userKey, activeOrgId, refreshGateways]);

  const refreshOrgMeta = React.useCallback(async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: ['org-directory', userKey] }),
      qc.invalidateQueries({ queryKey: ['org', userKey, activeOrgId, 'departments'] }),
      qc.invalidateQueries({ queryKey: ['org', userKey, activeOrgId, 'my-role'] }),
    ]);
  }, [qc, userKey, activeOrgId]);

  const refreshAll = React.useCallback(async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: ['org-directory', userKey] }),
      qc.invalidateQueries({ queryKey: ['org', userKey, activeOrgId] }),
      qc.invalidateQueries({ queryKey: ['me', userKey, 'mesh-clients'] }),
    ]);
  }, [qc, userKey, activeOrgId]);

  const activeOrg = React.useMemo(
    () => organizations.find((o) => o.id === activeOrgId) || null,
    [organizations, activeOrgId],
  );

  const loading =
    orgDirQuery.isFetching ||
    deptQuery.isFetching ||
    gatewaysQuery.isFetching ||
    devicesQuery.isFetching;

  const initialLoading =
    orgDirQuery.isLoading ||
    gatewaysQuery.isLoading ||
    devicesQuery.isLoading;

  const gatewaysError = gatewaysQuery.isError
    ? getErrorMessage(gatewaysQuery.error, '加载网关失败')
    : '';
  const devicesError = devicesQuery.isError
    ? getErrorMessage(devicesQuery.error, '加载设备失败')
    : '';

  const value = React.useMemo<OrgContextValue>(
    () => ({
      organizations,
      allOrganizations,
      activeOrgId,
      activeOrg,
      departments,
      gateways,
      devices,
      meshClients,
      roleSummary,
      roleLoading,
      canGrant,
      myRoleLabel,
      orgSwitchNonce,
      loading,
      initialLoading,
      gatewaysError,
      devicesError,
      setActiveOrgId,
      refreshAll,
      refreshGateways,
      refreshGatewaysAndDevices,
      refreshMeshClients,
      refreshOrgMeta,
    }),
    [
      organizations,
      allOrganizations,
      activeOrgId,
      activeOrg,
      departments,
      gateways,
      devices,
      meshClients,
      roleSummary,
      roleLoading,
      canGrant,
      myRoleLabel,
      orgSwitchNonce,
      loading,
      initialLoading,
      gatewaysError,
      devicesError,
      setActiveOrgId,
      refreshAll,
      refreshGateways,
      refreshGatewaysAndDevices,
      refreshMeshClients,
      refreshOrgMeta,
    ],
  );

  return <OrgContext.Provider value={value}>{children}</OrgContext.Provider>;
}

export function useOrg(): OrgContextValue {
  const ctx = React.useContext(OrgContext);
  if (!ctx) throw new Error('useOrg must be used within OrgProvider');
  return ctx;
}
