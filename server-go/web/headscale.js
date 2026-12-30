function networkGatewayName(gateway) {
  if (!gateway) return '网关';
  const canteen=(resources.canteens || []).find(c=>c.id===gateway.canteenId);
  const school=(resources.schools || []).find(s=>s.id===canteen?.schoolId);
  return [gateway.schoolName || school?.name, gateway.canteenName || canteen?.name,
    gateway.name || gateway.hostname].filter(Boolean).join(' · ') || gateway.gatewayId || '网关';
}

function showManualCopy(button, value) {
  const field = document.createElement('input');
  field.readOnly = true;
  field.value = value;
  field.setAttribute('aria-label','请手动复制');
  field.style.cssText='max-width:100%;width:16em';
  button.after(field);
  field.addEventListener('blur',()=>field.remove(),{once:true});
  field.select();
  window.__remoteOpsToast('自动复制失败，请手动复制已选中的内容。');
}
function copyValueButton(value, label) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'copy-value';
  button.title = '复制' + label;
  button.setAttribute('aria-label', button.title + ' ' + value);
  button.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><g><rect x="8" y="8" width="13" height="13" rx="3"/><path d="M15 5V4.5A1.5 1.5 0 0 0 13.5 3h-8A2.5 2.5 0 0 0 3 5.5v8A1.5 1.5 0 0 0 4.5 15H5"/></g><path class="tick" d="m4 12 5 5L20 6"/></svg>';
  button.prepend(document.createTextNode(value));
  return button;
}

document.addEventListener('click', async event => {
  const menu = document.querySelector('.gw-extra[open]');
  const more = event.target.closest('.gw-more');
  if (menu) {
    menu.removeAttribute('open');
    menu.querySelector('.gw-more').setAttribute('aria-expanded','false');
  }
  if (more && matchMedia('(max-width:760px)').matches && typeof showActionSheet==='function') {
    const name=more.closest('.gw-heading').querySelector('h3 span').textContent;
    showActionSheet(more,name,more.nextElementSibling.innerHTML);
    return;
  }
  if (more && more.parentElement !== menu) {
    more.parentElement.setAttribute('open','');
    more.setAttribute('aria-expanded','true');
  }
  const button = event.target.closest('button.copy-value');
  if (!button) return;
  const value = button.textContent;
  try {
    await navigator.clipboard.writeText(value);
    button.classList.add('copied');
    clearTimeout(button.copyTimer);
    button.copyTimer = setTimeout(() => button.classList.remove('copied'), 1500);
  } catch {
    showManualCopy(button, value);
  }
});
document.addEventListener('keydown', event => {
  const menu = event.key === 'Escape' && document.querySelector('.gw-extra[open]');
  if (menu) {
    menu.removeAttribute('open');
    menu.querySelector('.gw-more').setAttribute('aria-expanded','false');
    menu.querySelector('.gw-more').focus();
  }
});

