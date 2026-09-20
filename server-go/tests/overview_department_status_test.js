const fs = require('fs');

const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const start = html.indexOf('function departmentGatewayStatus(gateways)');
const end = html.indexOf('\nfunction renderOverview()', start);
if (start < 0 || end < 0) throw new Error('department gateway status helper missing');
const departmentGatewayStatus = new Function(`${html.slice(start, end)}; return departmentGatewayStatus`)();

const unbound = departmentGatewayStatus([]);
if (unbound.label !== '未绑定网关' || unbound.online) throw new Error('zero bound gateways must render as unbound');

const offline = departmentGatewayStatus([{gatewayId: 'bound-offline', canteenId: 'dept-a', connected: false, status: 'online'}]);
if (offline.label !== '离线' || offline.online) throw new Error('explicit connected=false must win over legacy status');

const online = departmentGatewayStatus([{gatewayId: 'bound-online', canteenId: 'dept-a', connected: false}, {gatewayId: 'bound-online-2', canteenId: 'dept-a', connected: true}]);
if (online.label !== '在线' || !online.online) throw new Error('any connected bound gateway must render online');

console.log('overview department gateway status checks passed');
