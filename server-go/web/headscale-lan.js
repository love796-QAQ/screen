(() => {
  const path = '/api/v1/admin/headscale/lan-grants';
  const services = {web: 'Web', ssh: 'SSH', tcp: '其他 TCP', udp: '其他 UDP'};
  let selection = {};

  function element(tag, text) {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    return node;
  }

  function field(title, control) {
    const label = element('label', title);
    control.setAttribute('aria-label', title);
    label.append(control);
    return label;
  }

  function option(value, title) {
    const item = element('option', title);
    item.value = value;
    return item;
  }

  async function render(panel, feedback = '') {
    const token = RemoteOpsAuth.token();
    const section = element('section');
    const status = element('p', feedback || '正在读取局域网设备授权…');
    status.setAttribute('role', 'status');

    section.append(element('h3', '访问授权'), element('p',
      '可单独授权已批准的客户端子网、网关或设备服务，也可开启完全互访。'), status);
    panel.replaceChildren(section);

    const active = () => section.isConnected && token === RemoteOpsAuth.token() && isPlatformAdmin();
    async function save(body, endpoint = path) {
      if (!active()) return;
      const controls = [...section.querySelectorAll('button, select, input')].filter(control => !control.disabled);
      controls.forEach(control => {control.disabled = true;});
      status.textContent = '正在提交访问授权…';
      try {
        const result = await api(endpoint, {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)});
        if (!active()) return;
        const updated = await loadMeshClients();
        if (!active()) return;
        resources.meshClients=updated;
        const saved = body.enabled ? '授权已登记。' : '授权移除已登记。';
        const pending = body.enabled ? '策略待确认。' : '撤权策略待确认。';
        await render(panel, saved + (result.verified === true ? '' : pending));
      } catch (error) {
        if (active()) status.textContent = '授权变更未确认。' + error.message;
      } finally {
        controls.forEach(control => {control.disabled = false;});
      }
    }

    const [grantResult, clientResult, deviceResult] = await Promise.allSettled([
      api(path), api('/api/v1/admin/headscale/clients'), api('/api/v1/devices')
    ]);
    if (!active()) return;
    if (grantResult.status === 'rejected') {
      status.textContent = '无法读取局域网设备授权。' + grantResult.reason.message;
      return;
    }
    const grants = grantResult.value.grants ?? [];
    status.textContent = feedback;
    const clients = (clientResult.value?.clients ?? []).filter(item => !item.system && item.state === 'registered');
    const devices = deviceResult.value ?? [];
    const clientsByID = new Map(clients.map(client => [client.id, client]));
    const devicesByID = new Map(devices.map(device => [device.id, device]));

    const localPath = '/api/v1/admin/headscale/client-grants';
    let local, gateways;
    try {
      [local, gateways] = await Promise.all([api(localPath), api('/api/v1/gateways')]);
    } catch (error) {
      status.textContent = '无法读取网关授权。' + error.message;
      return;
    }
    if (!active()) return;
    const gatewayName = g => typeof networkGatewayName==='function' ? networkGatewayName(g) :
      [g.schoolName, g.canteenName, g.name || g.hostname || '网关'].filter(Boolean).join(' · ');
    if (local.status?.pendingSha256 || local.status?.lastError) {
      const warning=element('p', local.status.lastError ? '控制面策略同步失败。'+local.status.lastError : '控制面策略同步待确认。');
      warning.className='net-policy-warning';
      section.append(warning);
    }
    const gatewayMap = new Map(gateways.map(g => [g.gatewayId, g]));
    if (clientResult.status === 'fulfilled' && deviceResult.status === 'fulfilled') {
      if (!clients.length) {
        status.textContent = '暂无可授权的客户端。请先在「客户端管理」中批准入网申请。';
        if (!grants.length) return;
      }
      const form = element('form');
      const client = element('select');
      client.append(option('', '请选择客户端'));
      for (const item of clients)
        client.append(option(item.id, [item.username, item.name].filter(Boolean).join(' · ') || '客户端'));
      const gateway = element('select');
      gateway.append(option('', '请选择授权范围'), option('@all','全部可授权网关 · SSH / Web'), option('@mesh','完全互访 · 含内网'));
      const routes = new Map();
      for (const c of clients) for (const r of c.subnets || []) {
        if (!r.approved || !r.serving || r.reason) continue;
        const key = '@route/' + c.id + '/' + r.prefix;
        routes.set(key, {providerId:c.id, prefix:r.prefix});
        gateway.append(option(key, '子网 · ' + c.name + ' · ' + r.prefix));
      }
      const scope = () => routes.has(gateway.value) ? 'subnet' : gateway.value === '@mesh' ? 'mesh' : gateway.value === '@all' ? 'all' : '';
      for (const g of gateways.filter(g => g.canteenId)) gateway.append(option(g.gatewayId, gatewayName(g)));
      const device = element('select');
      const service = element('select');
      const port = element('input');
      port.type = 'number'; port.min = '1'; port.max = '65535'; port.step = '1';
      const portLabel = field('目标端口', port);
      const duration = element('select');
      for (const [hours, label] of [['', '长期'], ['1', '1 小时'], ['24', '24 小时'], ['168', '7 天']])
        duration.append(option(hours, label));
      const submit = element('button', '登记授权');
      submit.className = 'primary'; submit.type = 'submit';
      const hasMesh = id => (local.grants || []).some(g => g.clientId === id && g.scope === 'mesh');
      const existingSubnet = route => route && (local.grants || []).find(g =>
        g.clientId === client.value && g.scope === 'subnet' && g.providerId === route.providerId && g.prefix === route.prefix);
      function updatePort() {
        const broad = scope();
        for (const control of [device,service]) {
          control.parentElement.hidden = !!broad;
          control.disabled = !!broad;
        }
        const localTarget = !broad && device.value === 'gateway';
        duration.parentElement.hidden = !!broad && broad !== 'subnet';
        duration.disabled = (!!broad && broad !== 'subnet') || localTarget;
        for (const item of duration.options) item.disabled = localTarget && !!item.value;
        if (localTarget) duration.value = '';
        const route = routes.get(gateway.value);
        note.textContent = route
          ? route.providerId === client.value ? '请选择其他客户端提供的子网。'
          : hasMesh(client.value) ? '该客户端已开启完全互访，已包含此子网。单独登记后可独立保留此授权。'
          : existingSubnet(route) ? '该子网已有单独授权，重新登记将更新有效期。'
          : '允许访问该子网的全部端口。客户端需接收子网路由。'
          : broad === 'mesh'
          ? hasMesh(client.value) ? '该客户端已开启完全互访，请先移除现有授权。' : '长期互访，包含其他已开启互访的客户端、所有已批准的客户端子网、账号有权访问的网关及允许网段。网关内网使用 4via6，需接收子网路由。新版网关支持 TCP 和 UDP 全端口访问，旧版网关仍受原有监听范围限制。'
          : broad ? '长期授权账号有权访问的全部网关，包含后续新增的网关。仅开放 SSH 和 Web。' : '网关本机授权仅支持长期 TCP。内网设备需客户端接收子网路由。';
        const custom = !broad && ['tcp', 'udp'].includes(service.value);
        portLabel.hidden = !custom; port.disabled = !custom; port.required = custom;
        submit.disabled = route?.providerId === client.value || (broad === 'mesh' && hasMesh(client.value)) || !client.value || !gateway.value || (!broad && (!device.value || !service.value));
      }
      function updateServices() {
        const localTarget = device.value === 'gateway';
        const selected = devicesByID.get(device.value);
        const kinds = localTarget ? [['ssh','SSH（22）'],['web','Web（80）'],['tcp','其他 TCP']] :
          selected ? Object.entries(services).filter(([kind]) => ['tcp','udp'].includes(kind) || selected[kind + 'Enabled']) : [];
        service.replaceChildren(...kinds.map(([kind, label]) => option(kind, label)));
        updatePort();
      }
      function updateDevices() {
        device.replaceChildren(option('', '请选择设备'), option('gateway', '网关本机'));
        for (const item of devices.filter(d => d.gatewayId === gateway.value))
          device.append(option(item.id, [...new Set([item.name || '内网设备', item.currentIp].filter(Boolean))].join(' · ')));
        updateServices();
      }
      client.addEventListener('change', updatePort);
      gateway.addEventListener('change', updateDevices);
      device.addEventListener('change', updateServices);
      service.addEventListener('change', updatePort);
      form.append(field('已登记客户端', client), field('授权范围', gateway), field('设备', device),
        field('服务', service), portLabel, field('授权有效期', duration), submit);
      const note = element('p');
      note.className = 'muted';
      form.append(note);
      form.addEventListener('submit', async event => {
        event.preventDefault();
        if (scope() === 'subnet') {
          const route = routes.get(gateway.value);
          const term = duration.value ? duration.selectedOptions[0].textContent : '长期';
          const overlap = hasMesh(client.value) ? ' 该客户端已开启完全互访，当前已包含此子网。' : '';
          if (route.providerId !== client.value && await askConfirm('授权访问子网', '允许“' + client.selectedOptions[0].textContent + '”访问 ' + route.prefix + ' 的全部端口，期限为' + term + '？' + overlap,'确认授权')) {
            const body = {clientId:client.value,scope:'subnet',...route,enabled:true};
            if (duration.value) body.expiresAt = new Date(Date.now() + Number(duration.value) * 3600000).toISOString();
            void save(body,localPath);
          }
          return;
        }
        if (scope()) {
          const body = {clientId:client.value, scope:scope(), enabled:true};
          const what = client.selectedOptions[0].textContent;
          const detail = body.scope === 'mesh'
            ? '可与其他互访客户端双向连接，并访问所有已批准的客户端子网和权限范围内的网关及其内网。其他互访客户端也能主动连接这台设备。'
            : '可通过 SSH 和 Web 访问权限范围内的全部网关。';
          if (await askConfirm(body.scope==='mesh'?'开启完全互访':'授权全部网关',
            '“'+what+'”'+detail+'包含后续新增的网关，长期有效。将替换该客户端原有的全局授权，保留单独授权。','确认授权')) void save(body,localPath);
          return;
        }
        if (device.value === 'gateway') {
          const targetPort = service.value === 'ssh' ? 22 : service.value === 'web' ? 80 : port.valueAsNumber;
          if (targetPort === 80 && !await askConfirm('授权访问大屏','80 端口可访问大屏本地设置和远程桌面，确认授权？','确认授权')) return;
          void save({clientId: client.value, gatewayId: gateway.value, port: targetPort, enabled: true}, localPath);
        } else {
          const body = {clientId: client.value, deviceId: device.value, serviceKind: service.value, enabled: true};
          if (['tcp','udp'].includes(service.value)) body.targetPort = port.valueAsNumber;
          if (duration.value) body.expiresAt = new Date(Date.now() + Number(duration.value) * 3600000).toISOString();
          void save(body);
        }
      });
      updateDevices();
      if (client.querySelector('option[value="' + CSS.escape(selection.client || '') + '"]')) client.value = selection.client || '';
      if ([...gateway.options].some(o => o.value === selection.gateway)) gateway.value = selection.gateway;
      updateDevices();
      if ([...device.options].some(o => o.value === selection.device)) device.value = selection.device;
      updateServices();
      if ([...service.options].some(o => o.value === selection.service)) service.value = selection.service;
      updatePort();
      if ([...duration.options].some(o => o.value === selection.duration && !o.disabled)) duration.value = selection.duration;
      form.addEventListener('change', () => {
        selection = {client: client.value, gateway: gateway.value, device: device.value, service: service.value, duration: duration.value};
      });
      section.append(form);
    } else section.append(element('p', '无法读取客户端或设备列表。'));
    const localGrants = (local.grants ?? []).filter(g => clientsByID.has(g.clientId));
    if (localGrants.length) {
      const table = element('table');
      const header = table.createTHead().insertRow();
      table.className='gateway-grants';
      for (const title of ['客户端','授权范围','有效期','操作']) header.append(element('th',title));
      const rows = table.createTBody();
      for (const grant of localGrants) {
        const row = rows.insertRow();
        const c = clientsByID.get(grant.clientId);
        row.insertCell().textContent = [c.username,c.name].filter(Boolean).join(' · ');
        const scope = row.insertCell();
        if (grant.scope === 'subnet') {
          scope.textContent = '子网 · ' + (clientsByID.get(grant.providerId)?.name || '客户端') + ' · ' + grant.prefix;
        } else if (grant.scope) {
          scope.textContent = grant.scope === 'mesh' ? '完全互访 · 含内网' : '全部网关 · SSH / Web';
        } else {
          const gateway = gatewayMap.get(grant.gatewayId);
          const service = grant.port === 22 ? 'SSH · 22' : grant.port === 80 ? 'Web · 80' : 'TCP · ' + grant.port;
          scope.textContent = (gateway ? gatewayName(gateway) : grant.gatewayId) + ' · ' + service;
        }
        row.insertCell().textContent = grant.expiresAt ? new Date(grant.expiresAt).toLocaleString() + (Date.parse(grant.expiresAt) <= Date.now() ? '（已到期）' : '') : '长期';
        const remove = element('button','移除授权');
        remove.type = 'button';
        remove.onclick = async () => {
          if (grant.scope === 'subnet' && !await askConfirm('移除子网授权','移除“'+c.name+'”对 '+grant.prefix+' 的单独授权？完全互访权限不受影响。','移除授权',true)) return;
          if (grant.scope && grant.scope !== 'subnet' && !await askConfirm('移除全局授权','移除“'+c.name+'”的全局授权？单独登记的权限将保留。','移除授权',true)) return;
          void save({...grant, enabled:false},localPath);
        };
        row.insertCell().append(remove);
      }
      section.append(element('h4','客户端授权'), table);
    }

    if (!grants.length) return;
    const table = element('table');
    const header = table.createTHead().insertRow();
    for (const title of ['客户端', '设备', '服务', '网关', '4via6 连接入口', '内网目标', '路由状态', '有效期', '操作']) {
      const th = element('th', title);
      th.scope = 'col';
      header.append(th);
    }
    const rows = table.createTBody();
    for (const grant of grants) {
      const row = rows.insertRow();
      const client = clientsByID.get(grant.clientId);
      const device = devicesByID.get(grant.deviceId);
      for (const value of [
        client ? [client.username, client.name].filter(Boolean).join(' · ') : '客户端',
        device?.name || '内网设备', services[grant.serviceKind], grant.scope ? '全部网关（含新增）' : gatewayMap.has(grant.gatewayId) ? gatewayName(gatewayMap.get(grant.gatewayId)) : '网关'
      ]) row.insertCell().textContent = value;
      const entry = row.insertCell();
      entry.textContent = grant.viaAddress || '待分配站点';
      let webURL = '';
      if (grant.viaAddress) {
        const copy = element('button', '复制地址和端口');
        copy.type = 'button';
        copy.addEventListener('click', async () => {
          try {
            await navigator.clipboard.writeText(grant.viaAddress);
            status.textContent = '地址和端口已复制。';
          } catch {
            showManualCopy(copy, grant.viaAddress);
          }
        });
        entry.append(copy);
        if (grant.serviceKind === 'web' && /^\[[0-9a-f:]+\]:\d+$/i.test(grant.viaAddress)) {
          try {
            webURL = new URL((grant.webProtocol === 'https' ? 'https://' : 'http://') + grant.viaAddress).href;
          } catch { /* Invalid IPv6 address. */ }
        }
        if (webURL) {
          const open = element('a', '打开 Web');
          open.href = webURL;
          open.target = '_blank';
          open.rel = 'noopener noreferrer';
          entry.append(open);
        }
      }
      row.insertCell().textContent = grant.targetIp + ':' + grant.targetPort;
      row.insertCell().textContent = grant.expiresAt && Date.parse(grant.expiresAt) <= Date.now() ? '已到期' : grant.routeReady === true ? '路由已批准' : grant.routeReady === false ? '等待路由批准' : '未知';
      row.insertCell().textContent = grant.expiresAt ? new Date(grant.expiresAt).toLocaleString() : '长期';
      const remove = element('button', '移除授权');
      remove.type = 'button';
      remove.addEventListener('click', () => {
        const body = {clientId: grant.clientId, deviceId: grant.deviceId, serviceKind: grant.serviceKind, enabled: false};
        if (['tcp', 'udp'].includes(grant.serviceKind)) body.targetPort = grant.targetPort;
        void save(body);
      });
      row.insertCell().append(remove);
    }
    section.append(element('h4','内网设备授权'), table);
  }

  window.loadHeadscaleLAN = () => {
    const panel = document.getElementById('headscaleLAN');
    if (panel && isPlatformAdmin()) return render(panel);
    panel?.replaceChildren();
  };
})();
