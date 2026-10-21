const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const scripts = [...html.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/gi)].map(x => x[1]);
const management = scripts.find(x => x.includes('const ManagementSettings='));
const access = scripts.find(x => x.includes('ManagementSettingsAccess'));
if (!management || !access) throw new Error('management scripts not found');

const nodes = new Map();
function node() { return { hidden: false, innerHTML: '', textContent: '', value: '', open: false, children: [], setAttribute() {}, addEventListener() {}, querySelector() { return node(); }, remove() {}, append(...items) { this.children.push(...items); }, appendChild(item) { this.children.push(item); }, showModal() { this.open = true; }, close() { this.open = false; } }; }
const document = { getElementById(id) { if (!nodes.has(id)) nodes.set(id, node()); return nodes.get(id); }, querySelector() { return null; }, querySelectorAll() { return []; }, createElement() { return node(); } };
const localStorage = { values: new Map(), getItem(k) { return this.values.get(k) || ''; }, setItem(k, v) { this.values.set(k, String(v)); } };
const location = { hash: '#settings' };
const history = { replaceState(_a, _b, hash) { location.hash = hash; }, pushState() {} };
let requests = [], deferred = [];
function api(path, options = {}) { requests.push({ path, options }); return new Promise(resolve => deferred.push({ path, resolve })); }
const context = new Function('document', 'localStorage', 'location', 'history', 'api', 'identity', 'routeHash', 'loadAll', 'selectView', 'esc', 'js', 'formatTime', 'console', 'window', 'alert', `${management}; return ManagementSettings;`);
const M = context(document, localStorage, location, history, api, { role: 'admin', platformAdmin: true }, view => '#'+view, async () => true, () => {}, x => String(x), JSON.stringify, x => x || '-', console, {}, () => {});

function resolvePrefix(prefix, value) { const hit = deferred.find(x => x.path === prefix); if (!hit) throw new Error(`missing request ${prefix}`); hit.resolve(value); deferred = deferred.filter(x => x !== hit); }
async function settle() { await Promise.resolve(); await Promise.resolve(); }

