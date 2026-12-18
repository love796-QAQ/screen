(() => {
  const adminPath = '/api/v1/admin/headscale/clients';
  const ownPath = '/api/v1/me/headscale/clients';
  const grantsPath = '/api/v1/admin/headscale/client-grants';
  let dialog;
  const join = /^#join=(hskey-authreq-[a-zA-Z0-9_-]{1,220})$/.exec(location.hash);
  if (join) {
    history.replaceState(null, '', location.pathname + location.search);
    window.addEventListener('ops:authenticated', () => openClients(join[1]), {once:true});
  }


  function element(tag, text) {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    return node;
  }

  function button(text, action) {
    const node = element('button', text);
    node.type = 'button';
    node.addEventListener('click', action);
    return node;
  }

  const update = (path, body) => api(path, {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify(body)
  });

  const states = {pending:'待审批', issued:'待登记', registered:'已入网', revoked:'已撤销', rejected:'已驳回', cancelled:'已取消'};
  const actions = {approve:'批准入网',reject:'驳回',revoke:'撤销入网',cancel:'取消申请'};
  let view = 'pending';
  let effectiveScopes = null;

  const currentGrant = grant => !grant.expiresAt || Date.parse(grant.expiresAt)>Date.now();
  const clientName = client => [client.username,client.name || ('节点 '+client.nodeId)].filter(Boolean).join(' · ');
  const gatewayName = id => {
    const gateway=(resources.gateways || []).find(g=>g.gatewayId===id);
    return gateway ? networkGatewayName(gateway) : id || '网关';
  };
  function routeAccess(provider, route, clients, grants) {
    if (grants===null || effectiveScopes===null) return null;
    if (!provider.ownerActive) return [];
    grants=effectiveScopes;
    if (!route.approved || !route.serving || route.reason) return [];
    const published=grants.some(g=>g.clientId===provider.id && ['provider','mesh'].includes(g.scope));
    return clients.filter(c=>c.id!==provider.id && c.state==='registered' && c.ownerActive).flatMap(c=>{
      const matching=grants.filter(g=>g.clientId===c.id && currentGrant(g) &&
        (g.scope==='mesh' && published || g.scope==='subnet' && g.providerId===provider.id && g.prefix===route.prefix));
      if (!matching.length) return [];
      return [{client:c,mesh:matching.some(g=>g.scope==='mesh'),direct:matching.find(g=>g.scope==='subnet')}];
    });
  }
  function accessPreview(client, clients, grants, routeError, policyStatus) {
    const details=element('details');
    details.className='client-access-preview';
    details.append(element('summary','查看授权范围'));
    const contents=element('div');
    details.append(contents);
    const warning=policyStatus?.lastError || policyStatus?.pendingSha256;
    if (warning) {
      const notice=element('p','策略同步待确认，登记的授权可能尚未生效。');
      notice.className='net-policy-warning';contents.append(notice);
    }
    const groups={networks:[],subnets:[],services:[]};
    const seen=new Set();
    for (const connection of client.connections || []) {
      if (!currentGrant(connection)) continue;
      const key=[connection.gatewayId,connection.site,connection.network,connection.address,connection.port,!!connection.udp,connection.expiresAt].join('|');
      if (seen.has(key)) continue;
      seen.add(key);
      const name=gatewayName(connection.gatewayId);
      const expiry=connection.expiresAt ? ' · 至 '+new Date(connection.expiresAt).toLocaleString() : '';
      if (connection.site && connection.network && !connection.port) {
        groups.networks.push(name+' · '+connection.network+expiry);
      } else {
        const protocol=connection.udp?'UDP':'TCP';
        const destination=connection.network || connection.address || '网关本机';
        const service=connection.port ? protocol+' '+connection.port : '全部端口';
        groups.services.push(name+' · '+destination+' · '+service+expiry);
      }
    }
    const available=client.connectionsAvailable===true || (client.connectionsAvailable===undefined && Array.isArray(client.connections));
    if (!available) contents.append(element('p','网关与服务的已验证授权暂不可用，请稍后刷新。'));
    if (grants===null || effectiveScopes===null || routeError) {
      contents.append(element('p','客户端子网授权状态未知。'));
    } else {
      const scopes=effectiveScopes || [];
      const mesh=client.ownerActive && scopes.some(g=>g.clientId===client.id && g.scope==='mesh' && currentGrant(g));
      for (const provider of clients) {
        if (provider.id===client.id || provider.state!=='registered' || !provider.ownerActive) continue;
        const published=scopes.some(g=>g.clientId===provider.id && ['provider','mesh'].includes(g.scope));
        for (const route of provider.subnets || []) {
          if (!route.approved || !route.serving || route.reason) continue;
          const direct=scopes.some(g=>g.clientId===client.id && g.scope==='subnet' &&
            g.providerId===provider.id && g.prefix===route.prefix && currentGrant(g));
          if (mesh && published || direct) {
            const grant=scopes.find(g=>g.clientId===client.id && g.scope==='subnet' &&
              g.providerId===provider.id && g.prefix===route.prefix && currentGrant(g));
            const viaMesh=mesh && published;
            const term=!viaMesh && grant?.expiresAt ? ' · 至 '+new Date(grant.expiresAt).toLocaleString() : '';
            groups.subnets.push(clientName(provider)+' · '+route.prefix+' · '+(viaMesh?'完全互访':'单独授权')+term);
          }
        }
      }
    }
    for (const [label,items] of [['网关允许网段',groups.networks],['客户端子网',groups.subnets],['网关与设备服务',groups.services]]) {
      const section=element('section');
      section.append(element('strong',label));
      if (items.length) {
        const list=element('ul');
        for (const item of items) list.append(element('li',item));
        section.append(list);
      } else if (label==='客户端子网' ? grants!==null && !routeError : available) {
        section.append(element('small','暂无'));
      }
      contents.append(section);
    }
    contents.append(element('small','网关范围以账号权限和已验证策略为限。客户端子网按登记授权和已批准路由显示。连接还需客户端接收路由且目标服务可用。'));
    return details;
  }

  async function render(panel, admin, feedback = '', authId = '') {
    const path = admin ? adminPath : ownPath;
    const token = RemoteOpsAuth.token();
    const content = element('div');
    const active = () => content.isConnected && token === RemoteOpsAuth.token() && (!admin || isPlatformAdmin());
    const status = element('p','正在查询客户端…');
    status.setAttribute('role','status');
    const head = element('header');
    head.className = 'management-detail-head';
    const title = element('div');
    const h = element('h3', admin ? '客户端管理' : authId ? '申请加入运维网络' : '我的客户端');
    if (!admin) h.id = 'myClientTitle';
    const note = element('p', admin ? '批准后客户端可加入组网，访问网关和设备需另行授权。' : '电脑或手机使用 Tailscale、sing-box 直连时需要申请。仅使用网页无需申请。');
    if (authId) note.textContent='当前账号为 '+identity.username+'。请仅为自己刚发起认证的设备申请入网。';
    note.className = 'muted';
    title.append(h,note);
    head.append(title);
    if (admin) {
      panel.replaceChildren(head,status,content);
    } else {
      const close = button('',()=>dialog.close());
      close.className='client-close';
      close.setAttribute('aria-label','关闭');
      close.title='关闭';
      close.innerHTML='<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6 6 18"/></svg>';
      head.className='modal-head';
      head.append(close);
      const body=element('div');
      body.className='modal-body';
      body.append(status,content);
      panel.replaceChildren(head,body);
    }
    let pending = false;
    async function act(body) {
      if (pending || !active()) return;
      pending = true;
      status.textContent = '正在提交…';
      try {
        const result = await update(path,body);
        if (!active()) return;
        const message = {approveRoute:'路由已批准，客户端接收更新后生效。',disableRoute:'已停用路由，客户端仍可继续广播。',apply:'已提交申请，请保持客户端登录请求有效，等待管理员审批。',cancel:'申请已取消。',approve:'已批准入网。请在“访问授权”中分配设备权限。',reject:'已驳回申请。',revoke:'已撤销客户端权限。'};
        await render(panel,admin,result.policySynced === false ? '变更已保存，策略同步待确认。' : message[body.action]);
      } catch (e) {
        if (active()) status.textContent = '操作未完成。' + e.message;
      } finally { pending=false; }
    }
    try {
      const clientData = await api(path);
      const {clients,headscaleUrl,routeError} = clientData;
      effectiveScopes=clientData.effectiveScopes || null;
      if (!active()) return;
      status.textContent = feedback;
      const list = clients.filter(c=>!c.system);
      let grants = null, shares = null, policyStatus = null;
      if (admin) {
        const results=await Promise.allSettled([
          api(grantsPath), api('/api/v1/device-shares?all=1')
        ]);
        if (!active()) return;
        if (results[0].status==='fulfilled') {
          grants=results[0].value.grants || [];
          policyStatus=results[0].value.status;
        }
        if (results[1].status==='fulfilled') shares=results[1].value.items || [];
      }
      if (!admin) {
        if (authId) {
          const form = element('form');
          const name = element('input');
          name.placeholder='例如：办公室电脑';
          name.maxLength=100;
          name.required=true;
          const label = element('label','客户端名称');
          label.append(name);
          const submit = element('button','确认申请入网');
          submit.className='primary';
          submit.type='submit';
          form.append(label,submit);
          form.onsubmit = e=>{
            e.preventDefault();
            if (!name.value.trim()) {status.textContent='请填写客户端名称。';return;}
            void act({action:'apply',name:name.value.trim(),authId});
          };
          content.append(form);
          name.focus();
          return;
        }
        const tabs = element('div');
        tabs.className='net-filters';
        const steps = element('p');
        const hint = element('div');
        hint.className='net-instructions';
        const address = element('code');
        const copy = button('复制',async()=>{
          try { await navigator.clipboard.writeText(address.textContent); copy.textContent='已复制'; }
          catch { showManualCopy(copy,address.textContent); }
        });
        const options = {
          Windows:['安装 Tailscale，在 PowerShell 中运行下方命令。','tailscale login --login-server '+headscaleUrl],
          macOS:['在 Tailscale 自定义登录服务器菜单中添加账号，填写下方地址。'],
          Android:['在 Tailscale 登录页右上角选择「使用其他服务器」，填写下方地址。'],
          iOS:['在 Tailscale 登录页右上角选择「使用自定义协调服务器」，填写下方地址。'],
          Linux:['在终端执行下方命令。没有浏览器时，可在其他设备打开输出的认证链接。','sudo tailscale up --accept-routes --login-server '+headscaleUrl],
          'sing-box':['在 Tailscale 端点中设置 control_url 并开启 accept_routes。启动后在「工具 → Tailscale」打开认证链接。']
        };
        for (const [name,[help,command]] of Object.entries(options)) {
          const tab = button(name, () => {
            for (const item of tabs.children) item.setAttribute('aria-pressed',String(item===tab));
            steps.textContent=help;
            address.textContent=command || headscaleUrl;
            copy.textContent=command?'复制命令':'复制地址';
          });
          tabs.append(tab);
        }
        tabs.firstChild.click();
        hint.append(address,copy);
        const tip = element('p','在浏览器登录平台并确认申请，保持客户端运行，等待管理员审批。');
        tip.className='muted';
        content.append(tabs,steps,hint,tip);
        const history = element('header');
        history.className='management-detail-head';
        history.append(element('h4','我的申请与设备'),button('刷新状态',()=>render(panel,false)));
        resources.meshClients=list;
        appendClientAddresses(content,list);
        content.append(history);
      }
      const routes=admin ? list.flatMap(c=>(c.subnets||[]).map(route=>({client:c,route}))) : [];
      const target = element('div');
      function drawRoutes() {
        target.className='client-routes';
        target.replaceChildren();
        const hint=element('p','提供路由无需开启完全互访。完全互访客户端可访问已批准的子网，其他客户端可单独授权。分享仅开放所选端口。');
        hint.className='muted';target.append(hint);
        if (policyStatus?.lastError || policyStatus?.pendingSha256) {
          const warning=element('p','策略同步待确认，以下为当前登记的授权。');
          warning.className='net-policy-warning';target.append(warning);
        }
        if(routeError || !routes.length) {
          const empty=element('div',routeError?'暂时无法读取 Headscale 路由，请刷新重试。':'暂无客户端广播的子网路由');
          empty.className='net-empty';target.append(empty);return;
        }
        const wrap=element('div'),table=element('table');
        wrap.className='table-scroll admin-table platform-settings-table';
        wrap.append(table);target.append(wrap);
        const header=table.createTHead().insertRow();
        for (const text of ['客户端','广播地址','路由状态','有访问权限的客户端','操作']) header.append(element('th',text));
        const rows=table.createTBody();
        for(const {client:c,route:r} of routes) {
          const row=rows.insertRow(),who=row.insertCell();
          who.append(element('strong',c.name||'节点 '+c.nodeId),element('small',c.username+' · 节点 '+c.nodeId));
          row.insertCell().append(element('code',r.prefix));
          const state=row.insertCell();
          const enabled=r.approved && r.serving && !r.reason;
          const tag=element('span',enabled?'已生效':r.approved?'已批准 · 未生效':r.reason?'未批准':'待审批');
          tag.className='net-tag '+(enabled?'good':'waiting');state.append(tag);
          if(r.reason) state.append(element('small',r.reason));
          const access=row.insertCell();
          const readers=routeAccess(c,r,list,grants);
          if (readers===null) access.textContent='授权状态未知';
          else if (!readers.length) access.textContent='暂无';
          else for (const reader of readers) {
            const term=reader.direct?.expiresAt ? '（至 '+new Date(reader.direct.expiresAt).toLocaleString()+'）' : '';
            access.append(element('div',clientName(reader.client)+' · '+[reader.mesh?'完全互访':'',reader.direct?'单独授权'+term:''].filter(Boolean).join(' / ')));
          }
          const actions=element('div');actions.className='management-action-row';
          if(enabled)actions.append(button('设备分享',()=>openDeviceShares('',false,c,r.prefix)));
          const label=r.approved?'停用':'批准路由';
          const control=button(label,async()=>{
            if(pending)return;
            const name=(c.name||'节点 '+c.nodeId)+' · '+r.prefix;
            const detail=r.approved?'停用 '+name+' 后，关联的单独授权和分享将撤销，客户端仍会广播该路由。':'批准 '+name+' 后，开启完全互访的客户端可访问该范围内的全部端口。请确认地址没有与本地网络冲突。';
            if(await askConfirm(label,detail,label,r.approved)) await act({action:r.approved?'disableRoute':'approveRoute',id:c.id,prefix:r.prefix});
          });
          control.disabled=!r.approved && !!r.reason;
          control.className=r.approved?'management-danger':'primary';
          actions.append(control);row.insertCell().append(actions);
          [...row.cells].forEach((cell,index)=>{cell.dataset.label=['客户端','广播地址','路由状态','有访问权限的客户端','操作'][index];});
        }
      }
      const filters = element('div');
      filters.className='net-filters';
      if (admin) content.append(filters);
      content.append(target);
      const draw = () => {
        const match = (c,k) => k==='history' ? !['registered','pending'].includes(c.state) : c.state===k;
        filters.replaceChildren();
        if (admin) for (const [key,text] of [['pending','待审批'],['registered','已入网'],['routes','子网路由'],['history','历史记录']]) {
          const count=key==='routes'?(routeError?'—':routes.length):list.filter(c=>match(c,key)).length;
          const control = button(text+' '+count,()=>{view=key;draw();});
          control.setAttribute('aria-pressed',String(view===key));
          filters.append(control);
        }
        if(admin && view==='routes'){drawRoutes();return;}
        const visible = admin ? list.filter(c=>match(c,view)) : list;
        target.className='table-scroll admin-table platform-settings-table';
        if (!visible.length) {
          const empty = element('div',admin ? ({pending:'暂无待审批申请',registered:'暂无已入网的个人客户端',history:'暂无历史记录'})[view] : '还没有客户端申请');
          empty.className='net-empty';
          target.replaceChildren(empty);
          return;
        }
        const table = element('table');
        table.className='client-list';
        const heading = table.createTHead().insertRow();
        const capabilities=admin && view==='registered';
        const columns=[...(admin ? ['申请账号'] : []),'客户端','状态',...(capabilities ? ['访问能力'] : []),'申请时间','操作'];
        for (const text of columns) {
          const th=element('th',text);th.scope='col';heading.append(th);
        }
        const rows = table.createTBody();
        for (const c of visible) {
          const row=rows.insertRow();
          if (admin) row.insertCell().textContent=c.username;
          const title=row.insertCell();
          title.textContent=c.name || '未命名客户端';
          if(c.nodeId) title.append(element('small','节点 '+c.nodeId));
          const tag=element('span',states[c.state]||'未知');
          tag.className='net-tag '+(c.state==='registered'?'good':c.state==='pending'?'waiting':'');
          row.insertCell().append(tag);
          if (capabilities) {
            const cell=row.insertCell(), group=element('div');
            group.className='client-capabilities';
            const scopes=grants?.filter(g=>g.clientId===c.id);
            const mesh=scopes?.some(g=>g.scope==='mesh' && currentGrant(g));
            const access=element('span',grants===null?'访问权限未知':mesh?'完全互访':'普通接入');
            access.className='net-tag '+(mesh?'good':'');
            group.append(access);
            if (scopes?.some(g=>g.scope==='all' && currentGrant(g))) {
              const all=element('span','全部可授权网关');all.className='net-tag';group.append(all);
            }
            const routes=(c.subnets || []).filter(r=>r.approved && r.serving && !r.reason);
            if (routeError) {
              const unknown=element('span','路由状态未知');unknown.className='net-tag';group.append(unknown);
            } else if (routes.length) {
              const route=element('span','提供路由 '+routes.length);route.className='net-tag via';
              route.title=routes.map(r=>r.prefix).join('、');group.append(route);
            }
            const count=shares?.filter(s=>s.client===c.id && (!s.expires || Date.parse(s.expires)>Date.now())).length;
            if (count) {
              const link=button('有效分享 '+count,()=>window.openHeadscaleClientShares(c.id));
              link.className='client-share-count';group.append(link);
            } else {
              const share=element('span',count===undefined?'分享状态未知':'有效分享 0');
              share.className='net-tag';group.append(share);
            }
            cell.append(group);
            cell.append(accessPreview(c,list,grants,routeError,policyStatus));
          }
          row.insertCell().textContent=new Date(c.createdAt).toLocaleString();
          const cell=row.insertCell();
          const actionsRow=element('div');
          actionsRow.className='management-action-row';
          cell.append(actionsRow);
          const available=c.state==='pending' ? (admin?['approve','reject']:['cancel']) : admin && ['registered','revoked'].includes(c.state)?['revoke']:[];
          if(admin && c.state==='registered') actionsRow.append(button('设备分享',()=>openDeviceShares('',false,c)));
          for (const action of available) {
            const caption=c.state==='revoked'?'重试撤权':actions[action];
            const control=button(caption,async()=>{
              const what=[admin?c.username:'',c.name||'未命名客户端',c.nodeId?'节点 '+c.nodeId:''].filter(Boolean).join(' · ');
              const messages = {
                approve:'允许“'+what+'”加入组网？访问网关和设备仍需单独授权。',
                reject:'驳回“'+what+'”的入网申请？',
                cancel:'取消“'+what+'”的入网申请？',
                revoke:'确认撤销“'+what+'”的组网访问权限？'
              };
              if (await askConfirm(caption,messages[action],caption,action!=='approve')) void act({action,id:c.id});
            });
            if(action==='approve')control.className='primary';
            actionsRow.append(control);
          }
          if(!actionsRow.childElementCount)cell.textContent='—';
          [...row.cells].forEach((td,index)=>{td.dataset.label=columns[index];});
        }
        target.replaceChildren(table);
      };
      draw();
    } catch(e) {
      if (active()) status.textContent='无法读取客户端。'+e.message;
    }
  }

  window.loadHeadscaleClients = () => {
    const panel = document.getElementById('headscaleClients');
    if (panel && isPlatformAdmin()) return render(panel, true);
  };
  function openClients(authId) {
    if (dialog?.open) return;
    dialog = element('dialog');
    const content = element('div');
    dialog.className='net-dialog modal-shell client-dialog';
    content.className='modal-form';
    dialog.setAttribute('aria-labelledby','myClientTitle');
    dialog.append(content);
    dialog.addEventListener('close', () => dialog.remove(), {once: true});
    document.body.append(dialog);
    dialog.showModal();
    void render(content, false, '', authId);
  };
  window.openMyHeadscaleClients = () => openClients('');
  window.closeMyHeadscaleClients = () => dialog?.close();
})();