(() => {
  let selected = 'overview';
  const tabs = {overview:'组网概览', clients:'客户端管理', grants:'访问授权', shares:'设备分享', derp:'中继管理'};
  const profile = document.getElementById('profileMenu');
  if (profile) {
    document.addEventListener('click', e => { if (!profile.contains(e.target)) profile.open = false; });
    document.addEventListener('keydown', e => { if (e.key === 'Escape') profile.open = false; });
  }

  window.showNetworkSettings = async (root, tab = selected) => {
    if (!root || !isPlatformAdmin()) return;
    selected = tab;
    root.innerHTML = '<div class="net-space"><header class="management-detail-head"><div><h3>组网管理</h3><p class="muted">查看节点连接、审批客户端入网并分配访问权限。</p></div><button type="button" class="net-refresh">刷新</button></header><nav class="net-tabs" aria-label="组网管理"></nav><div class="net-body"></div></div>';
    const body = root.querySelector('.net-body');
    const nav = root.querySelector('.net-tabs');
    const refresh = root.querySelector('.net-refresh');
    const change = key => window.showNetworkSettings(root, key);
    refresh.onclick = () => change(tab);
    const buttons = {};
    for (const [key, name] of Object.entries(tabs)) {
      const b = buttons[key] = document.createElement('button');
      b.textContent = name;
      b.setAttribute('aria-label',name);
      b.dataset.short = {overview:'概览', clients:'客户端', grants:'授权', shares:'分享', derp:'中继'}[key];
      b.type = 'button';
      b.dataset.tab = key;
      b.setAttribute('aria-pressed', String(key === tab));
      b.onclick = () => { if (key !== selected) change(key); };
      nav.append(b);
    }
    if (tab === 'derp') {
      body.innerHTML = '<div class="net-card" id="headscaleDERP"></div>';
      return window.loadHeadscaleDERP();
    }
    if (tab === 'grants') {
      body.innerHTML = '<div class="net-card" id="headscaleLAN"></div>';
      return window.loadHeadscaleLAN();
    }
    if (tab === 'shares') {
      body.innerHTML = '<div class="net-card" id="headscaleShares"></div>';
      return window.loadHeadscaleShares();
    }
    if (tab === 'clients') {
      body.innerHTML = '<div class="net-card" id="headscaleClients"></div>';
      return window.loadHeadscaleClients();
    }
    body.innerHTML = '<p role="status">正在读取组网信息…</p>';
    try {
      const status = await api('/api/v1/admin/headscale/status');
      if (!body.isConnected || !isPlatformAdmin()) return;
      if (!status.connected) {
        body.firstChild.textContent = status.configured ? '无法连接 Headscale，请检查控制服务。' : '尚未配置 Headscale。';
        return;
      }
      const [{nodes}, {clients}] = await Promise.all([api('/api/v1/admin/headscale/nodes'), api('/api/v1/admin/headscale/clients')]);
      if (!body.isConnected || !isPlatformAdmin()) return;
      const pending = clients.filter(c => c.state === 'pending').length;
      const byNode = new Map(clients.filter(c => c.nodeId).map(c => [String(c.nodeId), c]));
      body.innerHTML = '<div class="net-stats"></div><section class="net-card"><header class="management-detail-head"><div><h3>组网节点</h3><p class="muted"></p></div><span class="net-tag good">Headscale 已连接</span></header><div class="table-scroll admin-table platform-settings-table"><table class="net-node-list"><thead><tr><th>节点名称</th><th>类型</th><th>组网地址</th><th>首选中继</th><th>与管理端连接</th><th>状态</th><th>最后在线</th></tr></thead><tbody></tbody></table></div></section>';
      body.querySelector('.muted').textContent = '控制服务版本 ' + (status.version || '未知') + (status.compatibility === 'below_minimum' ? ' · 低于 0.29.8，混用不同版本的客户端可能无法通信。' : '');
      if(status.managementVersion)body.querySelector('.muted').append(' · 管理端 v'+status.managementVersion);
      if(status.storage?.total>0) {
        const {available,total}=status.storage;
        const space=document.createElement('span');
        space.textContent=' · 存储可用 '+(available/1073741824).toFixed(1)+' GB';
        if(available<1073741824 || available/total<0.1){space.className='error';space.append('，请及时清理或扩容')}
        body.querySelector('.muted').append(space);
      }
      const stats = body.querySelector('.net-stats');
      for (const [title, count, action] of [['全部节点',nodes.length],['在线节点',nodes.filter(n=>n.online).length],['已入网客户端',clients.filter(c=>!c.system && c.state==='registered').length,'clients'],['待审批申请',pending,'clients']]) {
        const item = document.createElement(action ? 'button' : 'div');
        item.innerHTML = '<span></span><strong></strong>';
        item.firstChild.textContent = title;
        item.lastChild.textContent = String(count);
        if (action) { item.type = 'button'; item.onclick = () => change(action); }
        if (pending && title === '待审批申请') item.className = 'pending';
        stats.append(item);
      }
      if (pending) buttons.clients.textContent += ' (' + pending + ')';
      const rows = body.querySelector('tbody');
      for (const n of nodes) {
        const row = rows.insertRow();
        const client = byNode.get(String(n.id));
        const label = row.insertCell();
        label.textContent = n.gatewayName || (!client?.system && client?.name) || n.givenName || n.name || '未命名节点';
        const hint = document.createElement('small');
        hint.textContent = 'ID ' + n.id;
        label.append(hint);
        row.insertCell().textContent = client?.system ? '管理端专用' : client ? '客户端 · ' + client.username : (n.gatewayName || n.name === 'canteen-agent') ? '大屏网关' : '其他节点';
        const ips = row.insertCell();
        for (const ip of n.ipAddresses || []) {
          const line = document.createElement('code');
          line.append(copyValueButton(ip, ip.includes(':') ? 'IPv6 地址' : 'IPv4 地址'));
          ips.append(line);
        }
        const preferred = row.insertCell();
        preferred.textContent = n.preferredRelay || '—';
        preferred.title = '节点首选的中继，直连时业务流量不经过中继';
        const path = document.createElement('span');
        const kind = n.online ? n.connection : '';
        path.textContent = ({self:'本机',direct:'直连',derp:'DERP 中继',peer:'节点中继',idle:'空闲',unrelated:'无访问关系',unavailable:'获取失败'})[kind] || (n.online ? '状态未知' : '—');
        if (kind) path.className = 'net-tag' + (kind === 'direct' ? ' good' : ['peer','derp'].includes(kind) ? ' via' : kind === 'unavailable' ? ' waiting' : '');
        if (kind === 'idle' || kind === 'unrelated') path.title = '当前没有活跃的管理端连接';
        if (kind === 'unavailable') path.title = '无法获取管理端连接状态，请刷新重试';
        row.insertCell().append(path);
        const tag = document.createElement('span');
        tag.className = 'net-tag' + (n.online ? ' good' : '');
        tag.textContent = n.online ? '在线' : '离线';
        row.insertCell().append(tag);
        row.insertCell().textContent = n.online ? '当前在线' : n.lastSeen ? new Date(n.lastSeen).toLocaleString() : '—';
      }
      if (!nodes.length) { const td = rows.insertRow().insertCell(); td.colSpan=7; td.textContent='还没有节点入网'; }
    } catch (e) {
      if (body.isConnected) body.textContent = '无法读取组网信息。' + e.message;
    }
  };
})();