(async () => {
  M.state.organizations = [{ id: 'org-a', name: 'A' }, { id: 'org-b', name: 'B' }];
  // An older org-A response arriving after selecting B must never replace B.
  const first = M.switchOrganization('org-a');
  const second = M.switchOrganization('org-b');
  for (const item of [...deferred].filter(x => x.path.includes('/org-a/'))) item.resolve([{ id: 'old', name: 'old response' }]);
  for (const item of [...deferred].filter(x => x.path.includes('/org-b/'))) item.resolve([{ id: 'new', name: 'new response' }]);
  for (const item of [...deferred]) item.resolve([{ id: 'new', name: 'new response' }]);
  await Promise.all([first, second]);
  if (M.state.organizationId !== 'org-b' || M.state.departments[0]?.id !== 'new') throw new Error('stale organization response overwrote active organization');
  if (!document.getElementById('organizationSection').children.some(item => item.className === 'management-refactor')) throw new Error('selected organization render did not attach its management panel');
  if (requests.some(x => /\/api\/v1\/(schools|canteens|users)$/.test(x.path))) throw new Error('management adapter fell back to legacy resources');
  if (!requests.some(x => x.path === '/api/v1/ssh-identities?organizationId=org-b')) throw new Error('tenant SSH identities did not use organization context');

  // A same-context global refresh is a background replacement.  It must leave
  // the complete visible snapshot alone until every scoped response settles.
  M.state.organizations = [{ id: 'org-b', name: 'B', active: true }];
  M.state.activeTab = 'members';
  M.state.selectedDepartmentId = 'new';
  M.state.departments = [{ id: 'new', name: 'Current' }];
  M.state.members = [{ id: 'member-1' }];
  M.state.roles = [{ id: 'role-1' }];
  M.state.identities = [{ id: 'identity-1' }];
  const refresh = M.refresh();
  if (M.state.departments[0]?.id !== 'new' || M.state.members.length !== 1 || M.state.selectedDepartmentId !== 'new') throw new Error('same-context refresh cleared the visible organization snapshot');
  for (const item of [...deferred].filter(x => x.path === '/api/v1/organization-directory' || x.path === '/api/v1/trash/organizations')) item.resolve(item.path.includes('directory') ? [{ id: 'org-b', name: 'B', active: true }] : []);
  await settle();
  for (const item of [...deferred].filter(x => x.path.includes('/org-b/') || x.path.includes('ssh-identities?organizationId=org-b'))) item.resolve(item.path.includes('/departments') ? [{ id: 'new', name: 'Current' }] : []);
  await refresh;
  if (M.state.selectedDepartmentId !== 'new' || M.state.departments[0]?.id !== 'new') throw new Error('background replacement did not preserve a valid selected department');

  // Platform all-org view has no selected org and cannot construct a write URL.
  M.state.organizationId = '';
  let blocked = false;
  try { M.openDepartmentForm(); } catch (error) { blocked = /先选择一个组织/.test(error.message); }
  if (!blocked) throw new Error('all-org write was not blocked before a concrete organization was selected');

  // Execute the actual checkbox form submit callback. An untouched mixed-scope
  // permission and an unknown permission must round-trip byte-for-byte; a
  // deselected permission must be removed rather than silently retained.
  const window = { ManagementSettings: M };
  const roleScopes = {
    'gateway.read': { value: 'organization' },
    'organization.read': { value: '' },
    'audit.read': { value: '' }
  };
  const roleRows = [
    { dataset: { action: 'gateway.read', original: JSON.stringify([{ action: 'gateway.read', scope: 'subtree' }, { action: 'gateway.read', scope: 'organization' }]) }, querySelector(selector) { return selector === 'input' ? { checked: true } : selector === '[data-scope]' ? roleScopes['gateway.read'] : null; } },
    { dataset: { action: 'organization.read', original: JSON.stringify([{ action: 'organization.read', scope: 'subtree' }]) }, querySelector(selector) { return selector === 'input' ? { checked: true } : selector === '[data-scope]' ? roleScopes['organization.read'] : null; } },
    { dataset: { action: 'audit.read', original: JSON.stringify([{ action: 'audit.read', scope: 'organization' }]), dirty: 'true' }, querySelector(selector) { return selector === 'input' ? { checked: false } : selector === '[data-scope]' ? roleScopes['audit.read'] : null; } }
  ];
  // gateway.read deliberately remains an explicit override even though its
  // value equals the newly selected default; organization.read follows it.
  const scopeRows = [{ dataset: { action: 'gateway.read' }, querySelector(selector) { return selector === '[data-scope]' ? roleScopes['gateway.read'] : null; } }, { dataset: { action: 'organization.read' }, querySelector(selector) { return selector === '[data-scope]' ? roleScopes['organization.read'] : null; } }];
  const roleDoc = Object.assign(document, { querySelector() { return null; }, querySelectorAll(selector) { if (selector === '[data-role-permission]') return roleRows; if (selector === '[data-role-scope]') return scopeRows; return []; } });
  let captured, submitRole;
  M.state.organizationId = 'org-b'; M.state.roles = [{ id: 'role-x', name: '巡检员', defaultScope: 'subtree', permissions: [{ action: 'gateway.read', scope: 'subtree' }, { action: 'gateway.read', scope: 'organization' }, { action: 'organization.read', scope: 'subtree' }, { action: 'audit.read', scope: 'organization' }, { action: 'legacy.export', scope: 'custom_scope' }] }];
  M.openDialog = (_title, _hint, _body, submit) => { submitRole = submit; };
  const accessContext = new Function('ManagementSettings', 'document', 'window', 'api', 'encodeURIComponent', `${access}; return window.ManagementSettingsAccess;`);
  const Access = accessContext(M, roleDoc, window, (path, options) => { captured = { path, body: JSON.parse(options.body) }; return Promise.resolve([]); }, encodeURIComponent);
  nodes.set('managementRoleName', { value: '巡检员' });
  Access.roleForm('role-x');
  nodes.set('managementRoleDefaultScope', { value: 'organization' });
  // The POST happens before the subsequent list refresh (which intentionally
  // uses the first adapter mock); inspect it without awaiting that refresh.
  submitRole();
  await settle();
  if (captured.path !== '/api/v1/organizations/org-b/roles/role-x') throw new Error('role write did not use selected organization endpoint');
  const pairs = captured.body.permissions;
  if (JSON.stringify(pairs) !== JSON.stringify([{ action: 'gateway.read', scope: 'subtree' }, { action: 'gateway.read', scope: 'organization' }, { action: 'organization.read', scope: 'organization' }, { action: 'legacy.export', scope: 'custom_scope' }])) throw new Error('role permissions did not preserve mixed/unknown rows, update followers, or revoke an unchecked row');
  if (captured.body.scopeOverrides.slice().sort().join(',') !== 'gateway.read,legacy.export') throw new Error('explicit same-default and unknown overrides were not persisted');

  // New accounts must use the atomic endpoint and submit the actual primary
  // department plus every selected role, rather than the former empty roles
  // placeholder.
  let submitMember;
  M.state.departments = [{ id: 'dept-a', name: 'A', state: 'active' }];
  M.state.roles = [{ id: 'role-a', name: '操作员', systemKey: '' }, { id: 'role-admin', name: '组织管理员', systemKey: 'org_admin' }];
  M.openDialog = (_title, _hint, _body, submit) => { submitMember = submit; };
  const selectedMemberRoles = [{ value: 'role-a', dataset: { systemKey: '' }}, { value: 'role-admin', dataset: { systemKey: 'org_admin' }}];
  const memberDoc = Object.assign(document, {
    querySelector() { return null; },
    querySelectorAll(selector) { return selector === '#managementDialogBody input[data-member-role]:checked' ? selectedMemberRoles : []; }
  });
  let memberRequest;
  const MemberAccess = accessContext(M, memberDoc, window, (path, options = {}) => { if (path === '/api/v1/platform-administrators') return Promise.resolve([]); memberRequest = { path, body: JSON.parse(options.body) }; return Promise.resolve([]); }, encodeURIComponent);
  nodes.set('managementAccountName', { value: 'fresh-user' });
  nodes.set('managementAccountPassword', { value: 'Valid1!pass' });
  nodes.set('managementMemberDepartment', { value: 'dept-a' });
  MemberAccess.memberForm();
  submitMember();
  await settle();
  if (memberRequest.path !== '/api/v1/organizations/org-b/members/new-account') throw new Error('new member did not use atomic organization endpoint');
  if (memberRequest.body.departmentId !== 'dept-a' || memberRequest.body.roleIds.join(',') !== 'role-a,role-admin') throw new Error('new member did not submit selected department and roles');
  console.log('management adapter mock behavior: PASS');
})().catch(error => { console.error(error); process.exitCode = 1; });
