import assert from 'node:assert/strict';
import { describe, it, beforeEach, afterEach } from 'node:test';
import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { auth, AuthError } from '../src/lib/auth';
import { buildDeviceSharePayload, buildDeviceShareExpiryPayload } from '../src/lib/device-share';
import { grantFormOptions } from '../src/lib/mesh';
import { hasPermissionGrant } from '../src/lib/permissions';
import {
  buildDirectoryPatch,
  buildOrgTrashActionRequest,
  canActOnOrgTrashItem,
  departmentOptionLabel,
  isDepartmentAssignable,
  isOrganizationActive,
  pickActiveOrganizationId,
} from '../src/lib/org-helpers';
import { navigateRemotePage, validateWebLaunchURL } from '../src/lib/remote-window';
import { AuthProvider } from '../src/context/AuthContext';
import { LoginPage } from '../src/features/auth/LoginPage';
import { Badge } from '../src/components/ui/Primitives';
import { Checkbox, extractSelectOptions, Select } from '../src/components/ui/FormControls';
import type { MyRoleSummary } from '../src/types/api';

const ORIGIN = 'https://ops.example.edu';
const originalFetch = globalThis.fetch;
const originalWindow = (globalThis as { window?: unknown }).window;

function installBrowserStub() {
  const opened: Array<{ url: string; target?: string; features?: string }> = [];
  const replaced: string[] = [];
  const winStub = {
    location: { href: `${ORIGIN}/admin`, origin: ORIGIN, protocol: 'https:' },
    addEventListener: () => {},
    removeEventListener: () => {},
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
    open: (url: string, target?: string, features?: string) => {
      opened.push({ url, target, features });
      return {
        closed: false,
        location: {
          replace: (next: string) => {
            replaced.push(next);
          },
        },
      };
    },
  };
  (globalThis as { window?: unknown }).window = winStub;
  return { opened, replaced, winStub };
}

