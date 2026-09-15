const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const css = fs.readFileSync('server-go/web/admin-ui.css', 'utf8');

// This page deliberately has late scripts.  Compile every one so a later
// settings override cannot silently ship with a syntax error.
const scripts = [...html.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/gi)].map(x => x[1]);
scripts.forEach((source, index) => {
  try { new Function(source); } catch (error) { throw new Error(`script ${index}: ${error.message}`); }
});

for (const endpoint of [
  '/api/v1/organizations', '/departments', '/members', '/roles', '/ssh-identities', '/platform-administrators', '/trash?kind=department', '/restore'
]) if (!html.includes(endpoint)) throw new Error(`missing management API adapter: ${endpoint}`);
for (const required of [
  'nonce', 'clearOrgData()', 'remote-ops.active-organization', 'params.set(\'org\'',
  'self_department', 'subtree', 'organization', 'action + 一个 scope',
  '输入“${esc(d?.name||\'\')}”确认删除', '30 天内可恢复',
  '禁用该组织成员', '全局账号状态不在此处变更'
]) if (!html.includes(required)) throw new Error(`missing safety/UI behavior: ${required}`);
for (const required of [
  'ManagementSettings.openOrganizationForm(true)',
  'function openOrganizationForm(forceCreate=false)',
  "method:'POST',body:JSON.stringify(body)"
]) if (!html.includes(required)) throw new Error(`missing fixed new-organization entry: ${required}`);
if (html.includes("const blank=state.organizationId?''")) throw new Error('organization picker restored an empty placeholder option');
for (const required of [
  '平台管理员与组织成员相互独立', '此处只读，不会将账号加入组织，也不会授予组织管理员权限', 'function platformAdministratorPanel(rows)', 'if(!isPlatformAdministrator())return \'\''
]) if (!html.includes(required)) throw new Error(`missing platform administrator isolation: ${required}`);
for (const required of [
  '服务端原子创建账号和成员关系', 'members/new-account',
  'batchRestoreTrash', '已恢复 ${outcomes.length-failures.length}/${outcomes.length} 项',
  "method:'DELETE'", "method:'PUT'"
]) if (!html.includes(required)) throw new Error(`missing completed management operation: ${required}`);
for (const label of ['组织与部门', '账号管理', '角色与权限', 'SSH 身份库', '回收站']) if (!html.includes(`'${label}'`)) throw new Error(`missing settings section label ${label}`);
for (const removed of ['gateway.operate', 'sftp_delete']) if (html.includes(`'${removed}'`)) throw new Error(`inactive permission remains in the role-editor catalog: ${removed}`);
for (const rule of ['.management-shell{display:grid', '.management-sidebar', '.management-detail', '.management-modal-copy', '.management-danger']) if (!css.includes(rule)) throw new Error(`missing management CSS ${rule}`);
console.log(`management settings refactor: PASS (${scripts.length} scripts)`);
