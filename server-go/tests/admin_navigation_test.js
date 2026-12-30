const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8').replace(/\r\n/g,'\n');
const scripts = [...html.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/gi)].map(match => match[1]);
scripts.forEach((script, index) => new Function(script));
const routeStart = html.indexOf('function readRoute()');
const restoreStart = html.indexOf('function restoreRouteAfterResources()');
const routeCode = html.slice(routeStart, restoreStart);
const location = { hash: '#canteen?department=dept-1&gateway=gw-1' };
let selected = 'dept-1';
const routeFns = new Function('location', '$', 'activeGatewayID', 'activeSettingsPanel', `${routeCode};return {readRoute,routeHash}`)(location, id => id === 'canteenOpsSelect' ? { value: selected } : null, 'gw-1', 'organization');
const restored = routeFns.readRoute();
if (restored.view !== 'canteen' || restored.department !== 'dept-1' || restored.gateway !== 'gw-1') throw new Error('gateway route parse failed');
if (routeFns.routeHash('canteen') !== '#canteen?department=dept-1&gateway=gw-1') throw new Error('gateway route serialize failed');
location.hash = '#settings?tab=identities';
if (routeFns.readRoute().tab !== 'identities') throw new Error('settings tab route parse failed');
const routeEnd = html.indexOf('function selectView(', routeStart);
const restoreCode = html.slice(routeStart, routeEnd);
const runRestore = (hash, canteens, gateways) => {
  const fakeLocation = { hash };
  const select = { value: '' };
  const history = { replaceState(_state, _title, next) { fakeLocation.hash = next; }, pushState() {} };
  return new Function('location', 'history', '$', 'resources', 'isAdmin', 'selectView', 'activeGatewayID', 'activeSettingsPanel', 'showSettingsPanel', `${restoreCode};const result=restoreRouteAfterResources();return {result,activeGatewayID,activeSettingsPanel,hash:location.hash}`)(fakeLocation, history, id => id === 'canteenOpsSelect' ? select : null, { canteens, gateways }, () => false, () => {}, '', 'organization', () => {});
};
let verified = runRestore('#canteen?department=dept-1&gateway=gw-1', [{ id: 'dept-1' }], [{ gatewayId: 'gw-1', canteenId: 'dept-1' }]);
if (verified.result.gateway !== 'gw-1' || verified.activeGatewayID !== 'gw-1') throw new Error('valid gateway restore failed');
verified = runRestore('#canteen?department=deleted&gateway=gone', [{ id: 'dept-1' }], []);
if (verified.result.view !== 'canteen' || verified.activeGatewayID || verified.hash !== '#canteen?department=dept-1') throw new Error('invalid route fallback failed');
verified = runRestore('#canteen?department=deleted&gateway=gone', [], []);
if (verified.result.view !== 'overview' || verified.activeGatewayID || verified.hash !== '#overview') throw new Error('empty-resource fallback failed');
const workspaceOpenCode = html.slice(html.indexOf('window.openCanteenWorkspace=async'),html.indexOf('window.openGatewayWorkspace=async function(id)'));
for (const entry of ['currentDepartments()', 'filteredGateways()', 'writeWorkspaceRoute()', 'await loadVisibleGatewayDetails()']) {
  if (!workspaceOpenCode.includes(entry)) throw new Error('workspace scope or refresh guard missing: '+entry);
}
const gatewayOpenCode = html.match(/openGatewayWorkspace=async function\(gatewayId\)\{[\s\S]*?\};\nshowScanResults/)[0];
if (!gatewayOpenCode.includes("renderCanteenOps();selectView('canteen')") || !gatewayOpenCode.includes("if(request===canteenViewRequest&&readRoute().view==='canteen')alert(e.message)")) throw new Error('gateway entry render/error guard missing');
for (const required of [
  'function readRoute()', 'function routeHash(view)', 'function restoreRouteAfterResources()',
  'async function restoreRouteNavigation()', "activeGatewayID='';",
  '/admin-ui.css?v='
]) {
  if (!html.includes(required)) throw new Error(`missing ${required}`);
}
const server = fs.readFileSync('server-go/cmd/server/main.go', 'utf8');
if (!server.includes('Cache-Control", "no-cache"')) throw new Error('admin no-cache missing');
const auditSection = html.match(/<section class="page-section view-hidden" data-page="audits">[\s\S]*?<\/section>/)[0];
if (auditSection.includes('loadAudits()') || auditSection.includes('刷新记录')) throw new Error('duplicate audit refresh control remains');
if (!html.includes('onclick="loadAll()"') || !html.includes('aria-label="刷新"')) throw new Error('global refresh control missing');
const loadAllCode = html.match(/async function loadAll\(\)\{[\s\S]*?\nasync function loadCanteenScans/)[0];
if (!loadAllCode.includes('loadAudits()') || !loadAllCode.includes('restoreRouteAfterResources()')) throw new Error('global refresh no longer reloads audits or preserves route');
for (const retired of ['deviceEditDialog', 'deviceEditButton', 'ensureDeviceEditControl', 'openDeviceEdit', 'saveDeviceMetadata', 'deviceEditName', 'deviceEditIPMode']) {
  if (html.includes(retired)) throw new Error(`retired device-metadata editor remains: ${retired}`);
}
if (!html.includes('function editFixedName(id,name)') || !html.includes("'/name':'/fix'")) throw new Error('fixed-device name editor or route regressed');
if (!html.includes("const showDeviceBase=showDevice;") || !html.includes("showDevice=async function(id){await showDeviceBase(id)")) throw new Error('device detail wrapper has an empty DOM reference');
for (const requiredReadOnlyField of ["['类型',x.type]", "['当前 IP',x.currentIp]", "['HTTP 标题',x.httpTitle]"]) {
  if (!html.includes(requiredReadOnlyField)) throw new Error(`device detail no longer displays ${requiredReadOnlyField}`);
}
for (const connectionField of ['d.current_ip::text', 'd.web_port', 'd.ssh_port', "COALESCE(web_protocol,'')"]) {
  if (!server.includes(connectionField)) throw new Error(`connection source field missing: ${connectionField}`);
}
if (html.includes('fixedDeviceType')) throw new Error('fixed-device type field or reference remains');
const fixedDialog = html.match(/<dialog id="fixedDeviceDialog"[\s\S]*?<\/dialog>/)[0];
if (fixedDialog.includes('设备类型') || !fixedDialog.includes('fixedDeviceName') || !fixedDialog.includes('fixedDeviceIP')) throw new Error('fixed-device dialog fields are incorrect');
const saveFixedDeviceCode = html.match(/async function saveFixedDevice\(event\)\{[\s\S]*?\n\/\/ The canteen workspace/)[0];
if (/\btype\s*:/.test(saveFixedDeviceCode)) throw new Error('fixed-device request still sends type');
const css = fs.readFileSync('server-go/web/admin-ui.css', 'utf8');
for (const required of [
  'function trashRows(entries)',
  'class="table-scroll admin-table platform-settings-table trash-table"',
  'class="admin-empty-cell">暂无已删除项目。',
  'id="managementBatchRestore"',
  'button.disabled=!selected',
  'class="table-scroll admin-table platform-settings-table ${extraClass}"'
]) if (!html.includes(required)) throw new Error(`shared management table contract missing: ${required}`);
for (const required of [
  '.management-refactor{--admin-control-height:38px;--admin-table-x:20px;--admin-table-y:12px}',
  '.management-refactor .admin-table th:last-child,.management-refactor .admin-table td:last-child{width:1%;padding-right:var(--admin-table-x);text-align:right;white-space:nowrap}',
  '.management-refactor .admin-empty-cell{min-height:132px;'
]) if (!css.includes(required)) throw new Error(`shared management table CSS missing: ${required}`);
if (!html.includes('class="audit-table"') || !css.includes('.table-scroll .audit-table th:first-child,.table-scroll .audit-table td:first-child{padding-left:24px;text-align:left;vertical-align:middle}') || !css.includes('@media(max-width:600px){.table-scroll .audit-table th:first-child,.table-scroll .audit-table td:first-child{padding-left:16px}')) throw new Error('audit first-column padding CSS missing');
for (const stale of ['.gateway-workspace>header{display:flex;justify-content:space-between;align-items:flex-start;gap:18px;padding:18px 18px 20px', '.gateway-workspace>header{padding-bottom:18px}', '.gateway-devices{padding:14px 18px 18px}', '.gateway-devices-head{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:10px']) if (html.includes(stale)) throw new Error(`stale gateway spacing rule remains: ${stale}`);
if (!css.includes('.gateway-workspace>header{display:flex;align-items:flex-start;justify-content:space-between;gap:18px;padding:20px 24px;border-bottom:1px solid var(--line)}') || !css.includes('.gateway-devices-head{display:flex;align-items:center;justify-content:space-between;gap:12px;margin:0;padding:16px 0;font-weight:700}') || !css.includes('.gateway-devices-head>span,.gateway-devices-head>button{margin:0}')) throw new Error('unified gateway detail spacing CSS missing');
if (!html.includes('gateway-device-table--fixed') || !html.includes('gateway-device-table--discovered') || !html.includes('gateway-device-actions-head"><span>操作</span>') || !html.includes('gateway-device-actions gateway-device-actions--${kind}')) throw new Error('gateway action slot structure missing');
if (!css.includes('.gateway-device-table--fixed{--gateway-action-slot:88px}.gateway-device-table--discovered{--gateway-action-slot:184px}') || !css.includes('.gateway-device-table .gateway-device-actions-head>span{display:inline-block;width:var(--gateway-action-slot);text-align:center}') || !css.includes('.gateway-device-actions{display:flex;width:var(--gateway-action-slot);justify-content:flex-end')) throw new Error('gateway action slot CSS missing');
if (css.includes('.device-action-trigger{font:inherit') || !html.includes('button{cursor:pointer;border-color:var(--ui-line);font-weight:600}') || !css.includes('.device-action-popover,.device-action-popover button{font:inherit;font-weight:inherit;line-height:inherit}') || !html.includes("menu.style.font=getComputedStyle(trigger).font")) throw new Error('device action button font cascade is incorrect');
if (!html.includes('<span class="canteen-card-main"><strong>${esc(c.name)}</strong><small>') || html.includes('canteen-card-head')) throw new Error('overview card structure is not two-line left content');
if (!css.includes('.dashboard .canteen-card{display:flex;') || !css.includes('align-items:center;justify-content:space-between') || !css.includes('.dashboard .canteen-card-main{display:grid;min-width:0;gap:2px}')) throw new Error('overview card centering CSS missing');
if (html.includes('device-action-menu') || !html.includes('class="device-action-trigger" aria-haspopup="menu" aria-expanded="false"') || !html.includes("onclick='toggleDeviceActionMenu")) throw new Error('device action trigger markup missing');
if (!css.includes('td,th{vertical-align:middle}') || !css.includes('.gateway-device-table{overflow-x:auto}') || css.includes('.gateway-device-table{overflow:visible}')) throw new Error('table alignment or overflow rule missing');
const metricsStart = html.indexOf('function gatewayCardMetrics(g)');
const metricsEnd = html.indexOf('function renderCanteenOps()', metricsStart);
const gatewayCardMetrics = new Function(`${html.slice(metricsStart, metricsEnd)};return gatewayCardMetrics`)();
const normalMetrics = gatewayCardMetrics({ uptimeSeconds: 93784, cpuPercent: 12.5, memoryTotalBytes: 8 * 1073741824, memoryUsedBytes: 3 * 1073741824 });
if (!normalMetrics.includes('gateway-card-metrics') || !normalMetrics.includes('1天 2小时') || !normalMetrics.includes('12.5%') || !normalMetrics.includes('3.0 / 8.0 GB')) throw new Error('normal gateway metric render failed');
const missingMetrics = gatewayCardMetrics({});
if ((missingMetrics.match(/待上报/g) || []).length !== 3) throw new Error('missing gateway metrics must not invent values');
const longMetrics = gatewayCardMetrics({ uptimeSeconds: 123 * 86400 + 5 * 3600, memoryTotalBytes: 2 * 1073741824, memoryUsedBytes: 1 * 1073741824 });
if (!longMetrics.includes('123天 5小时') || !longMetrics.includes('viewBox="0 0 24 24"')) throw new Error('long uptime or static SVG render failed');
if (!css.includes('.gateway-list .gateway-card-metrics{display:grid;grid-template-columns:repeat(3,minmax(0,1fr))')) throw new Error('gateway metric three-column CSS missing');
const deviceActionsCode = html.match(/function deviceActions\(x\)\{[\s\S]*?\nfunction gatewayDeviceRows/)[0].replace(/\nfunction gatewayDeviceRows$/, '');
const renderActions = new Function('js', 'isAdmin', `${deviceActionsCode};return deviceActions`) (value => JSON.stringify(value).replace(/"/g, '&quot;'), () => true);
const renderedActions = renderActions({ id: 'dev-1', isFixed: true, webPort: 80, sshPort: 22, name: '设备' });
const decodeAttribute = value => value.replace(/&quot;/g, '"').replace(/&amp;/g, '&');
const triggerHandler = decodeAttribute([...renderedActions.matchAll(/onclick=(['"])(.*?)\1/g)].map(match => match[2])[0]);
new Function(triggerHandler);
const encodedItems = JSON.parse(triggerHandler.match(/decodeURIComponent\((.*)\)\)$/)[1]);
const decodedItems = decodeAttribute(decodeURIComponent(encodedItems));
for (const handler of [...decodedItems.matchAll(/onclick=(['"])(.*?)\1/g)].map(match => match[2])) { try { new Function(handler); } catch (error) { throw new Error(`invalid decoded handler ${handler}: ${error.message}`); } }
const menuStart = html.indexOf('function deviceActionMenuPosition(');
const menuEnd = html.indexOf('function closeDeviceActionMenu()', menuStart);
const menuPosition = new Function(`${html.slice(menuStart, menuEnd)};return deviceActionMenuPosition`)();
let placed = menuPosition({ left: 200, right: 240, top: 700, bottom: 730 }, 154, 180, 320, 800);
if (!placed.above || placed.left !== 86 || placed.top >= 700) throw new Error('menu upward/clamp geometry failed');
placed = menuPosition({ left: 5, right: 25, top: 20, bottom: 45 }, 154, 160, 180, 300);
if (placed.above || placed.left !== 8 || placed.top !== 51) throw new Error('menu narrow viewport geometry failed');
const stateStart = html.indexOf('let activeDeviceActionMenu=null;');
const stateEnd = html.indexOf('function positionDeviceActionMenu()', stateStart);
const menuState = new Function('window', `${html.slice(stateStart, stateEnd)};return {open(value){activeDeviceActionMenu=value},closeDeviceActionMenu,get value(){return activeDeviceActionMenu}}`)({ innerWidth: 320, innerHeight: 800 });
const trigger = { expanded: '', setAttribute(_name, value) { this.expanded = value; } };
let removed = false;
menuState.open({ trigger, menu: { remove() { removed = true; } } });
menuState.closeDeviceActionMenu();
if (!removed || trigger.expanded !== 'false' || menuState.value !== null) throw new Error('menu close state failed');
if (!html.includes("pointerdown',event=>{if(activeDeviceActionMenu") || !html.includes("event.key==='Escape'&&activeDeviceActionMenu") || !html.includes("window.addEventListener('resize',closeDeviceActionMenu)")) throw new Error('menu outside/Escape/viewport close handlers missing');
console.log(`admin navigation source and script syntax: PASS (${scripts.length} scripts)`);