// Share management is available only in the platform administration view.
(() => {
  const endpoint = '/api/v1/device-shares';
  let view = 'active', targetFilter = '', serviceFilter = '', query = '', eventFilter = '';
  const element = (tag, text) => {
    const node = document.createElement(tag);
    if (text !== undefined) node.textContent = text;
    return node;
  };
  const button = (text, action) => {
    const node = element('button', text);
    node.type = 'button';
    node.onclick = action;
    return node;
  };
  const option = (value, text) => {
    const node = element('option', text);
    node.value = value;
    return node;
  };
  const date = value => window.RemoteOpsTime?.format(value) || (value ? new Date(value).toLocaleString() : '—');
  const services = item => [item.webPort && 'Web ' + item.webPort, item.sshPort && 'SSH ' + item.sshPort].filter(Boolean);
  const target = item => item.target === 'gateway' ? '网关本机' : item.target || '客户端本机';
  const key = item => item.client ? 'client:' + item.client : 'gateway:' + (item.gateway || '');
  const targetName = item => (item.name || item.client || item.gateway || '未命名设备') + ' · ' + (item.client ? '客户端' : '网关');

  function editDuration(item, panel, active, status) {
    const dialog=element('dialog');
    dialog.className='net-dialog modal-shell share-duration-dialog';
    dialog.setAttribute('aria-label','修改分享有效期');
    const form=element('form');form.className='modal-form';
    const head=element('header');head.className='modal-head';
    head.append(element('h2','修改分享有效期'));
    const body=element('div');body.className='modal-body';
    const label=element('label','新的有效期');
    const select=element('select');
    for (const [minutes,caption] of [[15,'15 分钟'],[60,'1 小时'],[1440,'1 天'],[10080,'7 天'],[0,'长期']]) select.append(option(String(minutes),caption));
    select.value=item.expires?'60':'0';
    label.append(select);
    const hint=element('p','有效期从保存时开始计算。');hint.className='muted';
    const message=element('p');message.setAttribute('role','status');
    body.append(label,hint,message);
    const foot=element('footer');foot.className='form-actions';
    const cancel=button('取消',()=>dialog.close());
    const save=element('button','保存');save.type='submit';save.className='primary';
    foot.append(cancel,save);form.append(head,body,foot);dialog.append(form);
    dialog.addEventListener('close',()=>dialog.remove(),{once:true});
    form.onsubmit=async event=>{
      event.preventDefault();
      if (!active() || save.disabled) return;
      save.disabled=cancel.disabled=select.disabled=true;
      message.textContent='正在保存…';
      try {
        const result=await api(endpoint,{method:'PATCH',headers:{'Content-Type':'application/json'},body:JSON.stringify({id:item.id,minutes:Number(select.value)})});
        dialog.close();
        if (active()) await render(panel,result.verified===false?'有效期已保存，策略同步待确认。':'有效期已更新。');
      } catch(error) {
        message.textContent='保存失败。'+error.message;
        save.disabled=cancel.disabled=select.disabled=false;
      }
    };
    document.body.append(dialog);dialog.showModal();
  }

  async function render(panel, feedback = '') {
    const token = RemoteOpsAuth.token();
    const active = () => panel.isConnected && isPlatformAdmin() && token === RemoteOpsAuth.token();
    if (!active()) return;
    panel.replaceChildren(element('h3','设备分享'));
    const note = element('p','查看有效分享、撤销访问凭据，并核查使用记录。');
    note.className = 'muted';
    const status = element('p',feedback || '正在读取分享…');
    status.setAttribute('role','status');
    panel.append(note,status);
    try {
      const data = await api(endpoint + '?all=1');
      if (!active()) return;
      const items = data.items || [], events = data.events || [];
      status.textContent = feedback;
      const tabs = element('div');
      tabs.className = 'net-filters share-list-tabs';
      const content = element('div');
      content.className = 'share-list-content';
      panel.append(tabs,content);
      function draw() {
        tabs.replaceChildren();
        for (const [id,label,count] of [['active','有效分享',items.length],['events','使用记录',events.length]]) {
          const tab = button(label + ' ' + count,()=>{view=id; query=''; draw();});
          tab.setAttribute('aria-pressed',String(view===id));
          tabs.append(tab);
        }
        content.replaceChildren();
        const filters = element('div');
        filters.className='share-list-filters';
        const search = element('input');
        search.type='search'; search.placeholder='搜索设备、目标或分享编号';
        search.setAttribute('aria-label','搜索分享'); search.value=query;
        const select = element('select');
        select.setAttribute('aria-label',view==='active'?'筛选来源':'筛选操作');
        if (view==='active') {
          select.append(option('','全部来源'));
          const seen = new Map(items.map(item=>[key(item),targetName(item)]));
          for (const [value,label] of seen) select.append(option(value,label));
          if (!seen.has(targetFilter)) targetFilter='';
          select.value=targetFilter;
        } else {
          select.append(option('','全部操作'));
          for (const action of new Set(events.map(event=>event.action).filter(Boolean))) select.append(option(action,action));
          if (![...select.options].some(o=>o.value===eventFilter)) eventFilter='';
          select.value=eventFilter;
        }
        filters.append(search,select);
        let service;
        if (view==='active') {
          service=element('select');
          service.setAttribute('aria-label','筛选服务');
          service.append(option('','全部服务'),option('web','Web'),option('ssh','SSH'));
          service.value=serviceFilter;
          filters.append(service);
        }
        const results=element('div');
        results.className='share-list-results';
        content.append(filters,results);
        const matches = value => String(value || '').toLowerCase().includes(query.trim().toLowerCase());
        function rows() {
          results.replaceChildren();
          const records = view==='active'
            ? items.filter(item=>(!targetFilter || key(item)===targetFilter) &&
                (!serviceFilter || (serviceFilter==='web'?item.webPort:item.sshPort)) &&
                matches([item.name,item.target,item.id,item.client,item.gateway,...services(item)].join(' ')))
            : events.filter(event=>(!eventFilter || event.action===eventFilter) &&
                matches([event.name,event.action,event.id].join(' ')));
          if (!records.length) {
            const empty=element('div',view==='active'?'暂无符合条件的有效分享':'暂无符合条件的使用记录');
            empty.className='net-empty';results.append(empty);return;
          }
          const table=element('table'), header=table.createTHead().insertRow();
          const labels=view==='active'?['来源','目标与服务','创建时间','最后使用','有效期','操作']:['设备','操作','时间'];
          for (const label of labels) {
            const th=element('th',label);th.scope='col';header.append(th);
          }
          const body=table.createTBody();
          for (const item of records) {
            const row=body.insertRow();
            if (view==='events') {
              row.insertCell().textContent=item.name || '—';
              row.insertCell().textContent=item.action || '—';
              row.insertCell().textContent=date(item.at);
              continue;
            }
            const source=row.insertCell();
            source.append(element('strong',item.name || '未命名设备'),element('small',(item.client?'客户端':'网关')+(item.creator?' · '+item.creator:'')));
            if(item.note) source.append(element('small',item.note));
            const detail=row.insertCell();
            detail.append(element('span',target(item)),element('small',services(item).join(' · ') || '—'));
            row.insertCell().textContent=date(item.created);
            const usage=row.insertCell(); usage.append(element('span',item.lastUsed?date(item.lastUsed):'尚未使用'),element('small','活跃连接 '+(item.activeConnections || 0)));
            row.insertCell().textContent=item.expires?date(item.expires):'长期';
            const action=row.insertCell();
            const actions=element('div');actions.className='management-action-row';
            actions.append(button('修改有效期',()=>editDuration(item,panel,active,status)));
            const revoke=button('撤销',async()=>{
              if (!await askConfirm('撤销分享','撤销“'+(item.name || '设备')+'”的分享后，访问凭据将失效，正在使用的连接也会断开。','撤销',true)) return;
              revoke.disabled=true;
              try {
                await api(endpoint+'?id='+encodeURIComponent(item.id),{method:'DELETE'});
                if (active()) await render(panel,'分享已撤销。');
              } catch (error) {
                if (active()) {status.textContent='撤销失败。'+error.message;revoke.disabled=false;}
              }
            });
            revoke.className='management-danger';actions.append(revoke);action.append(actions);
          }
          for (const row of body.rows) [...row.cells].forEach((cell,index)=>{cell.dataset.label=labels[index];});
          const wrap=element('div');
          wrap.className='table-scroll share-list-table';
          wrap.append(table);results.append(wrap);
        }
        search.oninput=()=>{query=search.value;rows();};
        select.onchange=()=>{if(view==='active') targetFilter=select.value;else eventFilter=select.value;rows();};
        if(service) service.onchange=()=>{serviceFilter=service.value;rows();};
        rows();
      }
      draw();
    } catch(error) {
      if(active()) status.textContent='无法读取设备分享。'+error.message;
    }
  }
  window.loadHeadscaleShares=()=>{
    const panel=document.getElementById('headscaleShares');
    if(panel && isPlatformAdmin()) return render(panel);
  };
  window.openHeadscaleClientShares=id=>{
    targetFilter='client:'+id;view='active';query='';serviceFilter='';
    document.querySelector('.net-tabs [data-tab="shares"]')?.click();
  };
})();

