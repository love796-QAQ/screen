const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const scripts = [...html.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/gi)].map(x => x[1]);
scripts.forEach(code => new Function(code));

for (const required of [
  '>运维工作台<', 'id="opsStatusFilter"', 'id="opsSearchFilter"',
  '全部可见部门', 'ManagementSettings?.state?.organizationId',
  'd.schoolId===org', 'childrenOf(state.department)',
  'toLocaleLowerCase()', 'queueOpsSearch', 'setTimeout(()=>{writeWorkspaceRoute()',
  '没有符合当前筛选条件的网关', '返回网关列表',
  "state.organizationId='';state.department='';state.status='';state.query='';state.gateway='';",
  'const nonce=++state.request', 'window.__installOpsWorkspace?.();'
]) if (!html.includes(required)) throw new Error(`operations workspace missing ${required}`);

const workspace = scripts.find(x => x.includes('Authoritative operations workspace'));
if (!workspace || !workspace.includes('resources.gateways') || workspace.includes('/api/v1/gateways?organizationId')) {
  throw new Error('workspace must filter existing scoped resources, not request a platform-wide gateway API');
}
if (workspace.includes('purpose:') || workspace.includes('remote_ops_session')) {
  throw new Error('workspace refactor must not alter session purpose or login handling');
}
console.log('operations workspace source and script syntax: PASS');
