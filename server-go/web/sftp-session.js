/* SFTP connection lifetime. Mutating operations are never retried. */
(function(){
  'use strict';
  const retry=new RemoteSessionRetry.Retry(),button=$('reconnect');
  const storageKey='remote-ops-sftp-path:'+id;
  let attachment='',connected=false,connecting=false,stopped=false,suspended=false,closed=false,lastTouch=0;
  function savedPath(){try{return sessionStorage.getItem(storageKey)||'/tmp'}catch(_){return '/tmp'}}
  function remember(path){try{sessionStorage.setItem(storageKey,path)}catch(_){}}
  function detach(){
    const current=attachment;attachment='';
    if(!current||!RemoteOpsAuth.token())return;
    void RemoteOpsAuth.request(url+'/detach',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({attachmentId:current}),keepalive:true}).catch(()=>{});
  }
  function close(){
    if(closed)return;
    closed=true;
    stopped=true;connected=false;retry.cancel();button.hidden=true;
    if(id&&RemoteOpsAuth.token())void RemoteOpsAuth.request(url,{method:'DELETE',keepalive:true}).catch(()=>{});
    attachment='';++loadGeneration;setBusy(false);say('会话已由用户关闭','error');
  }
  function stop(message,release=false){
    if(stopped)return;
    stopped=true;connected=false;retry.cancel();button.hidden=true;++loadGeneration;
    if(release&&id&&RemoteOpsAuth.token())void RemoteOpsAuth.request(url,{method:'DELETE',keepalive:true}).catch(()=>{});
    if(release)attachment='';else detach();
    setBusy(false);say(message,'error');
  }
  function schedule(message){
    if(stopped||suspended)return;
    button.hidden=false;
    if(!navigator.onLine){say(message+'，等待网络恢复','error');return}
    if(!RemoteSessionRetry.automatic()){say(message+'，请手动重连','error');return}
    say(message+'，正在等待重连','error');
    retry.schedule(()=>void connect());
  }
  function failure(error,uncertain=false){
    if(stopped||suspended)return true;
    if(RemoteSessionRetry.unavailable(error)){
      stop('会话已过期、撤销或无权访问，请从管理页重新打开。');return true;
    }
    if(error?.status===502&&/认证失败|主机密钥|身份不可用|权限/.test(error.message)){
      stop('SSH 连接失败，请检查设备的 SSH 设置后重新打开文件管理。',true);return true;
    }
    if(RemoteSessionRetry.transient(error)){
      connected=false;++loadGeneration;detach();setBusy(false);
      const message=uncertain?'连接中断，请重连后核对操作结果':'连接中断';
      schedule(message);return true;
    }
    return false;
  }
  async function connect(){
    if(stopped||suspended||connecting||connected)return;
    retry.cancel();connecting=true;button.hidden=true;
    try{
      if(!id){stop('缺少会话 ID，请从管理页重新打开文件管理。');return}
      if(!navigator.onLine){schedule('网络已断开');return}
      say('正在验证文件管理连接','loading');
      const me=await RemoteOpsAuth.restore();
      if(stopped||suspended)return;
      if(!me){stop('登录已失效，请返回管理页重新登录。');return}
      pageToken=RemoteOpsAuth.token();
      const joined=await RemoteOpsAuth.json(url+'/attach',{method:'POST',body:'{}'});
      if(!joined.attachmentId)throw Error('无法附加文件管理会话');
      attachment=joined.attachmentId;
      if(stopped||suspended){detach();return}
      const trust=await RemoteOpsHostTrust.gate(id);
      if(stopped||suspended){detach();return}
      if(trust.ok===false){stop(trust.reason||'SSH 主机密钥未确认。',true);return}
      connected=true;retry.reset();lastTouch=0;button.hidden=true;controls(true);
      $('path').value=loadedPath||savedPath();
      await load();
    }catch(error){
      if(!failure(error))stop(RemoteOpsHostTrust.message(error));
    }finally{connecting=false}
  }
  function authChanged(state){
    pageToken=state.token;
    if(!state.token){
      $('file').value='';updateFileCount();entries=[];clearSelection();$('rows').innerHTML='';
      stop(state.message||'登录已失效，请返回管理页重新登录。');
    }
  }
  function activity(event){
    if(event.target.closest?.('#close')||!event.isTrusted||!connected||!attachment||Date.now()-lastTouch<30000)return;
    lastTouch=Date.now();
    const current=attachment;
    void RemoteOpsAuth.json(url+'/activity',{method:'POST',body:JSON.stringify({attachmentId:current})})
      .catch(error=>{if(attachment===current)failure(error)});
  }
  button.onclick=()=>{retry.reset();void connect()};
  $('close').onclick=()=>{close();window.close()};
  RemoteOpsAuth.subscribe(authChanged);
  for(const name of ['pointerdown','keydown','touchstart','wheel','paste'])document.addEventListener(name,activity,{passive:true});
  window.addEventListener('offline',()=>{
    retry.cancel();if(stopped||suspended)return;
    connected=false;++loadGeneration;detach();setBusy(false);schedule('网络已断开，请核对正在执行的操作');
  });
  window.addEventListener('online',()=>{
    if(stopped||suspended||connected)return;
    retry.reset();if(RemoteSessionRetry.automatic())void connect();else schedule('网络已恢复');
  });
  window.addEventListener('pagehide',()=>{suspended=true;connected=false;retry.cancel();detach()});
  window.addEventListener('pageshow',event=>{
    if(!event.persisted)return;
    suspended=false;if(RemoteSessionRetry.automatic())void connect();else schedule('页面已恢复');
  });
  window.SftpSession={get connected(){return connected},failure,remember,close};
  void connect();
})();
