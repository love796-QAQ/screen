const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const html = fs.readFileSync('server-go/web/admin.html', 'utf8');
assert.match(html,/ops:authenticated/,'workspace bootstrap must wait for the real authentication completion event');
assert.doesNotMatch(html,/setTimeout\(bootstrapWorkspace\s*,\s*50\)/,'workspace bootstrap must not poll forever while logged out');
for (const [,script] of html.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/gi)) new Function(script);
const loader = html.slice(html.indexOf(' function selectedStation(visible)'),html.indexOf(' const wideConsole=')) + html.slice(html.indexOf(' async function loadVisibleGatewayDetails()'), html.indexOf(' function deviceRows(gateway)'));
const wrapper = html.match(/ loadAll=async function\(\)\{const token=[^\n]+/)[0];
async function run(fail) {
 const events=[];
 const c={wideConsole:{matches:true},state:{request:0,scanLoading:{},gateway:''},canteenScans:{},scanClientErrors:{},
  normalize(){events.push('normalize')},filteredGateways:()=>[{gatewayId:'g'}],
  renderCanteenOps(){events.push('render')},scheduleWorkspaceScanPoll(){},
  api:async()=>{events.push('scan');if(fail)throw Error('offline');return []},
  RemoteOpsAuth:{read:()=>({token:'t'})},tenantBootstrapToken:'t',
  managementLoadAllBase:async()=>true,
  ManagementSettings:{refresh:async()=>{events.push('organization')}},
  readRoute:()=>({view:'canteen'}),console};
 vm.createContext(c);vm.runInContext(loader+'\nrefreshCanteenContext=loadVisibleGatewayDetails;\n'+wrapper,c);
 await c.loadAll();
 assert(events.indexOf('organization')<events.indexOf('scan'));
 assert.equal(c.state.scanLoading.g,undefined);
 if(fail) assert.equal(c.scanClientErrors['load:g'],'offline');
 else assert.equal(c.canteenScans.g.length,0);
 c.api=async()=>[];await c.refreshCanteenContext();
 assert.equal(c.scanClientErrors['load:g'],undefined);
 assert.equal(c.canteenScans.g.length,0);
}
(async()=>{await run(false);await run(true);console.log('workspace scan bootstrap and retry: PASS')})().catch(e=>{console.error(e);process.exitCode=1});
