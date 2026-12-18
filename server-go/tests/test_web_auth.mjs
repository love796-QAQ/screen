import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

const web = new URL('../web/', import.meta.url);
const authSource = readFileSync(new URL('auth.js', web), 'utf8');
const admin = readFileSync(new URL('admin.html', web), 'utf8');
const terminal = readFileSync(new URL('terminal.html', web), 'utf8');
const sftp = readFileSync(new URL('sftp.html', web), 'utf8');

function response(status = 200, body = {}) {
  return { status, ok: status >= 200 && status < 300, text: async () => typeof body === 'string' ? body : JSON.stringify(body), json: async () => body };
}

function authHarness(handler = () => response()) {
  const requests = [];
  const context = vm.createContext({ Headers, URL, location: new URL('http://console.example.test/admin'), fetch: async (url, options = {}) => {
    const request = { url: String(url), options }; requests.push(request); return handler(request);
  }});
  context.window = context;
  vm.runInContext(authSource, context, { filename: 'auth.js' });
  return { requests, auth: context.RemoteOpsAuth };
}

test('authentication helper keeps normal operator logins in the HttpOnly cookie flow', async () => {
	const h = authHarness(); h.auth.setToken({ username: 'operator', role: 'operator' });
	assert.equal(h.auth.token(), 'cookie-session'); await h.auth.request('/api/v1/devices');
	assert.equal(h.requests.length, 1); assert.equal(h.requests[0].options.credentials, 'same-origin');
	assert.equal(h.requests[0].options.headers, undefined); assert.equal(authSource.includes('localStorage'), false);
});

test('authentication helper never exposes a bearer credential', async () => {
	const h = authHarness(); h.auth.setToken({ username: 'operator' }); await h.auth.request('/api/v1/sessions');
	assert.equal(h.requests[0].options.headers, undefined);
	assert.equal(h.requests[0].url.includes('access_token'), false); assert.equal(authSource.includes('Authorization'), false);
});

test('authentication helper rejects cross-origin targets before making a request', async () => {
	const h = authHarness(); h.auth.setToken({ username: 'operator' });
  await assert.rejects(h.auth.request('https://other.example.test/api'), /Cross-origin/); assert.equal(h.requests.length, 0);
});

test('a 401 clears the in-memory login state', async () => {
	const h = authHarness(() => response(401, 'expired')); let update;
	h.auth.subscribe(state => { update = state; }); h.auth.setToken({ username: 'operator' });
  await assert.rejects(h.auth.request('/api/v1/devices'), /登录已失效/); assert.equal(h.auth.token(), ''); assert.equal(update.reason, 'unauthorized');
});

test('logout revokes the server cookie and clears local state even if the server fails', async () => {
	const h = authHarness(() => response(503, 'temporarily unavailable')); h.auth.setToken({ username: 'operator' });
  await assert.rejects(h.auth.logout(), /temporarily unavailable/); assert.equal(h.auth.token(), '');
  assert.equal(h.requests.length, 1); assert.equal(h.requests[0].url, '/api/v1/auth/logout'); assert.equal(h.requests[0].options.credentials, 'same-origin');
});

test('administration UI has no remote-session page and keeps session history in audit', () => {
  assert.equal(admin.includes('data-view="sessions"'), false); assert.equal(admin.includes('>远程会话<'), false);
  assert.equal(admin.includes("$('sessions')"), false); assert.match(admin, /操作审计/); assert.match(admin, /loadAudits/);
});

test('administration UI verifies the browser session on startup without a guest error popup', () => {
  assert.match(admin, /void loadAll\(\);/);
  assert.match(admin, /await RemoteOpsAuth\.restore\(\)/);
  assert.match(admin, /console\.warn\('organization administration unavailable',e\)/);
});

test('expired sessions do not leave the previous workspace visible behind the login screen', () => {
  assert.match(admin, /\.app-shell\{visibility:hidden;pointer-events:none;user-select:none\}/);
  assert.match(admin, /\.authenticated \.app-shell\{visibility:visible;pointer-events:auto;user-select:auto\}/);
});
test('devices are reached through the canteen and gateway hierarchy, not a global navigation page', () => {
  assert.match(admin, /data-view="canteen"[^>]*>运维工作台</);
  assert.equal(admin.includes('data-view="devices"'), false);
  assert.equal(admin.includes('data-page="devices"'), false);
  assert.match(admin, /组织、部门、网关与设备的分层运维控制台/);
  assert.match(admin, /openGatewayWorkspace=async function\(gatewayId\)/);
  assert.match(admin, /backToCanteenGateways=function\(\)/);
  assert.match(admin, /function gatewayDeviceRows\(gatewayId,devices\)/);
  assert.match(admin, /gatewayDeviceRows\(gatewayId,devices\)/);
  assert.match(admin, /进入网关/);
  assert.equal(admin.includes('>查看设备<'), false);
});