// The site and permitted networks come from the verified policy for this account.
function meshIPv4(value) {
  const parts = String(value).split('.');
  if (parts.length !== 4 || !parts.every(x => /^(0|[1-9]\d{0,2})$/.test(x) && Number(x)<256)) return null;
  return parts.reduce((n,x)=>n*256+Number(x),0);
}

function meshDestination(gatewayId, host='', port=0, clients=resources.meshClients || []) {
  const gw = resources.gateways.find(g=>g.gatewayId===gatewayId);
  const ip = host.replace(/\/32$/,'');
  const local = !host || ip === gw?.lanIp?.split('/')[0];
  const n = meshIPv4(ip);
  if (!local && n===null) return null;
  for (const client of clients) {
    for (const dest of client.connections || []) {
      if (dest.gatewayId!==gatewayId || (dest.expiresAt && Date.parse(dest.expiresAt)<=Date.now())) continue;
      if (port && (dest.udp || (dest.port && dest.port!==port))) continue;
      if (local && dest.address) return dest.address;
      if (local || !dest.site || !dest.network) continue;
      const [network,bits]=dest.network.split('/');
      const base=meshIPv4(network);
      if (base===null || n<base || n>=base+2**(32-Number(bits))) continue;
      const high=(n>>>16).toString(16), low=(n&65535).toString(16);
      return 'fd7a:115c:a1e0:b1a:0:'+dest.site.toString(16)+':'+high+':'+low;
    }
  }
  return null;
}