describe('auth lifecycle & error parsing', () => {
  beforeEach(() => {
    installBrowserStub();
    auth.clear('missing');
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    (globalThis as { window?: unknown }).window = originalWindow;
  });

  it('restores active session from /api/v1/auth/me', async () => {
    globalThis.fetch = async (input) => {
      assert.equal(String(input), `${ORIGIN}/api/v1/auth/me`);
      return new Response(
        JSON.stringify({ username: 'admin', role: 'admin', platformAdmin: true }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    };
    const state = await auth.restore();
    assert.ok(state);
    assert.equal(state.token, 'cookie-session');
    assert.equal(state.username, 'admin');
    assert.equal(state.platformAdmin, true);
  });

  it('clears local state on 401 during restore and request', async () => {
    auth.setToken({ username: 'ops', role: 'operator' });
    globalThis.fetch = async () => new Response('unauthorized', { status: 401 });
    const restored = await auth.restore();
    assert.equal(restored, null);
    assert.equal(auth.token(), '');
    assert.equal(auth.read().reason, 'expired');

    auth.setToken({ username: 'ops', role: 'operator' });
    await assert.rejects(
      () => auth.request('/api/v1/gateways'),
      (err: unknown) => err instanceof AuthError && err.status === 401,
    );
    assert.equal(auth.token(), '');
    assert.equal(auth.read().reason, 'unauthorized');
  });

  it('parses both JSON { code, error } and plain-text errors', async () => {
    globalThis.fetch = async () =>
      new Response(JSON.stringify({ code: 'CONFLICT', error: '记录已存在' }), {
        status: 409,
        headers: { 'Content-Type': 'application/json' },
      });
    await assert.rejects(
      () => auth.request('/api/v1/organizations'),
      (err: unknown) =>
        err instanceof AuthError &&
        err.status === 409 &&
        err.code === 'CONFLICT' &&
        err.message === '记录已存在',
    );

    globalThis.fetch = async () => new Response('纯文本错误', { status: 400 });
    await assert.rejects(
      () => auth.request('/api/v1/organizations'),
      (err: unknown) =>
        err instanceof AuthError &&
        err.status === 400 &&
        err.code === undefined &&
        err.message === '纯文本错误',
    );
  });

  it('extracts Retry-After on HTTP 429 without auto-retrying', async () => {
    let calls = 0;
    globalThis.fetch = async () => {
      calls += 1;
      return new Response(
        JSON.stringify({ code: 'TOO_MANY_REQUESTS', error: '登录尝试过于频繁' }),
        {
          status: 429,
          headers: { 'Content-Type': 'application/json', 'Retry-After': '15' },
        },
      );
    };
    await assert.rejects(
      () => auth.request('/api/v1/auth/login', { method: 'POST' }),
      (err: unknown) =>
        err instanceof AuthError &&
        err.status === 429 &&
        err.code === 'TOO_MANY_REQUESTS' &&
        err.retryAfter === 15 &&
        err.message === '登录尝试过于频繁',
    );
    assert.equal(calls, 1);

    // Plain-text 429 (matches current Go http.Error response) with missing/non-integer Retry-After
    globalThis.fetch = async () => {
      calls += 1;
      return new Response('登录尝试过于频繁，请稍后重试', {
        status: 429,
        headers: { 'Retry-After': 'invalid' },
      });
    };
    await assert.rejects(
      () => auth.request('/api/v1/auth/login', { method: 'POST' }),
      (err: unknown) =>
        err instanceof AuthError &&
        err.status === 429 &&
        err.code === undefined &&
        err.retryAfter === undefined &&
        err.message === '登录尝试过于频繁，请稍后重试',
    );
    assert.equal(calls, 2);
  });
});

describe('my-role-summary permissionGrants', () => {
  it('respects platformAdmin, action+scope tuples, and accessDepartmentIds semantics', () => {
    assert.equal(hasPermissionGrant(null, 'gateway.scan', true), true);
    assert.equal(hasPermissionGrant({ platformAdmin: true }, 'gateway.scan', false), true);
    assert.equal(hasPermissionGrant(null, 'gateway.scan', false), false);

    const deptRestrictedEmpty: MyRoleSummary = {
      platformAdmin: false,
      permissionGrants: [
        { action: 'gateway.scan', scope: 'self_department' },
        { action: 'audit.read', scope: 'organization' },
        { action: 'device.fix', scope: 'subtree' },
      ],
      accessDepartmentIds: [],
    };
    assert.equal(hasPermissionGrant(deptRestrictedEmpty, 'gateway.scan', false), false);
    assert.equal(hasPermissionGrant(deptRestrictedEmpty, 'device.fix', false), false);
    assert.equal(hasPermissionGrant(deptRestrictedEmpty, 'audit.read', false), true);

    const scoped: MyRoleSummary = {
      platformAdmin: false,
      permissionGrants: [{ action: 'gateway.scan', scope: 'subtree' }],
      accessDepartmentIds: ['dept-1'],
    };
    assert.equal(hasPermissionGrant(scoped, 'gateway.scan', false), true);
    assert.equal(hasPermissionGrant(scoped, 'gateway.bind', false), false);

    const nullRoots: MyRoleSummary = {
      platformAdmin: false,
      permissionGrants: [{ action: 'gateway.scan', scope: 'self_department' }],
      accessDepartmentIds: null,
    };
    assert.equal(hasPermissionGrant(nullRoots, 'gateway.scan', false), true);

    const unrestrictedOrgAdmin: MyRoleSummary = {
      platformAdmin: false,
      roles: [{ id: 'r1', name: 'Admin', systemKey: 'org_admin' }],
      accessDepartmentIds: null,
      permissionGrants: [],
    };
    assert.equal(hasPermissionGrant(unrestrictedOrgAdmin, 'organization.manage', false), true);
    assert.equal(hasPermissionGrant(unrestrictedOrgAdmin, 'ssh.identity.manage', false), true);
    assert.equal(hasPermissionGrant(unrestrictedOrgAdmin, 'gateway.headscale_tcp', false), false);
    assert.equal(hasPermissionGrant(unrestrictedOrgAdmin, 'device.headscale_tcp', false), false);

    const scopedOrgAdmin: MyRoleSummary = {
      platformAdmin: false,
      roles: [{ id: 'r1', name: 'Admin', systemKey: 'org_admin' }],
      accessDepartmentIds: ['d1'],
      permissionGrants: [],
    };
    assert.equal(hasPermissionGrant(scopedOrgAdmin, 'organization.manage', false), false);
    assert.equal(hasPermissionGrant(scopedOrgAdmin, 'ssh.identity.manage', false), false);
  });

  it('requires an organization-wide grant for the SSH identity library', () => {
    const role: MyRoleSummary = {
      platformAdmin: false,
      permissionGrants: [
        { action: 'ssh.identity.manage', scope: 'organization' },
        { action: 'ssh.identity.read', scope: 'self_department' },
      ],
    };
    assert.equal(hasPermissionGrant(role, 'ssh.identity.manage', false), true);
    assert.equal(hasPermissionGrant(role, 'ssh.identity.read', false), false);
    assert.equal(hasPermissionGrant({ ...role, accessDepartmentIds: ['d1'] }, 'ssh.identity.manage', false), false);
  });
});

describe('organization active filtering & org trash routing', () => {
  it('sends only edited directory fields so a rename cannot undo a concurrent suspension', () => {
    const org = { name: '旧名称', state: 'active' };
    assert.deepEqual(buildDirectoryPatch(org, ' 新名称 ', 'active'), { name: '新名称' });
    assert.deepEqual(buildDirectoryPatch(org, org.name, 'suspended'), { state: 'suspended' });
    assert.deepEqual(buildDirectoryPatch({ ...org, state: 'suspended' }, '新名称', 'suspended'), { name: '新名称' });
    assert.deepEqual(buildDirectoryPatch({ name: '已有名称' }, '已有名称', 'active'), {});
  });

  it('distinguishes a paused parent from the department’s own state', () => {
    const child = { id: 'a', name: '一层', state: 'active', effectiveActive: false };
    assert.equal(departmentOptionLabel(child), '一层（上级已暂停）');
    assert.equal(isDepartmentAssignable(child), false);
    assert.equal(isDepartmentAssignable({ state: 'suspended' }), false);
    assert.equal(isDepartmentAssignable({ state: 'active' }), true);
    assert.equal(isDepartmentAssignable({ ...child, effectiveActive: true }), true);
  });

  it('filters suspended organizations and never picks them as active', () => {
    const suspended = { id: 'org-s', name: '已暂停学校', state: 'suspended', active: false };
    const activeA = { id: 'org-a', name: '学校 A', state: 'active', active: true };
    const legacy = { id: 'org-l', name: '旧接口组织' };

    assert.equal(isOrganizationActive(suspended), false);
    assert.equal(isOrganizationActive(activeA), true);
    assert.equal(isOrganizationActive(legacy), true);

    const activeList = [suspended, activeA, legacy].filter(isOrganizationActive);
    assert.deepEqual(activeList.map((o) => o.id), ['org-a', 'org-l']);

    assert.equal(pickActiveOrganizationId(activeList, 'org-s', 'org-s', 'org-s'), 'org-a');
    assert.equal(pickActiveOrganizationId(activeList, '', 'org-l', 'org-a'), 'org-l');
    assert.equal(pickActiveOrganizationId(activeList, '', null, 'org-l'), 'org-l');
    assert.equal(pickActiveOrganizationId([], 'org-s', 'org-s', 'org-s'), '');
  });

  it('routes org trash actions and gates gateway entries to platform admins', () => {
    const dept = { kind: 'department', id: 'dept/1' };
    const gw = { kind: 'gateway', gatewayId: 'gw/01' };

    assert.equal(canActOnOrgTrashItem(dept, true, false), true);
    assert.equal(canActOnOrgTrashItem(dept, false, false), false);
    assert.equal(canActOnOrgTrashItem(gw, true, false), false);
    assert.equal(canActOnOrgTrashItem(gw, false, true), true);

    assert.deepEqual(buildOrgTrashActionRequest('org/1', dept, 'restore'), {
      url: '/api/v1/organizations/org%2F1/trash/department/dept%2F1/restore',
      method: 'POST',
    });
    assert.deepEqual(buildOrgTrashActionRequest('org/1', dept, 'purge'), {
      url: '/api/v1/organizations/org%2F1/trash/department/dept%2F1/purge',
      method: 'DELETE',
    });
    assert.deepEqual(buildOrgTrashActionRequest('org/1', gw, 'restore'), {
      url: '/api/v1/gateways/gw%2F01/restore',
      method: 'POST',
    });
    assert.deepEqual(buildOrgTrashActionRequest('org/1', gw, 'purge'), {
      url: '/api/v1/gateways/gw%2F01/purge',
      method: 'DELETE',
    });
  });
});

describe('Headscale grant form', () => {
  it('allows expiry for subnets even when the hidden device still points to the gateway', () => {
    const subnet = grantFormOptions('@route/provider/192.168.7.0/24', 'gateway');
    assert.equal(subnet.canExpire, true);
    assert.equal(subnet.isGateway, false);
    assert.deepEqual(subnet.serviceOptions, []);
    for (const scope of ['@all', '@mesh', 'gw-1']) {
      assert.equal(grantFormOptions(scope, 'gateway').canExpire, false);
    }
  });

  it('uses only the services supported by the current grant target', () => {
    const lan = grantFormOptions('gw-1', 'device', { webEnabled: true, sshEnabled: false });
    assert.equal(lan.canExpire, true);
    assert.deepEqual(lan.serviceOptions.map((o) => o.value), ['web', 'tcp', 'udp']);
    const gateway = grantFormOptions('gw-1', 'gateway');
    assert.deepEqual(gateway.serviceOptions.map((o) => o.value), ['ssh', 'web', 'tcp']);
    assert.deepEqual(grantFormOptions('gw-1', 'missing').serviceOptions, []);
  });
});

describe('device-share camelCase payloads', () => {
  it('builds camelCase create payload for gateway and client modes without PascalCase keys', () => {
    const gwPayload = buildDeviceSharePayload({
      isClientMode: false,
      gateway: 'gw-01',
      kind: 'gateway',
      targetIp: '192.168.1.10',
      enableWeb: true,
      scheme: 'https',
      webPort: '8443',
      enableSsh: true,
      sshPort: '2222',
      minutes: '60',
      note: '  测试备注  ',
    });
    assert.deepEqual(gwPayload, {
      gateway: 'gw-01',
      target: 'gateway',
      webPort: 80,
      webTls: false,
      sshPort: 22,
      minutes: 60,
      note: '测试备注',
    });
    assert.equal('Gateway' in gwPayload, false);
    assert.equal('WebPort' in gwPayload, false);
    assert.equal('SSHPort' in gwPayload, false);

    const clientPayload = buildDeviceSharePayload({
      isClientMode: true,
      client: 'cli-01',
      subnet: '10.20.0.5/32',
      kind: 'lan',
      targetIp: ' 10.20.0.5 ',
      enableWeb: true,
      scheme: 'https',
      webPort: '443',
      enableSsh: false,
      sshPort: '22',
      minutes: '1440',
      note: '客户排查',
    });
    assert.deepEqual(clientPayload, {
      gateway: '',
      target: '10.20.0.5',
      webPort: 443,
      webTls: true,
      sshPort: 0,
      minutes: 1440,
      note: '客户排查',
      client: 'cli-01',
      subnet: '10.20.0.5/32',
    });

    assert.deepEqual(buildDeviceShareExpiryPayload('share-1', 15), {
      id: 'share-1',
      minutes: 15,
    });
  });
});

describe('remote terminal/SFTP navigation & URL policy', () => {
  beforeEach(() => {
    installBrowserStub();
  });

  afterEach(() => {
    (globalThis as { window?: unknown }).window = originalWindow;
  });

  it('builds ws/wss authenticated URLs and rejects cross-origin targets', () => {
    assert.equal(
      auth.authenticatedURL('/api/v1/sessions/s1/ssh', true),
      'wss://ops.example.edu/api/v1/sessions/s1/ssh',
    );
    assert.throws(
      () => auth.authenticatedURL('https://evil.example.com/api/v1/auth/me'),
      /Cross-origin authentication is not allowed/,
    );
  });

  it('navigates preopened and new windows to /terminal.html and /sftp.html', () => {
    const { opened, replaced } = installBrowserStub();
    navigateRemotePage('/terminal.html', 'sess/1 2');
    navigateRemotePage('/sftp.html', 'sess-2');
    assert.equal(opened[0].url, '/terminal.html?session=sess%2F1%202');
    assert.equal(opened[0].features, 'noopener,noreferrer');
    assert.equal(opened[1].url, '/sftp.html?session=sess-2');

    const preopened = {
      closed: false,
      location: {
        replace: (url: string) => {
          replaced.push(url);
        },
      },
    } as unknown as Window;
    navigateRemotePage('/terminal.html', 'sess-3', preopened);
    assert.deepEqual(replaced, ['/terminal.html?session=sess-3']);
  });

  it('validates web launch URLs', () => {
    assert.equal(
      validateWebLaunchURL('/__remote_ops/web/abc/'),
      'https://ops.example.edu/__remote_ops/web/abc/',
    );
    assert.throws(() => validateWebLaunchURL('/api/v1/auth/me'), /安全策略/);
    assert.throws(() => validateWebLaunchURL('https://ops.example.edu/__remote_ops/web/x/?access_token=1'), /非法令牌/);
  });
});

describe('React SSR smoke rendering', () => {
  beforeEach(() => {
    installBrowserStub();
  });

  afterEach(() => {
    (globalThis as { window?: unknown }).window = originalWindow;
  });

  it('renders LoginPage and gateway status Badge without throwing', () => {
    const loginHtml = renderToStaticMarkup(
      React.createElement(AuthProvider, null, React.createElement(LoginPage)),
    );
    assert.match(loginHtml, /大屏远程运维平台/);
    assert.match(loginHtml, /name="username"/);
    assert.match(loginHtml, /type="password"/);

    const onlineBadge = renderToStaticMarkup(
      React.createElement(Badge, { tone: 'success', dot: true }, '在线'),
    );
    const offlineBadge = renderToStaticMarkup(
      React.createElement(Badge, { tone: 'danger', dot: true }, '离线'),
    );
    assert.match(onlineBadge, /在线/);
    assert.match(offlineBadge, /离线/);
  });

  it('extracts Select options cleanly including fragments, numbers, and disabled items', () => {
    const options = extractSelectOptions([
      React.createElement('option', { key: 'empty', value: '' }, '跟随默认范围'),
      React.createElement(
        React.Fragment,
        { key: 'frag' },
        React.createElement('option', { value: 30 }, 30, ' 分钟'),
        React.createElement('option', { value: 'disabled', disabled: true }, '已禁用'),
        React.createElement('option', { value: 30 }, '重复值应去重'),
      ),
      null,
      false,
    ]);
    assert.deepEqual(options, [
      { value: '', label: '跟随默认范围', disabled: false },
      { value: '30', label: '30 分钟', disabled: false },
      { value: 'disabled', label: '已禁用', disabled: true },
    ]);
  });

  it('renders custom Radix Select and monochrome Checkbox without native visuals', () => {
    const optionalSelectHtml = renderToStaticMarkup(
      React.createElement(
        Select,
        { value: '', onChange: () => {} },
        React.createElement('option', { value: '' }, '跟随默认范围'),
        React.createElement('option', { value: 'subtree' }, '本部门及下级部门'),
      ),
    );
    assert.match(optionalSelectHtml, /role="combobox"/);
    assert.match(optionalSelectHtml, /跟随默认范围/);
    assert.doesNotMatch(optionalSelectHtml, /<select(?![^>]*aria-hidden="true")/);

    const requiredSelectHtml = renderToStaticMarkup(
      React.createElement(
        Select,
        { value: '', required: true, onChange: () => {} },
        React.createElement('option', { value: '' }, '请选择部门…'),
        React.createElement('option', { value: 'd1' }, '运维部'),
      ),
    );
    assert.match(requiredSelectHtml, /role="combobox"/);
    assert.match(requiredSelectHtml, /请选择部门…/);
    assert.doesNotMatch(requiredSelectHtml, /<select(?![^>]*aria-hidden="true")/);

    const checkedHtml = renderToStaticMarkup(
      React.createElement(Checkbox, { checked: true, onChange: () => {}, label: '浏览目录' }),
    );
    const indeterminateHtml = renderToStaticMarkup(
      React.createElement(Checkbox, { checked: false, indeterminate: true, onChange: () => {}, label: '文件管理' }),
    );
    assert.match(checkedHtml, /sr-only/);
    assert.match(checkedHtml, /<svg/);
    assert.doesNotMatch(checkedHtml, /accent-blue-600/);
    assert.match(indeterminateHtml, /sr-only/);
    assert.match(indeterminateHtml, /<svg/);
    assert.doesNotMatch(indeterminateHtml, /accent-blue-600/);
  });
});
