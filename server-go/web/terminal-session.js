(function(){
  'use strict';
  const id=new URLSearchParams(location.search).get('session'),url='/api/v1/sessions/'+encodeURIComponent(id);
  const host=document.getElementById('terminal'),target=document.getElementById('target'),state=document.getElementById('connectionState');
  const reconnect=document.getElementById('reconnectTerminal'),retry=new RemoteSessionRetry.Retry();
  const term=new Terminal({cursorBlink:true,scrollback:5000,fontFamily:'ui-monospace,SFMono-Regular,Consolas,"Liberation Mono",monospace',fontSize:14,theme:{background:'#070d17',foreground:'#dbeafe',cursor:'#93c5fd',selectionBackground:'#2563eb66',black:'#0f172a',brightBlack:'#64748b',green:'#34d399',brightGreen:'#6ee7b7',yellow:'#fbbf24',brightYellow:'#fcd34d',blue:'#60a5fa',brightBlue:'#93c5fd',red:'#fb7185',brightRed:'#fda4af',magenta:'#c084fc',brightMagenta:'#d8b4fe',cyan:'#22d3ee',brightCyan:'#67e8f9',white:'#e2e8f0',brightWhite:'#fff'}});
  term.open(host);
  let socket=null,decoder=new TextDecoder(),connected=false,stopped=false,connecting=false,suspended=false,hasConnected=false,sessionClosed=false,token='',resizeTimer;
  const setState=(text,kind='')=>{state.textContent=text;state.className='state '+kind};
  const notice=text=>term.writeln('\r\n'+text);
  function closeSession(){
    if(sessionClosed||!id||!RemoteOpsAuth.token())return;
    sessionClosed=true;
    void RemoteOpsAuth.request(url,{method:'DELETE',keepalive:true}).catch(()=>{});
  }
  function stop(text,release=false){
    if(stopped)return;
    stopped=true;connected=false;retry.cancel();reconnect.hidden=true;
    if(socket&&socket.readyState<2)socket.close();
    if(text)notice(text);
    setState('连接已关闭','error');
    if(release)closeSession();
  }
  function send(data){
    if(connected&&socket?.readyState===WebSocket.OPEN)socket.send(data);
  }
  function fit(){
    const cols=Math.max(20,Math.min(500,Math.floor((host.clientWidth-20)/8.45)));
    const rows=Math.max(5,Math.min(200,Math.floor((host.clientHeight-20)/17.3)));
    if(term.cols!==cols||term.rows!==rows)term.resize(cols,rows);
    send(JSON.stringify({type:'resize',cols,rows}));
  }
  function schedule(){
    if(stopped||suspended)return;
    reconnect.hidden=false;
    if(!navigator.onLine){setState('网络已断开，等待恢复','error');return}
    if(!RemoteSessionRetry.automatic()){setState('连接已断开，请手动重连','error');return}
    setState('连接已断开，正在等待重连','error');
    retry.schedule(()=>void connect());
  }
  async function connect(){
    if(stopped||suspended||connecting||socket&&socket.readyState<2)return;
    retry.cancel();connecting=true;reconnect.hidden=true;
    try{
      if(!id)throw Error('缺少会话 ID，请从管理页重新打开终端');
      if(!navigator.onLine){schedule();return}
      setState('正在验证连接');
      const me=await RemoteOpsAuth.restore();
      if(stopped||suspended)return;
      if(!me){stop('登录已失效，请返回管理页重新登录。');return}
      token=RemoteOpsAuth.token();
      const trust=await RemoteOpsHostTrust.gate(id);
      if(stopped||suspended)return;
      if(trust.ok===false){stop(trust.reason||'SSH 主机密钥未确认。',true);return}
      target.textContent=trust.target||trust.trust?.target||'SSH';
      const ws=new WebSocket(RemoteOpsAuth.authenticatedURL(url+'/terminal',true));
      socket=ws;ws.binaryType='arraybuffer';let failure='',ended=false;
      ws.onmessage=event=>{
        if(socket!==ws||stopped||suspended)return;
        if(typeof event.data!=='string'){term.write(decoder.decode(event.data,{stream:true}));return}
        let data;try{data=JSON.parse(event.data)}catch(_){return}
        if(data.ready){
          connected=true;retry.reset();reconnect.hidden=true;setState('已连接','online');
          if(hasConnected||performance.getEntriesByType('navigation')[0]?.type==='reload')notice('已建立新的 SSH shell，原 shell 和未发送的输入不会恢复。');
          hasConnected=true;term.focus();fit();
        }else if(data.error){failure=data.error;notice(failure)}
        else if(data.ended){ended=true}
      };
      ws.onclose=()=>{
        if(socket!==ws)return;
        socket=null;connected=false;decoder=new TextDecoder();
        if(stopped||suspended)return;
        if(ended){stop('SSH shell 已结束。',true);return}
        if(failure&&/认证|主机密钥|身份|权限|受信任/.test(failure)){stop('请检查 SSH 设置后重新打开终端。',true);return}
        schedule();
      };
      ws.onerror=()=>{}; // onclose handles handshake and transport failures.
    }catch(error){
      if(stopped||suspended)return;
      if(RemoteSessionRetry.unavailable(error)){stop('会话已过期、撤销或无权访问，请从管理页重新打开。');return}
      if(RemoteSessionRetry.transient(error)){schedule();return}
      stop(RemoteOpsHostTrust.message(error));
    }finally{connecting=false}
  }
  term.onData(data=>send(new TextEncoder().encode(data)));
  new ResizeObserver(()=>{clearTimeout(resizeTimer);resizeTimer=setTimeout(fit,80)}).observe(host);
  RemoteOpsAuth.subscribe(next=>{if(token&&!next.token)stop(next.message||'登录状态已更改，请重新打开终端。')});
  reconnect.onclick=()=>{if(!stopped){retry.reset();void connect()}};
  document.getElementById('closeTerminal').onclick=()=>{stop('终端已由用户关闭。');closeSession();window.close()};
  window.addEventListener('offline',()=>{retry.cancel();if(socket&&socket.readyState<2)socket.close();else schedule()});
  window.addEventListener('online',()=>{if(!connected&&!stopped){retry.reset();if(RemoteSessionRetry.automatic())void connect();else schedule()}});
  window.addEventListener('pagehide',()=>{suspended=true;retry.cancel();connected=false;if(socket&&socket.readyState<2)socket.close()});
  window.addEventListener('pageshow',event=>{if(event.persisted){suspended=false;if(RemoteSessionRetry.automatic())void connect();else schedule()}});
  term.writeln('正在建立 SSH 会话…');
  void connect();
})();
