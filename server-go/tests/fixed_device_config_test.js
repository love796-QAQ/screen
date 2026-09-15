const assert = require('assert');
const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const source = html.match(/function clearFixedDeviceSecrets\(\)[\s\S]*?\$\('fixedDeviceDialog'\)\.addEventListener\('close',clearFixedDeviceSecrets\);/)[0];
for (const required of ['fixedDeviceWebEnabled', 'fixedDeviceWebProtocol', 'fixedDeviceSSHEnabled', 'fixedDeviceSSHAuthType', 'fixedDeviceSSHPassword', 'fixedDeviceSSHPrivateKey', 'class="modal-shell"']) assert(html.includes(required), `missing ${required}`);

function run(config) {
  const ids = ['fixedDeviceName','fixedDeviceIP','fixedDeviceWebEnabled','fixedDeviceWebProtocol','fixedDeviceWebPort','fixedDeviceSSHEnabled','fixedDeviceSSHPort','fixedDeviceSSHUsername','fixedDeviceSSHAuthType','fixedDeviceSSHPassword','fixedDeviceSSHPrivateKey','fixedDeviceWebFields','fixedDeviceSSHFields','fixedDeviceSSHPasswordField','fixedDeviceSSHPrivateKeyField','fixedDeviceSSHAuthButtons','fixedDeviceSave','fixedDeviceError','fixedDeviceDialog'];
  const nodes = Object.fromEntries(ids.map(id => [id, { value: '', checked: false, hidden: false, disabled: false, textContent: '', className: '', addEventListener() {}, close() {} }]));
  Object.assign(nodes.fixedDeviceName, { value: '设备' }); Object.assign(nodes.fixedDeviceIP, { value: '192.168.1.20' });
  for (const [id, value] of Object.entries(config)) Object.assign(nodes[id], typeof value === 'object' ? value : { value });
  let sent; const runner = new Function('$', 'requireAdmin', 'api', 'loadAll', 'renderCanteenOps', `let fixedDeviceGatewayID='gw';${source};return saveFixedDevice;`)(id => nodes[id], () => {}, async (_url, init) => { sent = JSON.parse(init.body); return {}; }, async () => {}, () => {});
  return runner({ preventDefault() {} }).then(() => ({ sent, error: nodes.fixedDeviceError.textContent }));
}
(async () => {
  let out = await run({ fixedDeviceWebEnabled: { checked: true }, fixedDeviceWebProtocol: 'https', fixedDeviceWebPort: '443' }); assert.deepStrictEqual(out.sent, { gatewayId: 'gw', name: '设备', ip: '192.168.1.20', webEnabled: true, sshEnabled: false, webProtocol: 'https', webPort: 443 });
  out = await run({ fixedDeviceSSHEnabled: { checked: true }, fixedDeviceSSHPort: '22', fixedDeviceSSHUsername: 'root', fixedDeviceSSHAuthType: 'password', fixedDeviceSSHPassword: 'p' }); assert.equal(out.sent.sshPassword, 'p'); assert(!('sshPrivateKey' in out.sent));
  out = await run({ fixedDeviceSSHEnabled: { checked: true }, fixedDeviceSSHPort: '22', fixedDeviceSSHUsername: 'root', fixedDeviceSSHAuthType: 'private_key', fixedDeviceSSHPrivateKey: 'key' }); assert.equal(out.sent.sshPrivateKey, 'key'); assert(!('sshPassword' in out.sent));
  out = await run({ fixedDeviceWebEnabled: { checked: true }, fixedDeviceWebPort: '80', fixedDeviceSSHEnabled: { checked: true }, fixedDeviceSSHPort: '22', fixedDeviceSSHUsername: 'root', fixedDeviceSSHAuthType: 'password', fixedDeviceSSHPassword: 'p' }); assert.equal(out.sent.webPort, 80); assert.equal(out.sent.sshPort, 22);
  out = await run({}); assert.deepStrictEqual(out.sent, { gatewayId: 'gw', name: '设备', ip: '192.168.1.20', webEnabled: false, sshEnabled: false });
  out = await run({ fixedDeviceWebEnabled: { checked: true }, fixedDeviceWebPort: '0' }); assert.equal(out.sent, undefined); assert.match(out.error, /Web 端口/);
  console.log('fixed device configuration payload modes: PASS');
})().catch(error => { console.error(error); process.exit(1); });
