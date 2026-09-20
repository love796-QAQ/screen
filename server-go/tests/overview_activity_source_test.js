const fs = require('fs');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
const overview = html.slice(html.indexOf('function renderOverview()'), html.indexOf('\nfunction renderOrganization()', html.indexOf('function renderOverview()')));
const loader = html.slice(html.indexOf('async function loadAll()'), html.indexOf('\nfunction latestGatewayScan', html.indexOf('async function loadAll()')));
const audits = html.slice(html.indexOf('function renderAudits('), html.indexOf('\nlet auditRequest=', html.indexOf('function renderAudits(')));

if (!loader.includes('loadAudits()') || loader.indexOf('loadAudits()') > loader.indexOf('renderOverview()')) throw new Error('overview must wait for the organization audit source');
if (!overview.includes('(auditRows||[]).slice(0,6)')) throw new Error('overview must use organization audit rows');
if (overview.includes('canteenOperations||[]')) throw new Error('overview must not depend on one selected canteen');
if (!overview.includes('item.gatewayId||\'-\'')) throw new Error('bound and unbound gateway audit rows must remain renderable');
if (!html.includes('<th>部门</th><th>网关 / 会话</th>')) throw new Error('audit table must label the department column');
if (audits.includes('x.schoolName')) throw new Error('audit table must not render the organization name');
console.log('overview organization audit source checks passed');
