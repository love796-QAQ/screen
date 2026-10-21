const assert = require('node:assert/strict');
const fs = require('node:fs');

const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const source = html.match(/const ManagementSettings=\(\(\)=>\{[\s\S]*?const managementSelectViewBase=selectView;[\s\S]*?\n\s*selectView=function\([^\n]+/)[0];

function makeNode() {
  return {
    hidden: false, innerHTML: '', textContent: '', value: '', children: [],
    setAttribute() {}, querySelector() { return null; }, querySelectorAll() { return []; },
    append(item) { this.children.push(item); }, remove() {}, showModal() {}, close() {},
  };
}

async function run(organizations) {
  const nodes = new Map();
  const document = {
    getElementById(id) { if (!nodes.has(id)) nodes.set(id, makeNode()); return nodes.get(id); },
    querySelector() { return null; }, querySelectorAll() { return []; }, createElement: makeNode,
  };
  const requests = [];
  const api = async path => {
    requests.push(path);
    if (path === '/api/v1/organizations' || path === '/api/v1/organization-directory') return organizations;
    if (path === '/api/v1/trash/organizations') return [];
    if (path === '/api/v1/ssh-identities') throw Error('organizationId is required');
    if (path.startsWith('/api/v1/organizations/')) return [];
    if (path.startsWith('/api/v1/ssh-identities?organizationId=')) return [];
    throw Error('unexpected request '+path);
  };
  const context = new Function('document', 'localStorage', 'location', 'history', 'window', 'api', 'identity', 'resources', 'routeHash', 'readRoute', 'selectView', '$', 'esc', 'js', 'formatTime', 'alert', 'console', 'RemoteOpsAuth', `
    let sshIdentities=[];
    let loadSSHIdentities=async function(){ sshIdentities=await api('/api/v1/ssh-identities'); return sshIdentities; };
    let loadAll=async function(){ await loadSSHIdentities(); return true; };
    ${source}
    return {loadAll,ManagementSettings};
  `);
  const location = { hash: '#overview' };
  const history = { replaceState(_state, _title, hash) { location.hash = hash; } };
  const app = context(document, { getItem() { return ''; }, setItem() {} }, location, history, {}, api, { role: 'admin', platformAdmin: true }, { gateways: [] }, view => '#'+view, () => ({ view: 'overview' }), () => {}, id => document.getElementById(id), x => String(x ?? ''), JSON.stringify, x => x || '-', () => {}, console, { read: () => ({ token: 'fixture-token' }) });
  assert.equal(await app.loadAll(), true);
  return { requests, state: app.ManagementSettings.state };
}

(async () => {
  const single = await run([{ id: 'org-one', name: 'One', state: 'active' }]);
  assert.equal(single.state.organizationId, 'org-one');
  assert(single.requests.includes('/api/v1/ssh-identities?organizationId=org-one'));
  assert.equal(single.requests.includes('/api/v1/ssh-identities'), false, 'bootstrap sent an unscoped SSH identity request');

  const multiple = await run([{ id: 'org-one', name: 'One' }, { id: 'org-two', name: 'Two' }]);
  assert.equal(multiple.state.organizationId, 'org-one', 'bootstrap selects the first accessible organization when none is saved');
  assert(multiple.requests.includes('/api/v1/ssh-identities?organizationId=org-one'));
  assert.equal(multiple.requests.includes('/api/v1/ssh-identities'), false, 'bootstrap sent an unscoped SSH identity request');
  console.log('tenant login bootstrap mock: PASS');
})().catch(error => { console.error(error); process.exitCode = 1; });
