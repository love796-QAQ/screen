const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const css = fs.readFileSync('server-go/web/admin-ui.css', 'utf8');
for (const script of [...html.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/gi)].map(x => x[1])) new Function(script);
if (html.includes('id="scanStatus"') || /\$\('scanStatus'\)/.test(html)) throw new Error('retired top scan status remains');
const start = html.indexOf('function latestGatewayScan(');
const end = html.indexOf('async function loadCanteenScans', start);
const progress = new Function('canteenScans', 'scanClientErrors', 'scanDisplay', 'esc', `${html.slice(start, end)};return {latestGatewayScan,scanProgressMarkup}`)(
  { gw: [{ id: 'old', status: 'completed', createdAt: '2026-09-10T00:00:00Z' }, { id: 'new', status: 'running', createdAt: '2026-09-10T01:00:00Z' }] },
  { fail: 'gateway offline' }, {},
  value => String(value).replace(/[&<>"']/g, ch => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]))
);
if (progress.latestGatewayScan('gw').id !== 'new') throw new Error('latest scan task selection failed');
const historicOnly = new Function('task', 'scanDisplay', 'esc', `const scanClientErrors={};${html.slice(start, end)};canteenScans={gw:[task]};scanDisplay=scanDisplay||{};return scanProgressMarkup('gw')`)({id:'historic',status:'completed',createdAt:'2026-09-10T00:00:00Z'}, {}, value=>String(value));
if (historicOnly) throw new Error('completed scan history must not occupy the detail header after reload');
for (const [status, label, style] of [['queued', '准备中', 'is-queued'], ['running', '扫描中', 'is-running'], ['completed', '已完成', 'is-completed'], ['failed', '失败', 'is-failed']]) {
  const rendered = new Function('task', 'scanClientErrors', 'scanDisplay', 'esc', `${html.slice(start, end)};canteenScans={gw:[task]};scanDisplay=scanDisplay||{};if(!['queued','running'].includes(task.status))scanDisplay.gw=task;return scanProgressMarkup('gw')`)({ id: status, status, createdAt: '2026-09-10T00:00:00Z' }, { failed: 'gateway offline' }, {}, value => String(value));
  if (!rendered.includes(label) || !rendered.includes(style) || !rendered.includes('aria-live="polite"')) throw new Error(`${status} status render failed`);
}
const failed = new Function('task', 'scanClientErrors', 'scanDisplay', 'esc', `${html.slice(start, end)};canteenScans={gw:[task]};scanDisplay={gw:task};return scanProgressMarkup('gw')`)({ id: 'failed', status: 'failed', createdAt: '2026-09-10T00:00:00Z' }, { failed: 'gateway offline' }, {}, value => String(value));
if (!failed.includes('gateway offline')) throw new Error('ephemeral POST failure reason was dropped');
const save = html.match(/async function saveGatewayScan\(event\)\{[\s\S]*?\nfunction loadScans/);
if (!html.includes("scanSubmitGatewayID===gatewayId") || !html.includes("latestGatewayScan(gatewayId)?.status") || !html.includes("scheduleGatewayScanPoll()") || !html.includes('hideGatewayScan(gatewayId,current.id)')) throw new Error('duplicate-submit or status update guard missing');
if (!html.includes("nonce!==scanPollNonce||activeGatewayID!==gatewayId||readRoute().view!=='canteen'")) throw new Error('stale/cross-gateway poll guard missing');
if (!html.includes("current.status==='completed'") || !html.includes("await api('/api/v1/devices')")) throw new Error('completion does not refresh discovered devices');
for (const required of ['.gateway-scan-progress', '.gateway-scan-progress.is-running .gateway-scan-track i', '@media(prefers-reduced-motion:reduce)', '.gateway-scan-control']) if (!css.includes(required)) throw new Error(`missing scan progress CSS: ${required}`);
if (css.includes('.gateway-scan-progress{position:absolute') || !css.includes('.gateway-scan-progress{display:inline-flex') || !css.includes('pointer-events:none')) throw new Error('scan progress must replace, rather than overlay, the scan button');
// The final organization-scoped workspace replaces the older renderer above.
// Keep this assertion tied to that live entry point so a later UI override
// cannot silently discard the duplicate-submit and reload safeguards.
const workspace = html.slice(html.indexOf('window.__installOpsWorkspace=()=>{'));
for (const required of [
  'function workspaceScanLoading(gatewayId)',
  'function scheduleWorkspaceScanPoll()',
  'function hideWorkspaceScan(gatewayId,taskId)',
  'hideWorkspaceScan(gatewayId,current.id)',
  'scanProgressMarkup(gateway.gatewayId)',
  '${progress||`<button class="primary" onclick="scanGateway(${js(gateway.gatewayId)})">扫描局域网</button>`}',
  '读取状态中…',
  'canteenScans={...canteenScans,[gateway.gatewayId]:Array.isArray(scans)?scans:[]}',
  'currentWorkspaceGateway()===gatewayId',
  'stopWorkspaceScanPoll();state.gateway=\'\''
]) if (!workspace.includes(required)) throw new Error(`final workspace scan guard missing: ${required}`);
console.log('scan progress rendering and stale-task guards: PASS');
