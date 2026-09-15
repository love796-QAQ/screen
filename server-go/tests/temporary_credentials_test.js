const fs=require('fs'),assert=require('assert/strict');
const html=fs.readFileSync('server-go/web/admin.html','utf8');
const fn=html.split('\n').find(x=>x.startsWith('async function saveTemporaryAccess('));
async function run(type,mode){
 const values={temporaryHost:'192.168.1.20',temporaryType:type,temporaryPort:'22',temporaryProtocol:'http',temporaryIdentity:'saved-id',temporaryCredentialMode:mode,temporaryUsername:'root',temporaryAuthType:'password',temporaryPassword:'test-password',temporaryPrivateKey:''};
 const nodes=Object.fromEntries(Object.entries(values).map(([k,v])=>[k,{value:v}]));
 nodes.temporaryAccessDialog={close(){}};nodes.temporaryAccessSave={};nodes.temporaryAccessMessage={};
 let body;
 const context={$:id=>nodes[id],openRemoteWindow:()=>({close(){}}),api:async(url,request)=>{body=JSON.parse(request.body);return{id:'session'}},openTerminal:()=>{},openSftp:()=>{},openWeb:()=>{},loadAudits:async()=>{}};
 await new Function(...Object.keys(context),'let temporaryGatewayID="gateway";'+fn+';return saveTemporaryAccess')(...Object.values(context))({preventDefault(){}});
 assert.equal(body.type,type==='sftp'?'ssh':type);
 if(type==='web'){assert(!('identityId' in body));assert(!('password' in body));}
 else if(mode==='identity'){assert.equal(body.identityId,'saved-id');assert(!('password' in body));}
 else{assert.equal(body.username,'root');assert.equal(body.authType,'password');assert.equal(body.password,'test-password');assert(!('privateKey' in body));assert(!('identityId' in body));}
}
(async()=>{for(const type of ['ssh','sftp','web'])for(const mode of ['identity','direct'])await run(type,mode);console.log('temporary SSH/SFTP credential payload isolation: PASS')})().catch(e=>{console.error(e);process.exit(1)});