function meshAddressHTML(id, host='') {
  const address=meshDestination(id,host);
  return address ? '<span class="mesh-line">'+(address.includes(':')?'4via6':'组网')+' '+copyValueButton(address,'组网地址').outerHTML+'</span>' : '';
}

async function loadMeshClients() {
  try { return (await api('/api/v1/me/headscale/clients')).clients || []; }
  catch { return []; }
}

function updateTemporaryMesh() {
  const box=$('temporaryMesh'), host=$('temporaryHost').value.trim();
  box.replaceChildren();
  box.hidden=true;
  if (meshIPv4(host)===null) return;
  const address=meshDestination(temporaryGatewayID,host);
  if (!address) {
    if ((resources.meshClients||[]).some(c=>c.connections?.length)) {
      box.hidden=false;
      box.textContent='当前客户端没有此目标的直连地址，网页临时访问仍按原有权限处理。';
    }
    return;
  }
  box.hidden=false;
  const line=document.createElement('div');
  line.className='mesh-line';
  line.append(address.includes(':')?'4via6 地址':'组网地址',copyValueButton(address,'组网地址'));
  box.append(line);
  const port=Number($('temporaryPort').value);
  if (!Number.isInteger(port)||port<1||port>65535) return;
  if (!meshDestination(temporaryGatewayID,host,port)) {
    box.append('当前客户端未获此 TCP 端口的直连授权。');
    return;
  }
  if ($('temporaryType').value!=='web') {
    const ssh=document.createElement('div');
    ssh.className='mesh-line';
    ssh.append('SSH 命令',copyValueButton('ssh -p '+port+' user@'+address,'SSH 命令'),'将 user 换成设备账号');
    box.append(ssh);
    return;
  }
  const scheme=$('temporaryProtocol').value==='https'?'https':'http';
  const url=scheme+'://'+(address.includes(':')?'['+address+']':address)+':'+port+'/';
  const web=document.createElement('div'), open=document.createElement('a');
  web.className='mesh-line';
  open.href=url; open.target='_blank'; open.rel='noopener noreferrer'; open.textContent='直接打开';
  web.append('Web 地址',copyValueButton(url,'Web 地址'),open);
  box.append(web);
}

