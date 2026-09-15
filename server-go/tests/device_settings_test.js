const fs=require('fs'),assert=require('node:assert/strict');
const html=fs.readFileSync('server-go/web/admin.html','utf8');
const lines=html.split('\n');
const actionSource=lines.find(x=>x.startsWith('function deviceActions('));
const actions=new Function('js','isAdmin',actionSource+';return deviceActions')(JSON.stringify,()=>true);
for(const ports of [{},{webPort:80},{sshPort:22},{webPort:443,sshPort:22}]){
 const menu=decodeURIComponent(actions({id:'device',isFixed:true,...ports}));
 assert.equal((menu.match(/>设置<\/button>/g)||[]).length,1);
 assert(!menu.includes('>SSH 设置<'));
}
const nodes={deviceSettingsType:{value:'web'},deviceWebFields:{},deviceSSHFields:{},sshPort:{},settingsNewIdentity:{},sshSettingsError:{},deviceSettingsTypeButtons:{querySelectorAll(){return []}}};
const change=new Function('$',lines.find(x=>x.startsWith('function syncTypeSegment('))+'\n'+lines.find(x=>x.startsWith('function switchDeviceSettingsType('))+';return switchDeviceSettingsType')(id=>nodes[id]);
change();assert(nodes.sshPort.disabled);assert(nodes.deviceSSHFields.hidden);assert(!nodes.deviceWebFields.hidden);
nodes.deviceSettingsType.value='ssh';change();assert(!nodes.sshPort.disabled);assert(!nodes.deviceSSHFields.hidden);assert(nodes.deviceWebFields.hidden);
const server=fs.readFileSync('server-go/cmd/server/main.go','utf8');
assert(server.includes('web_settings_manual OR is_fixed'));
assert(server.includes('ssh_settings_manual OR is_fixed'));
assert(server.includes('"/service-settings"'));
console.log('unified device settings menus, switching, and scan preservation: PASS');