test('gateway actions use validated dialogs instead of browser prompts', () => {
  assert.equal(admin.includes('prompt('), false);
  assert.match(admin, /id="scanDialog"/);
  assert.match(admin, /id="temporaryAccessDialog"/);
  assert.match(admin, /id="diagnosticDialog"/);
  assert.match(admin, /function saveGatewayScan\(event\)/);
  assert.match(admin, /function saveTemporaryAccess\(event\)/);
  assert.match(admin, /function saveNetworkDiagnostic\(event\)/);
});

test('temporary access exposes file management through the SFTP session flow', () => {
  assert.match(admin, /data-type="sftp"[^>]*>文件管理</);
  assert.match(admin, /const type=\$\('temporaryType'\)\.value,ssh=\['ssh','sftp'\]\.includes\(type\)/);
  assert.match(admin, /type:type==='sftp'\?'ssh':type/);
  assert.match(admin, /else if\(type==='sftp'\)openSftp\(session\.id,page\)/);
  assert.match(admin, /if\(!identityId\)throw Error\('请选择 SSH 身份'\)/);
});

test('web access is created by a same-origin POST and opened without passing a credential', () => {
  assert.match(admin, /\/web-launch',{method:'POST',body:'\{\}'/); assert.match(admin, /window\.open\('about:blank','_blank'\)/); assert.match(admin, /page\.location\.replace\(launch\.url\)/);
  assert.match(admin, /key\.toLowerCase\(\)==='access_token'/); assert.equal(admin.includes('adminToken'), false);
});

test('discovered Web services open directly without a protocol and port dialog', () => {
  assert.equal(admin.includes('id="webSessionDialog"'), false);
  assert.equal(admin.includes('openWebSessionDialog'), false);
  assert.match(admin, /function openDetectedWeb\(deviceId\)/);
  assert.match(admin, /JSON\.stringify\(\{deviceId,type:'web',purpose:'web_request'\}\)/);
  assert.match(admin, /Server chooses the service discovered by the latest scan/);
  assert.match(admin, /临时访问.*手动指定协议和端口/);
});

test('refresh permits reconnection but explicit disconnect closes the session', () => {
  const sshLife=readFileSync(new URL('terminal-session.js',web),'utf8');
  const fileLife=readFileSync(new URL('sftp-session.js',web),'utf8');
	assert.match(terminal, /\/vendor\/xterm\/xterm\.js/);
	assert.match(sshLife, /term\.onData/);
	assert.match(sshLife, /type:'resize'/);
  for (const source of [sshLife,fileLife]) {
    assert.match(source,/pagehide/);
    assert.match(source,/method:'DELETE'/);
    assert.match(source,/addEventListener\('online'/);
  }
  assert.match(fileLife,/sessionStorage\.getItem/);
  assert.match(fileLife,/attachmentId/);
  assert.doesNotMatch(sshLife,/pagehide',\(\)=>stop/);
  assert.match(sftp, /id="close" class="danger"/);
  assert.match(sftp, /url\+'\/sftp\/rename'/);
  assert.match(sftp, /\['重命名',\(\)=>renameEntry/);
  assert.equal(sftp.includes('X-SSH-Username'), false);
  assert.equal(sftp.includes('X-SSH-Password'), false);
  assert.equal(sftp.includes('id="username"'), false);
});

test('SSH-capable devices expose terminal and file-management entry points', () => {
  assert.match(admin, /openDeviceFiles\(\$\{js\(x\.id\)\}\)/);
  assert.match(admin, /function openDeviceFiles\(deviceId\)/);
  assert.match(admin, /deviceId,type:'ssh'/);
  assert.match(admin, /openSftp\(x\.id,page\)/);
});

test('SSH settings show stored host-key trust without creating a remote session', () => {
  assert.match(admin, /function loadSSHHostTrustStatus\(\)/);
  assert.match(admin, /'\/ssh-host-trust'/);
  assert.match(admin, /已保存信任/);
  assert.match(admin, /尚未信任/);
  assert.match(admin, /连接时仍会核对/);
  assert.equal(admin.includes("ssh-host-trust',{method:'POST'"), false);
});

test('device details show every discovered service rather than only one default port', () => {
  assert.match(admin, /function discoveredServicesLabel\(services\)/);
  assert.match(admin, /\['发现服务',discoveredServicesLabel\(x\.discoveredServices\)\]/);
});

test('all operator pages load the shared authentication helper before inline code', () => {
  for (const [name, page] of Object.entries({ admin, terminal, sftp })) {
    assert.match(page, /<script src="\/auth\.js(?:\?[^\"]*)?"/); assert.ok(page.includes('name="referrer" content="no-referrer"'), name);
  }
});
