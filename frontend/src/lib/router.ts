export type TopView = 'overview' | 'canteen' | 'audits' | 'settings' | 'platform';

export type SettingsTab = 'organization' | 'members' | 'roles' | 'identities' | 'trash';

export type PlatformTab =
  | 'platformOrganizations'
  | 'platformAdmins'
  | 'platformGateways'
  | 'platformVersions'
  | 'platformHeadscale'
  | 'platformSecurity'
  | 'platformTrash';

export const SETTINGS_TABS: SettingsTab[] = ['organization', 'members', 'roles', 'identities', 'trash'];
export const PLATFORM_TABS: PlatformTab[] = [
  'platformOrganizations',
  'platformAdmins',
  'platformGateways',
  'platformVersions',
  'platformHeadscale',
  'platformSecurity',
  'platformTrash',
];

export interface RouteState {
  view: TopView;
  params: URLSearchParams;
}

const JOIN_HASH_RE = /^#join=(hskey-authreq-[a-zA-Z0-9_-]{1,220})$/;

export function consumeJoinHash(): string | null {
  const match = window.location.hash.match(JOIN_HASH_RE);
  if (!match) return null;
  window.history.replaceState(null, '', window.location.pathname + window.location.search);
  return match[1];
}

export function parseHashRoute(isPlatformAdmin: boolean): RouteState {
  const raw = window.location.hash.replace(/^#/, '');
  if (!raw || raw.startsWith('join=')) {
    return { view: 'overview', params: new URLSearchParams() };
  }
  const qIndex = raw.indexOf('?');
  const viewPart = (qIndex === -1 ? raw : raw.slice(0, qIndex)) || 'overview';
  const params = new URLSearchParams(qIndex === -1 ? '' : raw.slice(qIndex + 1));

  if (viewPart === 'gateways') {
    return { view: isPlatformAdmin ? 'platform' : 'overview', params: new URLSearchParams(isPlatformAdmin ? 'tab=platformGateways' : '') };
  }
  if (viewPart === 'platform' && !isPlatformAdmin) {
    return { view: 'overview', params: new URLSearchParams() };
  }
  if (['overview', 'canteen', 'audits', 'settings', 'platform'].includes(viewPart)) {
    return { view: viewPart as TopView, params };
  }
  return { view: 'overview', params: new URLSearchParams() };
}

export function writeHashRoute(view: TopView, params?: Record<string, string | undefined | null>, replace = false) {
  const sp = new URLSearchParams();
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      if (v) sp.set(k, v);
    }
  }
  const query = sp.toString();
  const next = `#${view}${query ? `?${query}` : ''}`;
  if (window.location.hash === next) return;
  if (replace) {
    window.history.replaceState(null, '', next);
  } else {
    window.history.pushState(null, '', next);
  }
}
