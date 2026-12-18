async function openDeviceShares(gateway, offline = false, client = null, subnet = '') {
  const endpoint = '/api/v1/device-shares';
  const dialog = document.createElement('dialog');
  dialog.className = 'modal-shell device-share';
  dialog.setAttribute('aria-label','设备分享');
  dialog.innerHTML = `<form class="modal-form">
    <header class="modal-head"><h2>设备分享</h2><p class="muted">对方无需注册平台或加入组网。仅将访问凭据发给可信人员。</p></header>
    <div class="modal-body">
      <div data-editor hidden>
        <label class="form-field">分享目标<select name="kind"><option value="gateway">网关本机（Web 只读）</option><option value="lan">内网设备</option></select></label>
        <label class="form-field" hidden>设备 IP<input name="ip" placeholder="例如 192.168.1.95" inputmode="decimal"></label>
        <div class="share-line"><label><input type="checkbox" name="web"> Web</label>
          <select name="scheme" aria-label="Web 协议"><option>HTTP</option><option>HTTPS</option></select>
          <input name="httpPort" type="number" min="1" max="65535" required value="80" aria-label="Web 端口"></div>
        <div class="share-line"><label><input type="checkbox" name="ssh"> SSH</label>
          <input name="sshPort" type="number" min="1" max="65535" required value="22" aria-label="SSH 端口"></div>
        <label class="form-field" hidden>设备用户名（选填）<input name="sshUser" autocomplete="off" maxlength="64" placeholder="填入后可直接复制命令连接"></label>
        <label class="form-field">有效期<select name="minutes"><option value="15">15 分钟</option><option value="60" selected>1 小时</option><option value="1440">1 天</option><option value="10080">7 天</option><option value="0">长期（网关或固定设备）</option></select></label>
        <label class="form-field">分享备注（选填）<input name="note" maxlength="200" placeholder="例如 现场设备维护"></label>
        <p class="muted" data-note></p>
      </div>
      <section data-result hidden></section>
      <p role="status" class="muted"></p>
      <section data-history><h3>未到期的分享</h3><div data-list></div></section>
    </div>
    <footer class="form-actions"><button type="button" data-close>关闭</button><button type="submit" class="primary" disabled>生成分享</button><button type="button" class="primary" data-copy-all hidden>复制分享信息</button></footer>
  </form>`;
  document.body.append(dialog);
  const find = q => dialog.querySelector(q);
  const form = find('form'), f = form.elements, editor = find('[data-editor]'), result = find('[data-result]');
  const submit = find('[type=submit]'), status = find('[role=status]');
  const line = (parent, text, value) => {
    const row = document.createElement('div');
    row.className = 'share-line';
    row.textContent = text;
    if (value) row.append(copyValueButton(value,text));
    parent.append(row);
    return row;
  };
  const single = subnet.endsWith('/32');
  if (client) {
    const label=document.createElement('p');
    label.className='share-client-target';
    label.textContent=(client.name || '节点 '+client.nodeId)+' · '+(subnet || '客户端本机');
    editor.prepend(label);
    f.kind.parentElement.hidden=true;
    f.kind.value='lan';
    if (single) {f.ip.value=subnet.split('/')[0];f.ip.readOnly=true;}
    if(subnet&&!single) f.ip.placeholder='请输入 '+subnet+' 内的地址';
    f.minutes.querySelector('[value="0"]').textContent='长期';
    find('[data-history] h3').textContent='此客户端下未到期的分享';
  }
  const sync = () => {
    const local = f.kind.value === 'gateway';
    f.ip.parentElement.hidden = f.ip.disabled = local || !!(client && !subnet);
    f.ip.required = !local;
    f.scheme.disabled = f.httpPort.disabled = local || !f.web.checked;
    f.sshUser.parentElement.hidden = f.sshUser.disabled = !f.ssh.checked;
    f.sshPort.disabled = local || !f.ssh.checked;
    if (local) { f.scheme.value='HTTP'; f.httpPort.value=80; f.sshPort.value=22; }
    submit.disabled = offline || !(f.web.checked || f.ssh.checked);
  };
  f.scheme.onchange = () => { f.httpPort.value=f.scheme.value==='HTTPS'?443:80; };
  editor.onchange = sync;
  dialog.onclose = () => dialog.remove();
  find('[data-close]').onclick = () => dialog.close();
  dialog.showModal();
  const copyAll = find('[data-copy-all]'), title = find('h2'), intro = find('header p');
  const reset = () => {
    copyAll.hidden=true; copyAll.onclick=null;clearTimeout(copyAll.copyTimer);copyAll.textContent='复制分享信息';
    result.replaceChildren(); result.hidden=true; editor.hidden=false;
    find('[data-history]').hidden=false;
    title.textContent='设备分享'; intro.textContent='对方无需注册平台或加入组网。仅将访问凭据发给可信人员。';
    submit.textContent='生成分享';submit.classList.add('primary');status.textContent='';
    sync();find('.modal-body').scrollTop=0;
  };
  async function copy(button, text) {
    try {
      await navigator.clipboard.writeText(text);
      const label=button===copyAll?'复制分享信息':'复制';
      button.textContent='已复制';
      clearTimeout(button.copyTimer);
      button.copyTimer=setTimeout(()=>{button.textContent=label;},1500);
    } catch {
      const field=document.createElement('textarea');
      field.readOnly=true; field.value=text; field.setAttribute('aria-label','请手动复制');
      result.append(field);field.focus();field.select();
      field.onblur=()=>field.remove();
      status.textContent='请手动复制选中的内容。';
    }
  }
  function showResult(info,req,username) {
    editor.hidden=true;result.hidden=false;result.dataset.id=info.id;
    find('[data-history]').hidden=true;
    title.textContent='分享已创建';
    intro.textContent='凭据仅显示一次，请及时复制并仅发给可信人员。';
    submit.textContent='继续创建';submit.classList.remove('primary');
    const expiry=info.expires ? new Date(info.expires).toLocaleString('zh-CN',{hour12:false})+' 到期' : '长期有效';
    const target=client ? (req.Target || client.name || '客户端本机') : req.Target==='gateway'?'网关本机':req.Target;
    const message=['设备分享 · '+target,expiry];
    const meta=line(result,target);
    const badge=document.createElement('span');badge.textContent=expiry;meta.append(badge);
    meta.classList.add('share-meta');
    if(info.url){
      line(result,'Web 链接',info.url);
      message.push('Web 链接',info.url);
    }
    if(info.jump) {
      const command='ssh -J '+info.id+'@'+info.jump+' -o HostKeyAlias=share-'+info.id+' -p '+req.SSHPort+' '+(username||'user')+'@'+info.target;
      line(result,'连接命令',command);
      const password=line(result,'跳板密码');
      const controls=document.createElement('div');
      controls.className='share-password';
      controls.innerHTML='<code>••••••••••••</code><button type="button" aria-pressed="false">显示</button><button type="button">复制</button>';
      const [reveal,one]=controls.querySelectorAll('button');
      reveal.onclick=()=>{
        const visible=reveal.getAttribute('aria-pressed')!=='true';
        controls.querySelector('code').textContent=visible?info.password:'••••••••••••';
        reveal.textContent=visible?'隐藏':'显示';reveal.setAttribute('aria-pressed',String(visible));
      };
      one.onclick=()=>copy(one,info.password);
      password.append(controls);
      const tip=(username?'':'请将 user 换成设备用户名。')+'先输入跳板密码，再用设备密码或密钥登录。';
      const note=document.createElement('p');note.className='muted';note.textContent=tip;result.append(note);
      message.push('SSH 连接命令',command,'跳板密码 '+info.password,tip,'跳板指纹 '+info.fingerprint);
      const manual=document.createElement('details');
      manual.innerHTML='<summary>手动配置</summary>';
      line(manual,'跳板机',info.jump);line(manual,'跳板账号',info.id);
      line(manual,'目标设备',info.target+':'+req.SSHPort);
      if(username)line(manual,'设备用户名',username);
      line(manual,'跳板指纹',info.fingerprint);
      result.append(manual);
    }
    copyAll.hidden=false;copyAll.onclick=()=>copy(copyAll,message.join('\n'));
    find('.modal-body').scrollTop=0;
  }
  async function refresh(initial) {
    const data = await api(endpoint+(client?'?client='+encodeURIComponent(client.id):'?gateway='+encodeURIComponent(gateway)));
    if (initial) {
      editor.hidden = offline || (!data.web && !data.ssh);
      f.web.disabled = !data.web; f.ssh.disabled = !data.ssh;
      f.web.checked = data.web; f.ssh.checked = !data.web && data.ssh;
      find('[data-note]').textContent = [!data.web && 'Web 入口未配置。',!data.ssh && 'SSH 入口未配置。',data.ssh && 'SSH 请使用支持跳板机的客户端。'].filter(Boolean).join(' ');
      if (editor.hidden) status.textContent=offline?'网关离线，仍可撤销分享。':'管理端尚未启用分享入口。';
      sync();
    }
    const list = find('[data-list]');
    list.textContent = data.items.length?'':'暂无分享';
    for (const raw of data.items || []) {
      const item={id:raw.id ?? raw.ID,target:raw.target ?? raw.Target,webPort:raw.webPort ?? raw.WebPort,
        sshPort:raw.sshPort ?? raw.SSHPort,expires:raw.expires ?? raw.Expires};
      const services = [item.webPort && 'Web '+item.webPort,item.sshPort && 'SSH '+item.sshPort].filter(Boolean);
      const row = line(list,[(item.target==='gateway'?'网关本机':item.target || '客户端本机'),...services,item.expires?new Date(item.expires).toLocaleString()+' 到期':'长期',(item.id || '').slice(0,8),raw.Creator && '创建人 '+raw.Creator,raw.Note, '连接 '+(raw.ActiveConnections || 0)].filter(Boolean).join(' · '));
      const button = document.createElement('button');
      button.type='button'; button.textContent='撤销';
      button.onclick = async () => {
        if (!await askConfirm('撤销分享','撤销后，分享链接和凭据将失效，正在使用的连接也会断开。','撤销',true)) return;
        try {
          await api(endpoint+'?id='+encodeURIComponent(item.id),{method:'DELETE'});

          await refresh(false);
        } catch(e) { status.textContent=e.message; }
      };
      row.append(button);
    }
  }
  form.onsubmit = async event => {
    event.preventDefault();
    if (!result.hidden) {
      reset();return;
    }
    const username=f.ssh.checked?f.sshUser.value.trim():'';
    if (username && !/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$/.test(username)) {
      status.textContent='用户名仅支持英文、数字、下划线、点和短横线，不能以点或短横线开头。';return;
    }
    const req = {Gateway:gateway,Target:f.kind.value==='gateway'?'gateway':f.ip.value.trim(),WebPort:f.web.checked?+f.httpPort.value:0,
      WebTLS:f.web.checked&&f.scheme.value==='HTTPS',SSHPort:f.ssh.checked?+f.sshPort.value:0,Minutes:+f.minutes.value,Note:f.note.value.trim()};
    if(client) {
      req.Client=client.id;req.Subnet=subnet;
      if(!subnet)req.Target='';
    }
    if (!req.Minutes && !await askConfirm('长期分享','凭据在撤销前持续有效，请确认目标设备已设置可靠的登录验证。','生成分享')) return;
    submit.disabled=true;status.textContent='';
    try {
      const info=await api(endpoint,{method:'POST',body:JSON.stringify(req)});
      showResult(info,req,username);
      await refresh(false);
    } catch(e) { status.textContent=e.message; }
    finally {submit.disabled=false;}
  };
  try {await refresh(true);} catch(e) {status.textContent=e.message;}
}
