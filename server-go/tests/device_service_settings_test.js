const fs=require('fs'),assert=require('node:assert/strict');
const html=fs.readFileSync('server-go/web/admin.html','utf8');
const line=html.split('\n').find(x=>x.startsWith('async function saveSSHSettings('));
assert(line&&line.includes('serviceEndpoint')&&line.includes('web:{enabled:webEnabled}')&&line.includes('ssh:{enabled:sshEnabled}'));
function field(value='',checked=false){return {value,checked,hidden:false,disabled:false,textContent:''}}
async function save(values,target={kind:'device',id:'device-a',serviceEndpoint:'/api/v1/devices/device-a/service-settings',directConfigured:true}){
 const nodes={deviceWebEnabled:field('',values.webEnabled),deviceSSHEnabled:field('',values.sshEnabled),deviceWebPort:field(values.webPort||'80'),deviceWebProtocol:field(values.protocol||'http'),sshPort:field(values.sshPort||'22'),sshCredentialMode:field(values.mode||'identity'),sshIdentity:field(values.identity||''),sshDirectUsername:field(values.username||'root'),sshDirectAuthType:field(values.authType||'password'),sshDirectPassword:field(values.password||''),sshDirectPrivateKey:field(values.privateKey||''),deviceSettingsType:field('ssh'),deviceWebFields:field(),sshSettingsError:field()};
 let request,closed=false,refreshed=false;
 const runner=new Function('$','api','loadAll','closeSSHSettingsDialog','sshSettingsTarget',line+';return saveSSHSettings;')(id=>nodes[id],async(url,init)=>{request={url,body:JSON.parse(init.body)};return{}},async()=>{refreshed=true},()=>{closed=true},target);
 await runner({preventDefault(){}});return {nodes,request,closed,refreshed};
}
(async()=>{
 let result=await save({webEnabled:false,sshEnabled:false});
 assert.deepEqual(result.request,{url:'/api/v1/devices/device-a/service-settings',body:{web:{enabled:false},ssh:{enabled:false}}});
 assert(result.closed&&result.refreshed,'service save must refresh the device menu');
 result=await save({webEnabled:true,sshEnabled:true,protocol:'https',webPort:'443',sshPort:'2222',identity:'identity-a'});
 assert.deepEqual(result.request.body,{web:{enabled:true,protocol:'https',port:443},ssh:{enabled:true,port:2222,identityId:'identity-a'}});
 result=await save({webEnabled:false,sshEnabled:true,sshPort:'22',mode:'direct',username:'root',password:''});
 assert.equal(result.request.body.ssh.password,undefined,'empty direct password must not overwrite a retained secret');
 assert.equal(result.request.body.ssh.username,'root');
 console.log('device service settings: independent atomic switches and retained secrets: PASS');
})().catch(error=>{console.error(error);process.exit(1)});