function appendClientAddresses(content, clients) {
  for (const client of clients) {
    if (!client.connections?.length) continue;
    const group=document.createElement('details');
    group.className='mesh-group';
    const summary=document.createElement('summary');
    summary.textContent=(client.name||'客户端')+' · 连接地址';
    group.append(summary);
    for (const gw of resources.gateways) {
      const grants=client.connections.filter(d=>d.gatewayId===gw.gatewayId);
      if (!grants.length) continue;
      const block=document.createElement('details');
      const title=document.createElement('summary');
      title.textContent=networkGatewayName(gw);
      block.className='mesh-gateway';
      block.append(title);
      const add=(name,host)=>{
        const address=meshDestination(gw.gatewayId,host,0,[client]);
        if (!address) return;
        const row=document.createElement('div');
        row.className='mesh-line';
        row.append(name,copyValueButton(address,'组网地址'));
        block.append(row);
      };
      add('网关本机','');
      const seen=new Set([gw.lanIp?.split('/')[0]]);
      for (const d of resources.devices) {
        if (d.gatewayId!==gw.gatewayId || !d.currentIp) continue;
        const host=d.currentIp.split('/')[0];
        if (seen.has(host)) continue;
        seen.add(host);
        add(d.name && d.name!==host ? d.name+' · '+host : host,host);
      }
      for (const d of grants) {
        if (!d.network?.endsWith('/32')) continue;
        const host=d.network.split('/')[0];
        if (!seen.has(host)) {seen.add(host);add(host,host);}
      }
      if (grants.some(d=>d.site && !d.port)) {
        const note=document.createElement('small');
        note.textContent='其他内网 IP 可在该网关的「临时访问」中自动转换。';
        block.append(note);
      }
      group.append(block);
    }
    if (group.childElementCount>1) content.append(group);
  }
}
