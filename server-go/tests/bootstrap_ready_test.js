const assert = require('node:assert/strict');
const fs = require('node:fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const source = html.match(/async function loadAll\(\)\{[^\n]+/)[0];
async function run(view, authenticated = false, identityOK = true) {
  const events = [];
  let release;
  const pending = new Promise(resolve => { release = resolve; });
  const classes = new Set(authenticated ? ['authenticated'] : []);
  const nodes = {};
  const context = {
    document: { body: { classList: { add(x) { classes.add(x); events.push(x); }, contains: x => classes.has(x) } }, documentElement: { classList: { remove(x) { events.push('ready'); } } } },
    $: id => nodes[id] ||= {}, esc: x => x,
    loadIdentity: async () => identityOK,
    loadResources: async () => { await pending; return {schools: [], canteens: [], gateways: []}; },
    restoreRouteAfterResources: () => events.push(view),
    loadCanteenScans: async () => {}, loadCanteenOperations: async () => {},
    renderOverview: () => {}, renderOrganization: () => {}, renderCanteenOps: () => {}, renderGateways: () => {},
    loadAudits: async () => events.push('data'), isAdmin: () => false, alert: () => {},
  };
  const fn = new Function(...Object.keys(context), 'let identityRequest=1,resources;'+source+';return loadAll')(...Object.values(context));
  const result = fn();
  await Promise.resolve();
  assert.equal(classes.has('authenticated'), authenticated);
  assert.deepEqual(events, identityOK ? [] : ['ready']);
  release(); await result;
  if(identityOK) assert.deepEqual(events, [view, 'data', 'authenticated', 'ready']);
  else assert.equal(classes.has('authenticated'), false);
}
(async () => {
  assert(html.indexOf('app-initializing') < html.indexOf('class="login-screen"'));
  assert(!html.includes('正在恢复登录状态'));
  for(const view of ['audits','settings','canteen']) await run(view);
  await run('audits', true);
  await run('audits', false, false);
  console.log('bootstrap route/data visibility ordering: PASS');
})().catch(e => { console.error(e); process.exit(1); });
