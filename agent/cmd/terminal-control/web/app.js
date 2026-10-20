(() => {
  'use strict';

  const $ = (id) => document.getElementById(id);
  const platform = /^\/(?:api\/v1\/)?terminal-config\//.test(location.pathname);
  const pageKey = 'screen-terminal-page:' + location.pathname;
  const jobKey = 'screen-terminal-cache-job:' + location.pathname;
  const agentJobKey = 'screen-terminal-agent-job:' + location.pathname;
  const checkpointKey = 'screen-terminal-network-checkpoint:' + location.pathname;
  localStorage.removeItem('screen-terminal-control-token');

  let caps = { read: true, manage: true, input: true };
  let activePage = 'screen';
  let agentStatusTimer = null;
  let agentStatusGeneration = 0;
  let agentStatusInFlight = false;
  let agentStatusAbortController = null;
  const pageInfo = {
    screen: { title: '大屏设置', description: '管理当前大屏启动页面与设备信息。' },
    maintenance: { title: '设备维护', description: '维护浏览器资源缓存与运维平台连接。' },
    network: { title: '网络设置', description: '查看网络状态，配置以太网、Wi-Fi 与临时维护热点。' },
    remote: { title: '远程大屏', description: '查看大屏画面并发送点击、滚动、按键和文字。' },
  };
  let networkDevices = [];
  let networkTimer = null;
  let networkBusy = false;
  let networkGeneration = 0;
  let checkpointTimer = null;
  let hotspotBusy = false;
  let screenshotController = null;
  const networkDrafts = new Map();
  let screenshotTimer = null;
  let screenshotInFlight = false;
  let screenshotUrl = null;
  let lastScreenshotAt = 0;
  let remoteBusy = false;
  const pointerSession = newIdempotencyKey();
  const remoteQueue = [];
  let remoteInputSocket = null;
  let remoteInputHeartbeat = null;
  let remoteInputSequence = 0;
  const remoteInputPending = new Map();
  const remoteKeysHeld = new Map();
  let remoteInputChanged = false;
  let activePointer = null;
  let pointerMoveTimer = null;
  let pointerMovePending = null;
  let screenshotNotBefore = 0;
  let screenGeometry = { width: 0, height: 0 };
  let realtimeMode = localStorage.getItem(pageKey + ':remote-mode') !== 'screenshot';
  let rfb = null;
  let rfbModulePromise = null;
  let desktopGeneration = 0;

  function message(id, text, error = false) {
    const node = $(id);
    if (!node) return;
    node.textContent = text;
    node.classList.toggle('error', error);
  }

  function pageMessage(text, error = false) {
    const node = $('pageStatus');
    node.textContent = text;
    node.classList.toggle('error', error);
    node.hidden = !text;
  }

  async function request(path, options = {}, terminalAPI = true) {
    const headers = new Headers(options.headers || {});
    if (options.body !== undefined) headers.set('Content-Type', 'application/json');
    const prefix = terminalAPI ? 'api/v1/terminal/' : 'api/v1/';
    const response = await fetch(prefix + path, { ...options, headers, credentials: 'same-origin' });
    if (!response.ok) {
      const body = (await response.text()).slice(0, 250);
      const error = new Error(body || `HTTP ${response.status}`);
      error.status = response.status;
      throw error;
    }
    return response.json();
  }

  function newIdempotencyKey() {
    if (crypto.randomUUID) return crypto.randomUUID();
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, (value) => value.toString(16).padStart(2, '0')).join('');
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  }

  function setVisible(node, visible) {
    if (node) node.hidden = !visible;
  }

  function configurePermissions() {
    document.documentElement.dataset.canManage = String(caps.manage);
    setVisible($('kioskSection'), caps.manage);
    setVisible($('readonlyNotice'), !caps.manage);
    setVisible($('agentSection'), caps.manage);
    setVisible($('cacheSection'), caps.manage);
    setVisible($('inputSection'), caps.input);
    setVisible($('networkManage'), caps.manage);
    setVisible($('hotspotCard'), caps.manage);
    document.querySelectorAll('[data-key], [data-scroll]').forEach((button) => { button.disabled = !caps.input; });

    for (const button of document.querySelectorAll('.nav-item')) {
      const allowed = button.dataset.page === 'screen' ||
        (button.dataset.page === 'maintenance' && caps.manage) ||
        (button.dataset.page === 'network' && (caps.network || caps.manage || caps.read)) ||
        (button.dataset.page === 'remote' && caps.input);
      setVisible(button, allowed);
    }
  }

  function activatePage(name) {
    const section = $(`page-${name}`);
    const allowed = name === 'screen' ||
      (name === 'maintenance' && caps.manage) ||
      (name === 'network' && (caps.network || caps.manage || caps.read)) ||
      (name === 'remote' && caps.input);
    if (!section || !pageInfo[name] || !allowed) return;
    activePage = name;
    try { sessionStorage.setItem(pageKey, name); } catch (_) { /* storage may be disabled */ }
    window.scrollTo(0, 0);
    if (name !== 'network') { $('hotspotCredentials').textContent = ''; $('hotspotCredentials').hidden = true; }
    section.hidden = false;
    for (const page of document.querySelectorAll('.page-section')) page.hidden = page !== section;
    for (const button of document.querySelectorAll('.nav-item')) {
      if (button.dataset.page === name) button.setAttribute('aria-current', 'page');
      else button.removeAttribute('aria-current');
    }
    $('pageTitle').textContent = pageInfo[name].title;
    $('pageDescription').textContent = pageInfo[name].description;
    syncAgentStatusPolling(name === 'maintenance');
    syncNetworkPolling(name === 'network');
    syncRemoteDisplay(name === 'remote');
    return true;
  }

  function bindNavigation() {
    document.querySelector('.brand').addEventListener('click', (event) => {
      event.preventDefault();
      activatePage('screen');
    });
    for (const button of document.querySelectorAll('.nav-item')) {
      button.addEventListener('click', () => activatePage(button.dataset.page));
    }
  }

  function deviceAddress(addresses) {
    for (const entry of addresses || []) {
      const match = String(entry).match(/:\s*((?:\d{1,3}\.){3}\d{1,3})\s*$/);
      if (match) return match[1];
    }
    return '暂无 IPv4';
  }

  function updateDetailList(id, rows) {
    const list = $(id);
    list.replaceChildren();
    for (const [label, value] of rows) {
      const row = document.createElement('div');
      const term = document.createElement('dt');
      const detail = document.createElement('dd');
      term.textContent = label;
      detail.textContent = value || '未提供';
      row.append(term, detail);
      list.append(row);
    }
  }

  function renderInfo(info) {
    const ip = deviceAddress(info.addresses);
    const hostname = info.hostname || '未提供';
    const terminalVersion = info.terminalVersion || info.version || '终端版本未提供';
    $('mobileIp').textContent = ip;
    $('topIp').textContent = ip;
    $('mobileHostname').textContent = hostname;
    $('topHostname').textContent = hostname;
    $('sideVersion').textContent = terminalVersion;

  }

  function renderKioskURL(value) {
    const url = String(value || '').trim();
    $('currentUrl').textContent = url || '尚未配置，大屏将显示本地配置提示页。';
    $('urlState').textContent = url ? '已配置' : '未配置';
    $('urlState').classList.toggle('unconfigured', !url);
  }

  function renderAgentStatus(status = {}) {
    const connection = ['connected', 'disconnected'].includes(status.connectionStatus)
      ? status.connectionStatus : 'unknown';
    const binding = ['bound', 'unbound'].includes(status.bindingStatus)
      ? status.bindingStatus : 'unknown';
    const connectionText = { connected: '已连接', disconnected: '未连接', unknown: '状态未知' };
    const bindingText = { bound: '已绑定', unbound: '未绑定', unknown: '暂无法确认' };
    const connectionNode = $('agentConnectionState');
    const bindingNode = $('agentBindingState');
    connectionNode.textContent = connectionText[connection];
    connectionNode.dataset.state = connection;
    bindingNode.textContent = connection === 'connected' ? bindingText[binding] : bindingText.unknown;
    bindingNode.dataset.state = connection === 'connected' ? binding : 'unknown';
  }

  function agentStatusPageVisible() {
    return caps.manage && activePage === 'maintenance' && document.visibilityState === 'visible';
  }

  function scheduleAgentStatusPoll(generation, delay) {
    if (generation !== agentStatusGeneration || !agentStatusPageVisible() || agentStatusTimer || agentStatusInFlight) return;
    agentStatusTimer = setTimeout(() => {
      agentStatusTimer = null;
      refreshAgentStatus(generation);
    }, delay);
  }

  function syncAgentStatusPolling(immediate = false) {
    agentStatusGeneration += 1;
    const generation = agentStatusGeneration;
    if (agentStatusTimer) {
      clearTimeout(agentStatusTimer);
      agentStatusTimer = null;
    }
    if (agentStatusAbortController) agentStatusAbortController.abort();
    renderAgentStatus();
    if (!agentStatusPageVisible() || agentStatusInFlight) return;
    scheduleAgentStatusPoll(generation, immediate ? 0 : 5000);
  }

  async function refreshAgentStatus(generation) {
    if (generation !== agentStatusGeneration || !agentStatusPageVisible() || agentStatusInFlight) return;
    agentStatusInFlight = true;
    const controller = new AbortController();
    agentStatusAbortController = controller;
    const timeout = setTimeout(() => controller.abort(), 8000);
    try {
      const status = await request('agent', { signal: controller.signal });
      if (generation === agentStatusGeneration && agentStatusPageVisible()) renderAgentStatus(status);
    } catch (_error) {
      if (generation === agentStatusGeneration && agentStatusPageVisible()) renderAgentStatus();
    } finally {
      clearTimeout(timeout);
      if (agentStatusAbortController === controller) agentStatusAbortController = null;
      agentStatusInFlight = false;
      if (agentStatusPageVisible()) {
        const nextGeneration = agentStatusGeneration;
        scheduleAgentStatusPoll(nextGeneration, nextGeneration === generation ? 5000 : 0);
      }
    }
  }

  async function load() {
    bindNavigation();
    const entryParams = new URLSearchParams(location.hash.slice(1));
    const requestedPage = entryParams.get('page');
    const hashToken = entryParams.get('network-token');
    if (hashToken) {
      try { localStorage.setItem(checkpointKey, JSON.stringify({ token: hashToken, expiresAt: Date.now() + 90000 })); } catch (_) { /* storage may be disabled */ }
      history.replaceState(null, '', location.pathname + location.search);
    }
    try {
      if (platform) caps = await request('capabilities');
      configurePermissions();
      const firstPage = caps.manage ? 'screen' : (caps.input ? 'remote' : 'screen');
      let savedPage;
      try { savedPage = sessionStorage.getItem(pageKey); } catch (_) { /* storage may be disabled */ }
      if (!activatePage(requestedPage) && !activatePage(savedPage)) activatePage(firstPage);
      restoreNetworkCheckpoint();

      const info = await request('info');
      renderInfo(info);
      const kiosk = await request('kiosk');
      $('kioskUrl').value = kiosk.url || '';
      renderKioskURL(kiosk.url);
      if (caps.manage) {
        try {
          const agent = await request('agent');
          if (document.activeElement !== $('agentUrl')) $('agentUrl').value = agent.url || '';
        } catch (_error) {
          renderAgentStatus();
        }
      }

      const pending = localStorage.getItem(jobKey);
      if (pending) pollJob(pending, Date.now(), 'cacheStatus');
      const pendingAgent = localStorage.getItem(agentJobKey);
      if (pendingAgent) pollJob(pendingAgent, Date.now(), 'agentStatus');
    } catch (error) {
      pageMessage(error.message || '无法读取终端信息。', true);
    }
  }

  $('saveKiosk').addEventListener('click', async () => {
    const button = $('saveKiosk');
    button.disabled = true;
    try {
      await request('kiosk', { method: 'PUT', body: JSON.stringify({ url: $('kioskUrl').value.trim() }) });
      renderKioskURL($('kioskUrl').value);
      message('kioskStatus', '已保存，正在重新打开大屏。');
    } catch (error) {
      message('kioskStatus', error.message, true);
    } finally {
      button.disabled = false;
    }
  });

  $('saveAgent').addEventListener('click', async () => {
    const button = $('saveAgent');
    button.disabled = true;
    try {
      const job = await request('agent', { method: 'PUT', body: JSON.stringify({ url: $('agentUrl').value.trim() }) });
      localStorage.setItem(agentJobKey, job.id);
      message('agentStatus', '地址已保存，正在等待 Agent 重连结果。');
      renderAgentStatus();
      syncAgentStatusPolling(true);
      pollJob(job.id, Date.now(), 'agentStatus');
    } catch (error) {
      message('agentStatus', error.message, true);
    } finally {
      button.disabled = false;
    }
  });

  $('sendText').addEventListener('click', async () => {
    const button = $('sendText');
    if (remoteBusy) return;
    setRemoteBusy(true);
    button.disabled = true;
    try {
      await request('input', {
        method: 'POST',
        headers: { 'Idempotency-Key': newIdempotencyKey() },
        body: JSON.stringify({ text: $('inputText').value }),
      });
      message('inputStatus', '文字已发送到大屏。');
      $('inputText').value = '';
      refreshAfterRemoteAction();
    } catch (error) {
      message('inputStatus', error.message, true);
    } finally {
      setRemoteBusy(false);
      button.disabled = false;
    }
  });

  async function clearFocusedInput() {
    const button = $('clearInput');
    if (remoteBusy) return;
    setRemoteBusy(true);
    button.disabled = true;
    try {
      await request('input', {
        method: 'POST',
        headers: { 'Idempotency-Key': newIdempotencyKey() },
        body: JSON.stringify({ action: 'clear' }),
      });
      message('inputStatus', '已清空当前输入框。');
      refreshAfterRemoteAction();
    } catch (error) {
      message('inputStatus', error.message, true);
    } finally {
      setRemoteBusy(false);
      button.disabled = false;
    }
  }

  $('clearInput').addEventListener('click', clearFocusedInput);

  async function pollJob(id, started = Date.now(), target = 'cacheStatus') {
    if (Date.now() - started > 15 * 60 * 1000) {
      message(target, '任务仍在处理中，可稍后重新打开页面查看。');
      return;
    }
    try {
      const current = await request('jobs/' + encodeURIComponent(id));
      message(target, current.message || '任务处理中…', current.status === 'failed');
      if (current.status === 'completed' || current.status === 'failed') {
        if (target === 'cacheStatus') {
          localStorage.removeItem(jobKey);
          localStorage.removeItem(jobKey + ':idem');
        }
        if (target === 'agentStatus') localStorage.removeItem(agentJobKey);
        return;
      }
    } catch (error) {
      message(target, '暂时无法读取任务状态，正在重试…', error.status === 401 || error.status === 403);
      if (error.status === 401 || error.status === 403) return;
    }
    setTimeout(() => pollJob(id, started, target), 2000);
  }

  $('clearCache').addEventListener('click', async () => {
    const button = $('clearCache');
    button.disabled = true;
    try {
      let key = localStorage.getItem(jobKey + ':idem');
      if (!key) {
        key = newIdempotencyKey();
        localStorage.setItem(jobKey + ':idem', key);
      }
      const job = await request('browser/cache-clear', {
        method: 'POST', headers: { 'Idempotency-Key': key }, body: '{}',
      });
      localStorage.setItem(jobKey, job.id);
      message('cacheStatus', '清理任务已提交；大屏会短暂中断。');
      pollJob(job.id);
    } catch (error) {
      message('cacheStatus', error.message, true);
    } finally {
      button.disabled = false;
    }
  });

  function setBusy(buttons, busy) { for (const button of buttons) if (button) button.disabled = busy; }
  function setRemoteBusy(busy) {
    remoteBusy = busy;
    document.querySelectorAll('[data-key], [data-scroll], #sendText, #clearInput').forEach((button) => { button.disabled = busy || !caps.input; });
  }
  function networkPageVisible() { return activePage === 'network' && document.visibilityState === 'visible' && (caps.network || caps.manage || caps.read); }
  function syncNetworkPolling(immediate = false) {
    networkGeneration += 1;
    const generation = networkGeneration;
    if (networkTimer) clearTimeout(networkTimer);
    networkTimer = null;
    if (networkPageVisible()) networkTimer = setTimeout(() => { networkTimer = null; if (generation === networkGeneration) refreshNetwork(); }, immediate ? 0 : 12000);
  }
  async function refreshNetwork() {
    if (!networkPageVisible() || networkBusy) return;
    networkBusy = true;
    try {
      const result = await request('network', { signal: AbortSignal.timeout(8000) });
      networkDevices = Array.isArray(result.devices) ? result.devices : [];
      const host = $('networkDevices'); host.replaceChildren();
      if (!networkDevices.length) host.textContent = '没有可用网络接口。';
      for (const dev of networkDevices) {
        const card = document.createElement('div'); card.className = 'network-device';
        const name = document.createElement('strong'); name.textContent = `${dev.device || '网络接口'} · ${dev.type || '未知类型'}`;
        const detail = document.createElement('span'); detail.textContent = `${dev.state || '状态未知'}${dev.connection ? ` · ${dev.connection}` : ''}`;
        const dnsText = Array.isArray(dev.dns) ? dev.dns.join(', ') : String(dev.dns || '').replace(/\n/g, ', ');
        const ip = document.createElement('span'); ip.textContent = `IPv4 ${dev.ipv4 || '暂无'} · 网关 ${dev.gateway || '暂无'} · DNS ${dnsText || '暂无'}`;
        card.append(name, detail, ip); host.append(card);
      }
      for (const type of ['ethernet', 'wifi']) {
        const select = networkField(type, 'netDevice'); const prior = select.value; select.replaceChildren();
        for (const dev of networkDevices.filter((d) => networkDeviceType(d) === type)) {
          const opt = document.createElement('option'); opt.value = dev.device || ''; opt.textContent = `${dev.device || '未命名'}${dev.state ? ` · ${dev.state}` : ''}`; select.append(opt);
        }
        // Match the native menu: use the first interface of each type automatically.
        const available = select.options.length > 0;
        $(type + 'Fields').disabled = !available || !caps.manage;
        $(type + 'Fields').hidden = !available;
        $(type + 'Unavailable').hidden = available;
        if (!available) { const option = document.createElement('option'); option.value = ''; option.textContent = '没有可用接口'; select.append(option); }
        const device = networkDevices.find((dev) => dev.device === select.value);
        networkField(type, 'connectionSummary').textContent = device ? `设备：${device.device}    连接：${device.connection || '未连接'}` : '';
        if (type === 'wifi') {
          $('wifiConnectFields').disabled = !available || !caps.manage;
          $('wifiConnectFields').hidden = !available;
          $('wifiConnectUnavailable').hidden = available;
          const connected = device?.state?.startsWith('connected') && device.wifiMode !== 'ap';
          $('wifiFields').disabled = !connected || !caps.manage;
          $('wifiUnavailable').hidden = !!connected;
          $('wifiUnavailable').textContent = available ? '请先连接 Wi-Fi，再设置无线网络参数。' : '未检测到无线网卡。';
        }
        populateNetworkConfig(type);
      }
      message('networkStatus', '网络状态已更新。'); await refreshHotspot();
    } catch (error) { message('networkStatus', error.message || '读取网络状态失败。', true); }
    finally { networkBusy = false; if (networkPageVisible()) networkTimer = setTimeout(refreshNetwork, 12000); }
  }
  function networkDeviceType(dev) {
    const kind = String(dev.type || dev.deviceType || '').toLowerCase();
    if (kind.includes('wifi') || kind.includes('wireless') || kind.includes('802-11')) return 'wifi';
    if (kind.includes('ethernet') || kind.includes('802-3')) return 'ethernet';
    return kind;
  }
  function networkField(type, id) { return $(type === 'wifi' ? 'wifi' + id[0].toUpperCase() + id.slice(1) : id); }
  function populateNetworkConfig(type) {
    const select = networkField(type, 'netDevice');
    const fields = ['netAddress', 'netPrefix', 'netGateway', 'netDns', 'netMode'];
    if (select.dataset.loaded === select.value) return;
    if (select.dataset.loaded) networkDrafts.set(type + ':' + select.dataset.loaded, Object.fromEntries(fields.map((id) => [id, networkField(type, id).value])));
    select.dataset.loaded = select.value;
    const dev = networkDevices.find((item) => item.device === select.value);
    if (!dev) return;
    const draft = networkDrafts.get(type + ':' + dev.device);
    const [ip, prefix] = String(dev.configuredIPv4 || dev.ipv4 || '').split('/', 2);
    const dns = dev.configuredDNS || dev.dns || '';
    const values = draft || { netAddress: ip, netPrefix: /^\d+$/.test(prefix || '') ? prefix : '24', netGateway: dev.configuredGateway || dev.gateway || '', netDns: Array.isArray(dns) ? dns.join(', ') : String(dns).replace(/\n/g, ', '), netMode: dev.ipv4Method === 'manual' ? 'static' : 'dhcp' };
    for (const id of fields) networkField(type, id).value = values[id];
    syncNetworkFields(type);
  }
  function syncNetworkFields(type) {
    for (const input of networkField(type, 'staticFields').querySelectorAll('input')) input.disabled = networkField(type, 'netMode').value !== 'static';
  }
  function networkPrefix(value) {
    if (!value.includes('.')) { const prefix = Number(value || 24); if (Number.isInteger(prefix) && prefix >= 0 && prefix <= 32) return prefix; }
    else {
      const parts = value.split('.');
      if (parts.length === 4 && parts.every((part) => /^\d{1,3}$/.test(part) && Number(part) <= 255)) {
        const bits = parts.map((part) => Number(part).toString(2).padStart(8, '0')).join('');
        if (/^1*0*$/.test(bits)) return bits.indexOf('0') < 0 ? 32 : bits.indexOf('0');
      }
    }
    throw new Error('子网掩码格式不正确，例如 255.255.255.0 或 24');
  }
  function showCheckpoint(data) {
    $('networkCheckpoint').hidden = false;
    const tick = () => {
      const remaining = Math.max(0, Math.ceil((data.expiresAt - Date.now()) / 1000));
      $('checkpointClock').textContent = remaining ? `剩余 ${remaining} 秒` : '确认时间已到，请等待系统恢复';
      if (!remaining) { clearInterval(checkpointTimer); localStorage.removeItem(checkpointKey); $('networkCheckpoint').hidden = true; message('networkStatus', '网络确认期限已到，系统正在自动恢复此前配置。', true); }
    };
    clearInterval(checkpointTimer); tick(); checkpointTimer = setInterval(tick, 1000);
  }
  async function restoreNetworkCheckpoint() {
    try {
      const saved = JSON.parse(localStorage.getItem(checkpointKey) || 'null'); if (!saved?.token) return;
      const state = await request(`network/confirm?token=${encodeURIComponent(saved.token)}`, { signal: AbortSignal.timeout(6000) });
      if (state.pending) { if (state.expiresAt) saved.expiresAt = new Date(state.expiresAt).getTime(); localStorage.setItem(checkpointKey, JSON.stringify(saved)); showCheckpoint(saved); activatePage('network'); }
      else localStorage.removeItem(checkpointKey);
    } catch (_) { /* Keep the saved token for an explicit retry after reconnect. */ }
  }
  async function checkpointAction(confirmed) {
    const buttons = [$('confirmNetwork'), $('restoreNetwork')]; if (buttons.some((b) => b.disabled)) return;
    let saved; try { saved = JSON.parse(localStorage.getItem(checkpointKey) || 'null'); } catch (_) { saved = null; }
    if (!saved?.token) { message('networkStatus', '没有找到待确认的网络更改。', true); return; }
    setBusy(buttons, true);
    try {
      await request('network/confirm', { method: 'POST', body: JSON.stringify({ token: saved.token, confirmed }), signal: AbortSignal.timeout(10000) });
      localStorage.removeItem(checkpointKey); clearInterval(checkpointTimer); $('networkCheckpoint').hidden = true;
      message('networkStatus', confirmed ? '网络配置已确认保存。' : '已请求恢复原网络配置。'); refreshNetwork();
    } catch (error) { message('networkStatus', error.message || '操作失败，请重试。', true); }
    finally { setBusy(buttons, false); }
  }
  $('newAddressLink').addEventListener('click', () => {
    let saved; try { saved = JSON.parse(localStorage.getItem(checkpointKey) || 'null'); } catch (_) { saved = null; }
    const host = saved?.address || $('netAddress').value.trim();
    if (!saved?.token || !host) { message('networkStatus', '请先在 IPv4 地址中填写新地址并应用网络更改。', true); return; }
    const url = platform ? new URL(location.href) : new URL(location.pathname + location.search, `${location.protocol}//${host}${location.port ? `:${location.port}` : ''}`);
    url.hash = new URLSearchParams({ 'network-token': saved.token }).toString();
    const link = $('checkpointLink'); link.href = url.href; link.textContent = `打开新地址确认页面：${url.href}`; link.hidden = false;
    message('networkStatus', '在新终端地址打开下面的链接，即可继续确认或恢复。');
  });
  $('confirmNetwork').addEventListener('click', () => checkpointAction(true));
  $('restoreNetwork').addEventListener('click', () => checkpointAction(false));
  $('refreshNetwork').addEventListener('click', refreshNetwork);
  for (const type of ['ethernet', 'wifi']) {
    networkField(type, 'netDevice').addEventListener('change', () => populateNetworkConfig(type));
    networkField(type, 'netMode').addEventListener('change', () => syncNetworkFields(type));
    syncNetworkFields(type);
    networkField(type, 'applyNetwork').addEventListener('click', async () => {
      const button = networkField(type, 'applyNetwork'); if (button.disabled || !caps.manage || !networkField(type, 'netDevice').value) return; button.disabled = true;
      try {
        const dns = networkField(type, 'netDns').value.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);
        const body = { type, device: networkField(type, 'netDevice').value, mode: networkField(type, 'netMode').value, address: networkField(type, 'netAddress').value.trim(), prefix: networkPrefix(networkField(type, 'netPrefix').value.trim()), gateway: networkField(type, 'netGateway').value.trim(), dns };
        if (type === 'wifi') { const dev = networkDevices.find((item) => item.device === body.device); body.ssid = dev?.ssid || ''; body.password = ''; }
        const result = await request('network/apply', { method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(15000) });
        if (result.token && result.expiresAt) { const saved = { token: result.token, expiresAt: new Date(result.expiresAt).getTime(), address: body.mode === 'static' ? body.address : '' }; localStorage.setItem(checkpointKey, JSON.stringify(saved)); showCheckpoint(saved); }
        message(type + 'ApplyStatus', '网络更改已提交，请在重新连通后确认。');
      } catch (error) { message(type + 'ApplyStatus', error.message || '应用网络配置失败。', true); }
      finally { button.disabled = false; }
    });
  }
  $('connectWifi').addEventListener('click', async () => {
    const button = $('connectWifi');
    const device = $('wifiNetDevice').value;
    if (button.disabled || !caps.manage || !device) return;
    button.disabled = true;
    try {
      const body = { type: 'wifi', device, mode: 'dhcp', prefix: 24, dns: [], ssid: $('wifiNetwork').value.trim(), password: $('wifiPassword').value };
      const result = await request('network/apply', { method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(15000) });
      $('wifiPassword').value = '';
      if (result.token && result.expiresAt) { const saved = { token: result.token, expiresAt: new Date(result.expiresAt).getTime(), address: '' }; localStorage.setItem(checkpointKey, JSON.stringify(saved)); showCheckpoint(saved); }
      message('wifiConnectStatus', '正在连接，请在重新连通后确认。');
    } catch (error) { message('wifiConnectStatus', error.message || '连接失败。', true); }
    finally { button.disabled = false; }
  });
  $('scanWifi').addEventListener('click', async () => {
    const button = $('scanWifi'); button.disabled = true;
    try {
      const result = await request('network/wifi', { signal: AbortSignal.timeout(25000) }); const select = $('wifiChoices'); select.replaceChildren();
      for (const item of result.networks || []) { if (!item.ssid) continue; const o = document.createElement('option'); o.value = item.ssid; o.label = `${item.ssid} · ${item.signal ?? '—'}%${item.security ? ` · ${item.security}` : ''}${item.inUse ? ' · 当前连接' : ''}`; select.append(o); }
      message('wifiStatus', result.networks?.length ? `发现 ${result.networks.length} 个网络。` : '没有发现 Wi-Fi 网络。');
    } catch (error) { message('wifiStatus', error.message || '扫描失败。', true); }
    finally { button.disabled = false; }
  });
  async function hotspotAction(action) {
    const buttons = [$('startHotspot'), $('stopHotspot'), $('revealHotspot')]; if (hotspotBusy) return;
    hotspotBusy = true;
    setBusy(buttons, true);
    try {
      const timeout = action === 'start' ? 60000 : 15000;
      const result = await request('network/hotspot', { method: 'POST', body: JSON.stringify({ action, interface: $('hotspotInterface').value }), signal: AbortSignal.timeout(timeout) });
      if (action === 'credentials') { $('hotspotCredentials').textContent = `网络：${result.ssid || '未提供'}　密码：${result.password || '未提供'}`; $('hotspotCredentials').hidden = false; }
      else $('hotspotCredentials').hidden = true;
      message('hotspotMessage', action === 'start' ? '热点已开启。' : action === 'stop' ? '热点已关闭。' : '凭据仅在本次操作后显示。');
    } catch (error) { message('hotspotMessage', error.message || '热点操作失败。', true); }
    finally { hotspotBusy = false; setBusy(buttons, false); await refreshHotspot(); }
  }
  async function refreshHotspot() {
    try { const state = await request('network/hotspot', { signal: AbortSignal.timeout(8000) }); const node = $('hotspotStatus'); node.textContent = state.supported ? `${state.active ? '已开启' : '已关闭'}${state.interface ? ` · ${state.interface}` : ''}${state.ssid ? ` · ${state.ssid}` : ''}${state.address ? ` · ${state.address}` : ''}` : '此设备不支持维护热点。请连接以太网，或使用现有 Wi-Fi 接入设备。'; const select = $('hotspotInterface'); const prior = select.value; select.replaceChildren(); const available = (state.interfaces || []).filter((i) => i.ap); for (const iface of available) { const option = document.createElement('option'); option.value = iface.name; option.textContent = iface.name; select.append(option); } if ([...select.options].some((o) => o.value === prior)) select.value = prior; else if (state.interface) select.value = state.interface; for (const id of ['startHotspot','stopHotspot','revealHotspot']) $(id).disabled = !state.supported || !caps.manage || hotspotBusy; $('startHotspot').disabled ||= !!state.active || !available.length; $('stopHotspot').disabled ||= !state.active; $('revealHotspot').disabled ||= !available.length; }
    catch (error) { $('hotspotStatus').textContent = error.message || '无法读取热点状态。'; }
  }
  $('startHotspot').addEventListener('click', () => hotspotAction('start'));
  $('stopHotspot').addEventListener('click', () => hotspotAction('stop'));
  $('revealHotspot').addEventListener('click', () => hotspotAction('credentials'));

  function remotePageVisible() { return caps.input && activePage === 'remote' && document.visibilityState === 'visible'; }
  function realtimeActive() { return !!rfb && realtimeMode && remotePageVisible(); }
  function syncRemoteDisplay(visible) {
    $('remoteMode').textContent = realtimeMode ? '切换截图模式' : '切换实时桌面';
    $('refreshScreen').hidden = realtimeMode;
    if (!realtimeMode) $('remoteHelp').textContent = '截图每 5 秒更新一次；画面支持点击、拖动和滚轮操作。';
    if (!visible) { stopDesktop(); syncScreenshotPolling(false); return; }
    if (realtimeMode) {
      if (screenshotTimer) clearTimeout(screenshotTimer); screenshotTimer = null;
      if (screenshotController) screenshotController.abort();
      startDesktop();
    } else {
      stopDesktop(); syncScreenshotPolling(true);
    }
  }
  function clearRFBScreen() { $('desktopMount').replaceChildren(); $('desktopMount').hidden = true; remoteFrame.classList.remove('is-live'); remoteFrame.style.removeProperty('--desktop-ratio'); }
  function stopDesktop() {
    desktopGeneration += 1;
    if (rfb) { const old = rfb; rfb = null; try { old.disconnect(); } catch (_) {} }
    clearRFBScreen();
  }
  async function startDesktop() {
    if (!remotePageVisible() || !realtimeMode || rfb) return;
    const generation = ++desktopGeneration;
    if (screenshotUrl) { URL.revokeObjectURL(screenshotUrl); screenshotUrl = null; }
    $('remoteImage').removeAttribute('src'); $('remoteImage').hidden = true; $('desktopMount').hidden = false; remoteFrame.classList.add('is-live'); $('remotePlaceholder').hidden = false; $('remotePlaceholder').textContent = '正在连接实时桌面…';
    $('refreshScreen').hidden = true; $('retryDesktop').hidden = true;
    message('remoteStatus', '正在连接…');
    try {
      rfbModulePromise ||= import('./novnc/core/rfb.js');
      const { default: RFB } = await rfbModulePromise;
      if (generation !== desktopGeneration || !remotePageVisible() || !realtimeMode) return;
      const ws = new URL('api/v1/terminal/remote/desktop', location.href);
      ws.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
      const client = new RFB($('desktopMount'), ws.href);
      rfb = client; client.scaleViewport = true; client.resizeSession = false; client.qualityLevel = 5; client.compressionLevel = 6;
      client.addEventListener('connect', () => { if (rfb === client) { $('remotePlaceholder').hidden = true; $('remoteHelp').textContent = '实时画面，支持鼠标、键盘、触控和滚轮。离开本页自动断开。'; message('remoteStatus', '实时桌面已连接。'); } });
      client.addEventListener('disconnect', (event) => {
        if (rfb !== client) return;
        rfb = null; clearRFBScreen();
        if (remotePageVisible() && realtimeMode) {
          $('remotePlaceholder').hidden = false; $('remotePlaceholder').textContent = '实时桌面连接已断开。';
          $('retryDesktop').hidden = false; message('remoteStatus', event.detail?.clean ? '连接已关闭，请重试。' : '连接中断，请重试。', true);
        }
      });
      client.addEventListener('credentialsrequired', () => message('remoteStatus', '远程桌面需要凭据，暂时无法连接。', true));
      client.addEventListener('securityfailure', (event) => message('remoteStatus', event.detail?.reason || '远程桌面安全协商失败。', true));
    } catch (error) {
      if (generation !== desktopGeneration || !remotePageVisible() || !realtimeMode) return;
      clearRFBScreen(); $('remotePlaceholder').textContent = '无法加载实时桌面。'; $('retryDesktop').hidden = false;
      rfbModulePromise = null;
      message('remoteStatus', error.message || '实时桌面连接失败。', true);
    }
  }
  function sendRFBKey(keysym, code) { if (rfb) { rfb.sendKey(keysym, code, true); rfb.sendKey(keysym, code, false); } }
  function sendRFBShortcut(name) {
    if (!rfb) return;
    if (name === 'ctrl+alt+s') {
      rfb.sendKey(0xffe3, 'ControlLeft', true); rfb.sendKey(0xffe9, 'AltLeft', true);
      sendRFBKey(0x73, 'KeyS'); rfb.sendKey(0xffe9, 'AltLeft', false); rfb.sendKey(0xffe3, 'ControlLeft', false); return;
    }
    const keys = { Return: [0xff0d, 'Enter'], Escape: [0xff1b, 'Escape'], Tab: [0xff09, 'Tab'], BackSpace: [0xff08, 'Backspace'] };
    const entry = keys[name]; if (entry) sendRFBKey(...entry);
  }
  $('remoteMode').addEventListener('click', () => {
    realtimeMode = !realtimeMode; $('remoteMode').textContent = realtimeMode ? '切换截图模式' : '切换实时桌面';
    localStorage.setItem(pageKey + ':remote-mode', realtimeMode ? 'desktop' : 'screenshot');
    $('remoteHelp').textContent = realtimeMode ? '连接实时桌面，支持鼠标、键盘、触控和滚轮。' : '截图每 5 秒更新一次；画面支持点击、拖动和滚轮操作。';
    $('refreshScreen').hidden = realtimeMode; $('retryDesktop').hidden = true;
    releaseRemotePointer(); syncRemoteDisplay(true);
  });
  $('retryDesktop').addEventListener('click', () => { stopDesktop(); startDesktop(); });
  function syncScreenshotPolling(immediate = false) {
    if (realtimeMode) { stopScreenshotInput(); if (screenshotTimer) clearTimeout(screenshotTimer); screenshotTimer = null; if (screenshotController) screenshotController.abort(); return; }
    if (screenshotTimer) clearTimeout(screenshotTimer); screenshotTimer = null;
    if (!remotePageVisible()) {
      stopScreenshotInput();
      if (screenshotController) screenshotController.abort();
      if (screenshotUrl) { URL.revokeObjectURL(screenshotUrl); screenshotUrl = null; }
      $('remoteImage').removeAttribute('src'); $('remoteImage').hidden = true; $('remotePlaceholder').hidden = false;
      return;
    }
    connectScreenshotInput();
    screenshotTimer = setTimeout(refreshScreenshot, immediate ? Math.max(0, 5000 - (Date.now() - lastScreenshotAt)) : 0);
  }
  function refreshAfterRemoteAction() {
    if (realtimeMode || !remotePageVisible()) return;
    screenshotNotBefore = Date.now() + 500;
    if (screenshotInFlight) return;
    if (screenshotTimer) clearTimeout(screenshotTimer);
    screenshotTimer = setTimeout(refreshScreenshot, Math.max(0, screenshotNotBefore - Date.now()));
  }
  async function refreshScreenshot() {
    if (realtimeMode || !remotePageVisible() || screenshotInFlight) return;
    if (remoteQueue.length || [...remoteInputPending.values()].some(item => item.changed)) {
      if (screenshotTimer) clearTimeout(screenshotTimer);
      screenshotTimer = setTimeout(refreshScreenshot, 100);
      return;
    }
    if (Date.now() < screenshotNotBefore) {
      if (screenshotTimer) clearTimeout(screenshotTimer);
      screenshotTimer = setTimeout(refreshScreenshot, screenshotNotBefore - Date.now());
      return;
    }
    screenshotNotBefore = 0;
    screenshotInFlight = true; $('refreshScreen').disabled = true;
    const controller = new AbortController(); screenshotController = controller; const timeout = setTimeout(() => controller.abort(), 10000);
    try {
      const response = await fetch('api/v1/terminal/remote/screen', { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
      if (!response.ok) throw new Error((await response.text()).slice(0, 200) || `HTTP ${response.status}`);
      screenGeometry = { width: Number(response.headers.get('X-Screen-Width')) || 0, height: Number(response.headers.get('X-Screen-Height')) || 0 };
      const blob = await response.blob(); if (blob.size > 5 * 1024 * 1024) throw new Error('画面文件过大，已停止加载。');
      if (!remotePageVisible() || screenshotController !== controller || controller.signal.aborted) return;
      const next = URL.createObjectURL(blob); const image = $('remoteImage'); image.onload = () => { if (screenshotUrl && screenshotUrl !== next) URL.revokeObjectURL(screenshotUrl); screenshotUrl = next; $('remotePlaceholder').hidden = true; image.hidden = false; }; image.onerror = () => { URL.revokeObjectURL(next); message('remoteStatus', '无法显示大屏画面。', true); };
      image.src = next; lastScreenshotAt = Date.now(); message('remoteStatus', '正在显示最新画面。');
    } catch (error) { message('remoteStatus', error.message || '读取画面失败。', true); }
    finally {
      clearTimeout(timeout); screenshotInFlight = false; screenshotController = null; $('refreshScreen').disabled = false;
      if (screenshotTimer) clearTimeout(screenshotTimer);
      if (!realtimeMode && remotePageVisible()) screenshotTimer = setTimeout(refreshScreenshot, screenshotNotBefore ? Math.max(0, screenshotNotBefore - Date.now()) : 5000);
    }
  }
  $('refreshScreen').addEventListener('click', () => { if (realtimeMode) return; if (screenshotTimer) clearTimeout(screenshotTimer); refreshScreenshot(); });
  function pointerPosition(event, clamp = false) {
    const image = $('remoteImage'); if (image.hidden) return null;
    const rect = image.getBoundingClientRect(); if (!rect.width || !rect.height) return null;
    if (!clamp && (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom)) return null;
    const sourceWidth = screenGeometry.width || image.naturalWidth; const sourceHeight = screenGeometry.height || image.naturalHeight;
    const x = Math.max(0, Math.min(sourceWidth - 1, Math.round((event.clientX - rect.left) / rect.width * sourceWidth)));
    const y = Math.max(0, Math.min(sourceHeight - 1, Math.round((event.clientY - rect.top) / rect.height * sourceHeight)));
    return { x, y };
  }
  function pointerAction(phase, position, button = 1, modifiers = []) {
    return remoteAction({ action: 'pointer', session: pointerSession, phase, button, modifiers, ...position });
  }
  function flushPointerMove() {
    if (pointerMoveTimer) clearTimeout(pointerMoveTimer); pointerMoveTimer = null;
    if (!pointerMovePending) return;
    const pending = pointerMovePending; pointerMovePending = null;
    pointerAction('move', pending.position, pending.button);
  }
  function releaseRemotePointer(send = true) {
    if (pointerMoveTimer) clearTimeout(pointerMoveTimer); pointerMoveTimer = null;
    pointerMovePending = null;
    if (!activePointer) return;
    const pointer = activePointer; activePointer = null;
    if (send) pointerAction('release', pointer.position, pointer.button);
    if ($('remoteFrame').hasPointerCapture(pointer.id)) $('remoteFrame').releasePointerCapture(pointer.id);
  }
  const remoteFrame = $('remoteFrame');
  // RFB changes the canvas bitmap dimensions when the remote desktop changes.
  // Follow those dimensions without changing the remote screen's resolution.
  new MutationObserver(() => {
    const canvas = $('desktopMount').querySelector('canvas');
    if (canvas?.width > 0 && canvas.height > 0) remoteFrame.style.setProperty('--desktop-ratio', String(canvas.width / canvas.height));
  }).observe($('desktopMount'), { childList: true, subtree: true, attributes: true, attributeFilter: ['width', 'height'] });
  remoteFrame.tabIndex = 0;
  // Forward button edges immediately. The remote application owns click/double-click
  // recognition; delaying the first click would break native selection and dragging.
  remoteFrame.addEventListener('pointerdown', (event) => {
    if (realtimeMode || !remotePageVisible() || activePointer || event.button > 2) return;
    const position = pointerPosition(event); if (!position) return;
    flushPointerMove();
    event.preventDefault(); remoteFrame.focus({ preventScroll: true });
    const button = [1, 2, 3][event.button];
    activePointer = { id: event.pointerId, button, position };
    remoteFrame.setPointerCapture(event.pointerId);
    const modifiers = [];
    if (event.ctrlKey) modifiers.push('ctrl'); if (event.altKey) modifiers.push('alt');
    if (event.shiftKey) modifiers.push('shift'); if (event.metaKey) modifiers.push('super');
    pointerAction('down', position, button, modifiers);
  });
  remoteFrame.addEventListener('pointermove', (event) => {
    if (realtimeMode || !remotePageVisible() || (activePointer && activePointer.id !== event.pointerId)) return;
    const position = pointerPosition(event, !!activePointer); if (!position) return;
    if (activePointer) activePointer.position = position;
    pointerMovePending = { position, button: activePointer?.button || 1 };
    if (!pointerMoveTimer) pointerMoveTimer = setTimeout(flushPointerMove, 50);
  });
  remoteFrame.addEventListener('pointerup', (event) => {
    if (realtimeMode || !activePointer || event.pointerId !== activePointer.id) return;
    event.preventDefault();
    flushPointerMove();
    const pointer = activePointer; activePointer = null;
    pointerAction('up', pointerPosition(event, true) || pointer.position, pointer.button);
    if (remoteFrame.hasPointerCapture(event.pointerId)) remoteFrame.releasePointerCapture(event.pointerId);
  });
  remoteFrame.addEventListener('pointercancel', releaseRemotePointer);
  remoteFrame.addEventListener('lostpointercapture', releaseRemotePointer);
  remoteFrame.addEventListener('contextmenu', (event) => event.preventDefault());
  remoteFrame.addEventListener('dragstart', (event) => event.preventDefault());
  remoteFrame.addEventListener('wheel', (event) => {
    if (realtimeMode || !remotePageVisible() || !pointerPosition(event) || !event.deltaY) return;
    event.preventDefault();
    flushPointerMove(); pointerAction('move', pointerPosition(event));
    remoteAction({ action: 'scroll', direction: event.deltaY < 0 ? 'up' : 'down', amount: Math.min(10, Math.max(1, Math.round(Math.abs(event.deltaY) / 100))) });
  }, { passive: false });
  function screenshotKeyboardKey(event) {
    const names = { Control: 'ctrl', Alt: 'alt', Shift: 'shift', Meta: 'super', Enter: 'Return', Esc: 'Escape', Backspace: 'BackSpace', ' ': 'space', ArrowLeft: 'Left', ArrowRight: 'Right', ArrowUp: 'Up', ArrowDown: 'Down', PageUp: 'Page_Up', PageDown: 'Page_Down' };
    const codes = { Minus: 'minus', Equal: 'equal', BracketLeft: 'bracketleft', BracketRight: 'bracketright', Backslash: 'backslash', Semicolon: 'semicolon', Quote: 'apostrophe', Backquote: 'grave', Comma: 'comma', Period: 'period', Slash: 'slash' };
    // Track the physical base key so releasing Shift before a letter still sends
    // the matching key-up. The remote X server applies held modifiers and repeat.
    if (/^Key[A-Z]$/.test(event.code)) return event.code.slice(3).toLowerCase();
    if (/^Digit[0-9]$/.test(event.code)) return event.code.slice(5);
    if (codes[event.code]) return codes[event.code];
    return names[event.key] || (/^(?:[a-zA-Z0-9]|F(?:[1-9]|1[0-2])|Escape|Tab|Delete|Home|End|Insert)$/.test(event.key) ? event.key : null);
  }
  remoteFrame.addEventListener('keydown', (event) => {
    if (realtimeMode || !remotePageVisible() || event.isComposing) return;
    const key = screenshotKeyboardKey(event); if (!key) return;
    event.preventDefault();
    const code = event.code || event.key;
    if (remoteKeysHeld.has(code) || event.repeat) return;
    for (const [mod, pressed] of [['ctrl', event.ctrlKey], ['alt', event.altKey], ['shift', event.shiftKey], ['super', event.metaKey]]) {
      if (pressed && mod !== key && ![...remoteKeysHeld.values()].includes(mod)) {
        remoteKeysHeld.set('modifier:' + mod, mod);
        remoteAction({ action: 'keyboard', phase: 'down', key: mod });
      }
    }
    const alreadyHeld = [...remoteKeysHeld.values()].includes(key);
    remoteKeysHeld.set(code, key);
    if (!alreadyHeld) remoteAction({ action: 'keyboard', phase: 'down', key });
  });
  remoteFrame.addEventListener('keyup', (event) => {
    if (realtimeMode || !remotePageVisible()) return;
    const code = event.code || event.key;
    const key = remoteKeysHeld.get(code) || screenshotKeyboardKey(event);
    if (!key) return;
    event.preventDefault(); remoteKeysHeld.delete(code);
    if (['ctrl', 'alt', 'shift', 'super'].includes(key)) remoteKeysHeld.delete('modifier:' + key);
    if (![...remoteKeysHeld.values()].includes(key)) remoteAction({ action: 'keyboard', phase: 'up', key });
  });
  function releaseScreenshotInput() {
    releaseRemotePointer(); remoteKeysHeld.clear();
    if (remoteInputSocket?.readyState === WebSocket.OPEN) remoteAction({ action: 'release' });
  }
  remoteFrame.addEventListener('blur', releaseScreenshotInput);
  window.addEventListener('blur', releaseScreenshotInput);
  window.addEventListener('pagehide', () => { stopDesktop(); stopScreenshotInput(); });
  document.querySelectorAll('[data-scroll]').forEach((button) => button.addEventListener('click', () => {
    if (realtimeActive()) sendRFBKey(button.dataset.scroll === 'up' ? 0xff55 : 0xff56, button.dataset.scroll === 'up' ? 'PageUp' : 'PageDown');
    else remoteAction({ action: 'scroll', direction: button.dataset.scroll, amount: 3 });
  }));
  document.querySelectorAll('[data-key]').forEach((button) => button.addEventListener('click', () => {
    if (realtimeActive()) sendRFBShortcut(button.dataset.key); else remoteAction({ action: 'key', key: button.dataset.key });
  }));
  function connectScreenshotInput() {
    if (realtimeMode || !remotePageVisible() || remoteInputSocket) return;
    const url = new URL('api/v1/terminal/remote/input-stream', location.href);
    url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = new WebSocket(url); remoteInputSocket = socket;
    const connectionTimeout = setTimeout(() => { if (socket.readyState === WebSocket.CONNECTING) socket.close(); }, 5000);
    socket.addEventListener('open', () => {
      clearTimeout(connectionTimeout);
      if (remoteInputSocket !== socket) { socket.close(); return; }
      remoteInputHeartbeat = setInterval(() => {
        if ([...remoteInputPending.values()].some(item => Date.now() - item.sentAt > 8000)) {
          stopScreenshotInput(); message('remoteStatus', '输入确认超时，已释放按键；请重新操作。', true); return;
        }
        remoteAction({ action: 'heartbeat' });
      }, 1500);
      flushRemoteInputQueue();
    });
    socket.addEventListener('message', (event) => {
      if (remoteInputSocket !== socket) return;
      let ack;
      try { ack = JSON.parse(event.data); } catch { socket.close(); return; }
      if (ack.error) { message('remoteStatus', ack.error, true); socket.close(); return; }
      const pending = remoteInputPending.get(ack.sequence);
      remoteInputPending.delete(ack.sequence);
      if (pending?.changed) remoteInputChanged = true;
      // Do not capture while actual input is still queued or awaiting execution.
      // Hover and lease heartbeats never postpone an operation's refresh.
      if (remoteInputChanged && !remoteQueue.length && ![...remoteInputPending.values()].some(item => item.changed)) {
        remoteInputChanged = false; refreshAfterRemoteAction();
        message('remoteStatus', '操作已发送。');
      }
    });
    socket.addEventListener('close', () => {
      clearTimeout(connectionTimeout);
      if (remoteInputSocket !== socket) return;
      stopScreenshotInput();
      if (!realtimeMode && remotePageVisible()) message('remoteStatus', '输入连接已断开，下次操作会重新连接。', true);
    });
    socket.addEventListener('error', () => message('remoteStatus', '无法连接远程输入，请重试。', true));
  }
  function stopScreenshotInput() {
    if (remoteInputHeartbeat) clearInterval(remoteInputHeartbeat); remoteInputHeartbeat = null;
    const socket = remoteInputSocket; remoteInputSocket = null;
    remoteQueue.length = 0; remoteInputPending.clear(); remoteInputChanged = false;
    remoteKeysHeld.clear();
    // Closing the ordered transport releases every owned key and pointer on the
    // server. Drop uncertain queued edges instead of replaying them later.
    releaseRemotePointer(false);
    if (socket) socket.close();
  }
  function flushRemoteInputQueue() {
    const socket = remoteInputSocket;
    if (socket?.readyState !== WebSocket.OPEN) return;
    if (socket.bufferedAmount > 64 * 1024 || remoteInputPending.size + remoteQueue.length > 128) {
      stopScreenshotInput(); message('remoteStatus', '输入积压，已释放按键；请重新操作。', true); return;
    }
    while (remoteQueue.length) {
      const body = remoteQueue.shift();
      const sequence = ++remoteInputSequence;
      const changed = !['heartbeat'].includes(body.action) && !(body.action === 'pointer' && body.phase === 'move' && !body.dragging);
      delete body.dragging;
      remoteInputPending.set(sequence, { changed, sentAt: Date.now() });
      socket.send(JSON.stringify({ ...body, sequence }));
    }
  }
  function remoteAction(body) {
    if (!caps.input) { message('remoteStatus', '当前账号没有远程输入权限。', true); return; }
    if (realtimeMode || !remotePageVisible()) return;
    body = { ...body, session: pointerSession };
    if (body.action === 'pointer' && body.phase === 'move') body.dragging = !!activePointer;
    if (body.action === 'pointer' && body.phase === 'move' && remoteQueue.at(-1)?.action === 'pointer' && remoteQueue.at(-1)?.phase === 'move') remoteQueue[remoteQueue.length - 1] = body;
    else remoteQueue.push(body);
    if (remoteQueue.length > 128) { stopScreenshotInput(); return; }
    connectScreenshotInput(); flushRemoteInputQueue();
  }
  document.addEventListener('visibilitychange', () => { syncAgentStatusPolling(true); syncNetworkPolling(true); syncRemoteDisplay(remotePageVisible()); });

  load();
})();
