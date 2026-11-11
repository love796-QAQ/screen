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
  let updateState = {};
  let updateTimer = null;
  let updateRequestBusy = false;
  let pendingInstallVersion = '';
  let pendingInstallSource = '';
  let pendingInstallPackageSHA256 = '';
  let agentStatusTimer = null;
  let agentStatusGeneration = 0;
  let agentStatusInFlight = false;
  let agentStatusAbortController = null;
  const pageInfo = {
    screen: { title: '大屏设置', description: '管理当前大屏启动页面与设备信息。' },
    maintenance: { title: '设备维护', description: '管理运维平台连接、设备时间与浏览器维护。' },
    network: { title: '网络设置', description: '查看网络状态，配置以太网、Wi-Fi 与临时维护热点。' },
    remote: { title: '远程大屏', description: '查看大屏画面并发送点击、滚动、按键和文字。' },
  };
  let networkDevices = [];
  let networkTimer = null;
  let networkBusy = false;
  let clockBusy = false;
  let clockReadInFlight = false;
  let clockGeneration = 0;
  let networkGeneration = 0;
  let checkpointTimer = null;
  let wifiAutoPollTimer = null;
  let wifiAutoPollGeneration = 0;
  let wifiAutoFinished = false;
  let hotspotBusy = false;
  let hotspotGeneration = 0;
  let wifiScanResults = [];
  const wifiScanRows = new Map();
  let wifiSelection = null;
  let wifiUseSaved = false;
  let wifiConnectBusy = false;
  let knownWifiNetworks = [];
  let knownWifiBusy = false;
  let knownWifiLoading = false;
  let wifiIPDraft = null;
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
    if (options.body !== undefined && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json');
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

  function enhanceNetworkChoices() {
    const descriptions = {
      wifiNetMode: ['DHCP 自动分配地址', '填写 IP、网关和 DNS'],
      netMode: ['DHCP 自动分配地址', '填写 IP、网关和 DNS'],
      manualWifiSecurity: ['使用无线网络密码', '无需密码即可连接'],
    };
    for (const [id, hints] of Object.entries(descriptions)) {
      const select = $(id);
      const label = document.querySelector(`label[for="${id}"]`);
      label.id = `${id}Label`;
      const group = document.createElement('div');
      group.className = 'choice-group'; group.setAttribute('role', 'radiogroup');
      group.setAttribute('aria-labelledby', label.id);
      const buttons = Array.from(select.options, (option, index) => {
        const button = document.createElement('button'); button.type = 'button';
        button.className = 'choice-option'; button.setAttribute('role', 'radio');
        button.dataset.value = option.value;
        const title = document.createElement('strong');
        title.textContent = id === 'manualWifiSecurity' ? option.textContent : option.value === 'dhcp' ? '自动获取' : '手动设置';
        const hint = document.createElement('span'); hint.textContent = hints[index];
        button.append(title, hint); group.append(button);
        button.addEventListener('click', () => {
          if (select.matches(':disabled')) return;
          select.value = option.value; select.dispatchEvent(new Event('change', { bubbles: true }));
        });
        return button;
      });
      const sync = () => buttons.forEach((button) => {
        const selected = button.dataset.value === select.value;
        button.setAttribute('aria-checked', String(selected));
        button.tabIndex = selected ? 0 : -1;
        button.disabled = select.disabled;
      });
      group.addEventListener('keydown', (event) => {
        if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key) || select.matches(':disabled')) return;
        event.preventDefault();
        let index = buttons.indexOf(document.activeElement);
        index = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1 : (index + (['ArrowLeft', 'ArrowUp'].includes(event.key) ? -1 : 1) + buttons.length) % buttons.length;
        buttons[index].click(); buttons[index].focus();
      });
      select.classList.add('choice-native'); select.tabIndex = -1; select.setAttribute('aria-hidden', 'true');
      label.addEventListener('click', (event) => { event.preventDefault(); buttons.find(button => button.tabIndex === 0)?.focus(); });
      select.after(group); select.addEventListener('change', sync);
      select.syncChoice = sync;
      new MutationObserver(sync).observe(select, { attributes: true, attributeFilter: ['disabled'] });
      sync();
    }
  }

  function confirmNetworkForget(text) {
    const dialog = $('confirmWifiDialog');
    if (dialog.open) return Promise.resolve(false);
    $('confirmWifiMessage').textContent = text;
    dialog.returnValue = 'cancel';
    return new Promise(resolve => {
      dialog.addEventListener('close', () => resolve(dialog.returnValue === 'forget'), { once: true });
      dialog.showModal();
    });
  }

  enhanceNetworkChoices();

  function configurePermissions() {
    document.documentElement.dataset.canManage = String(caps.manage);
    setVisible($('kioskSection'), caps.manage);
    setVisible($('readonlyNotice'), !caps.manage);
    setVisible($('agentSection'), caps.manage);
    setVisible($('cacheSection'), caps.manage);
    setVisible($('inputSection'), caps.input);
    setVisible($('networkManage'), caps.manage);
    setVisible($('wifiConnectTools'), caps.manage);
    setVisible($('hotspotCard'), caps.manage);
    setVisible($('wifiParameters'), caps.manage);
    setVisible($('ethernetConfig'), caps.manage);
    setBusy([$('syncNtp'), $('syncClock')], !caps.manage || clockBusy);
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
    if (name !== 'network' && $('knownWifiDialog').open) $('knownWifiDialog').close();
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
    syncUpdatePolling();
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
    if ($('systemVersion')) $('systemVersion').textContent = terminalVersion;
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
    void refreshClock();
    networkBusy = true;
    try {
      const result = await request('network', { signal: AbortSignal.timeout(8000) });
      networkDevices = (Array.isArray(result.devices) ? result.devices : []).filter((device) => {
        const type = String(device.type || device.deviceType || '').toLowerCase();
        return device.device !== 'lo' && !String(device.device || '').startsWith('p2p-dev-') && type !== 'loopback' && type !== 'wifi-p2p';
      });
      const host = $('networkDevices'); host.replaceChildren();
      const visibleDevices = networkDevices.filter(device => device.wifiMode !== 'ap');
      $('networkConnectionSummary').textContent = visibleDevices.filter(device => device.state === 'connected').map(device => `${device.type === 'wifi' ? 'Wi-Fi' : device.type === 'ethernet' ? '有线' : device.device} · ${device.ipv4 || device.connection || '已连接'}`).join(' / ') || '当前没有已连接的网络';
      $('networkDeviceCount').textContent = `${visibleDevices.length} 个接口`;
      if (!visibleDevices.length) host.textContent = '没有可用网络接口。';
      for (const dev of visibleDevices) {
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
        networkField(type, 'connectionSummary').textContent = device ? `接口 ${device.device}` : '';
        if (type === 'wifi') {
          $('wifiConnectUnavailable').hidden = available;
          $('scanWifi').disabled = !available || !caps.manage;
          renderWifiSelection();
        }
        populateNetworkConfig(type);
      }
      renderWifiConnection();
      message('networkStatus', '网络状态已更新。'); await Promise.allSettled([refreshHotspot(), loadKnownWifi()]);
    } catch (error) { message('networkStatus', error.message || '读取网络状态失败。', true); }
    finally { networkBusy = false; if (networkPageVisible()) networkTimer = setTimeout(refreshNetwork, 12000); }
  }
  function formatClock(unixMillis, timezone) {
    const date = new Date(Number(unixMillis));
    if (!Number.isFinite(date.getTime())) return '时间不可用';
    try { return new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'medium', ...(timezone ? { timeZone: timezone } : {}) }).format(date); }
    catch (_) { return date.toLocaleString(); }
  }
  function showClockState(state) {
    $('deviceClock').textContent = formatClock(state.unixMillis, state.timezone);
    $('deviceTimezone').textContent = state.timezone ? `时区：${state.timezone}` : '时区：未提供';
    $('browserClock').textContent = formatClock(Date.now());
    $('clockNtpEnabled').textContent = `NTP：${state.ntpEnabled ? '已启用' : '未启用'}`;
    $('clockNtpSync').textContent = `同步状态：${state.ntpSynchronized ? '已与 NTP 同步' : '尚未与 NTP 同步'}`;
    $('clockNtpServer').textContent = `默认 NTP 服务器：${state.ntpServer || '未提供'}`;
    const badge = $('clockNtpState');
    badge.textContent = state.ntpSynchronized ? 'NTP 已同步' : (state.ntpEnabled ? 'NTP 尚未同步' : 'NTP 未启用');
    badge.classList.toggle('is-synced', !!state.ntpSynchronized);
  }
  async function refreshClock() {
    if (!['network', 'maintenance'].includes(activePage) || document.visibilityState !== 'visible' || clockBusy || clockReadInFlight) return;
    clockReadInFlight = true;
    const generation = ++clockGeneration;
    try {
      const state = await request('time', { signal: AbortSignal.timeout(8000) });
      if (generation === clockGeneration && !clockBusy) showClockState(state);
    }
    catch (error) { if (generation === clockGeneration && !clockBusy) message('clockStatus', error.message || '读取设备时间失败，请重试。', true); }
    finally { clockReadInFlight = false; }
  }
  async function syncDeviceClock(useNtp) {
    const button = $(useNtp ? 'syncNtp' : 'syncClock');
    if (button.disabled || !caps.manage || clockBusy) return;
    const buttons = [$('syncNtp'), $('syncClock')];
    const label = button.textContent;
    clockGeneration += 1;
    clockBusy = true;
    setBusy(buttons, true);
    button.textContent = useNtp ? '等待 NTP 响应…' : '正在同步…';
    message('clockStatus', '');
    try {
      const body = useNtp ? { source: 'ntp' } : { unixMillis: Date.now() };
      const state = await request('time', { method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(35000) });
      showClockState(state);
      message('clockStatus', useNtp ? '设备时间已通过 NTP 校准。' : '设备时间已按当前手机/电脑时间设置。');
    } catch (error) { message('clockStatus', error.message || '同步设备时间失败，请重试。', true); }
    finally {
      clockBusy = false;
      button.textContent = label;
      setBusy(buttons, !caps.manage);
    }
  }
  $('syncNtp').addEventListener('click', () => syncDeviceClock(true));
  $('syncClock').addEventListener('click', () => syncDeviceClock(false));
  function networkDeviceType(dev) {
    const kind = String(dev.type || dev.deviceType || '').toLowerCase();
    if (kind.includes('wifi') || kind.includes('wireless') || kind.includes('802-11')) return 'wifi';
    if (kind.includes('ethernet') || kind.includes('802-3')) return 'ethernet';
    return kind;
  }
  function wifiSecure(security) { return !!String(security || '').trim() && !/^(open|none|[-–—]+|无|开放)$/i.test(String(security).trim()); }
  function wifiInUse(value) { return value === true || ['*', 'yes', 'true'].includes(String(value || '').trim().toLowerCase()); }
  function savedWifiFor(ssid) { return knownWifiNetworks.find((item) => item.ssid === ssid && item.uuid); }
  function networkChangePending() { return !$('networkCheckpoint').hidden && !wifiAutoFinished; }
  function checkpointDeadline(data, fallback = null) {
    if (Number.isFinite(data?.expiresInSeconds) && data.expiresInSeconds >= 0) return Date.now() + data.expiresInSeconds * 1000;
    if (data?.expiresAt) {
      const absolute = new Date(data.expiresAt).getTime();
      if (Number.isFinite(absolute)) return absolute;
    }
    return fallback;
  }
  function renderWifiScan() {
    const list = $('wifiChoices');
    const selection = $('wifiSelection');
    const focused = selection.contains(document.activeElement) ? document.activeElement : null;
    const strongestBySSID = new Map();
    for (const item of wifiScanResults) {
      const previous = strongestBySSID.get(item.ssid);
      const strongest = !previous || Number(item.signal || 0) > Number(previous.signal || 0) ? item : previous;
      strongestBySSID.set(item.ssid, { ...strongest, inUse: wifiInUse(item.inUse) || wifiInUse(previous?.inUse) });
    }
    for (const [ssid, row] of wifiScanRows) {
      if (strongestBySSID.has(ssid)) continue;
      if (row.container.contains(selection)) $('manualWifiForm').after(selection);
      row.container.remove();
      wifiScanRows.delete(ssid);
    }
    let next = list.firstElementChild;
    for (const item of strongestBySSID.values()) {
      let row = wifiScanRows.get(item.ssid);
      if (!row) {
        const container = document.createElement('div');
        container.className = 'wifi-choice';
        const button = document.createElement('button');
        button.type = 'button';
        button.className = 'wifi-row';
        button.setAttribute('aria-controls', 'wifiSelection');
        const title = document.createElement('strong');
        title.textContent = item.ssid;
        const meta = document.createElement('span');
        button.append(title, meta);
        container.append(button);
        row = { container, button, meta };
        wifiScanRows.set(item.ssid, row);
      }
      const isSaved = !!savedWifiFor(item.ssid);
      row.meta.textContent = `${item.signal == null ? '信号未知' : `信号 ${item.signal}%`}${item.security ? ` · ${item.security}` : ' · 开放网络'}${isSaved ? ' · 已保存' : ''}${item.inUse ? ' · 当前连接' : ''}`;
      if (wifiSecure(item.security)) { const lock = document.createElement('span'); lock.className = 'wifi-lock'; lock.setAttribute('aria-label', '加密网络'); lock.innerHTML = '<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="#748195" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="10" width="14" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3M12 14v3"/></svg>'; row.meta.prepend(lock); }
      row.button.onclick = () => {
        $('manualWifiForm').hidden = true;
        selectWifi(item);
      };
      if (row.container !== next) list.insertBefore(row.container, next);
      next = row.container.nextElementSibling;
    }
    renderWifiSelection();
    if (focused && !selection.hidden && document.activeElement !== focused) focused.focus({ preventScroll: true });
  }
  function selectWifi(item) {
    if (!item || wifiSelection?.ssid !== item.ssid || !!wifiSelection?.manual !== !!item.manual) {
      $('wifiPassword').value = '';
      message('wifiConnectStatus', '');
    }
    wifiSelection = item;
    wifiUseSaved = !!(item && savedWifiFor(item.ssid));
    renderWifiSelection();
  }
  function renderWifiSelection() {
    const selection = $('wifiSelection');
    const row = wifiSelection && !wifiSelection.manual ? wifiScanRows.get(wifiSelection.ssid) : null;
    const visible = !!(wifiSelection && (row || wifiSelection.manual) && $('wifiNetDevice').value && caps.manage);
    selection.hidden = !visible;
    for (const entry of wifiScanRows.values()) entry.button.setAttribute('aria-expanded', String(visible && entry === row));
    const anchor = row?.button || $('manualWifiForm');
    if (anchor.nextElementSibling !== selection) anchor.after(selection);
    syncWifiCheckpointControls();
    if (!visible) return;
    $('wifiSelectionHeading').hidden = !!row;
    $('wifiSelectedName').textContent = wifiSelection.ssid;
    $('wifiSelectedMeta').textContent = `${wifiSelection.security || '开放网络'}${wifiSelection.signal == null ? '' : ` · 信号 ${wifiSelection.signal}%`}`;
    const secured = wifiSecure(wifiSelection.security);
    const saved = savedWifiFor(wifiSelection.ssid);
    $('wifiSavedNotice').hidden = !saved || !wifiUseSaved;
    $('wifiPasswordLabel').hidden = !secured || (!!saved && wifiUseSaved);
    $('wifiPassword').hidden = !secured || (!!saved && wifiUseSaved);
    if (!secured) $('wifiPassword').value = '';
    $('connectWifi').textContent = saved && wifiUseSaved ? '连接已保存网络' : wifiInUse(wifiSelection.inUse) ? '重新连接' : '连接此网络';
  }
  function updateIsBusy(state) {
    return ['queued','running','checking','downloading','installing','verifying','recovering','applying','rolling_back'].includes(state.status) || ['checking','downloading','verifying','installing','applying','health_check','rolling_back','recovering'].includes(state.phase);
  }
  function renderUpdateState(state) {
    updateState = state;
    const busy = updateRequestBusy || updateIsBusy(state);
    const available = state.available === true && !!state.availableVersion;
    const localNeedsRecheck = state.source === 'local' && available && !state.packageSha256;
    $('updateCurrent').textContent = state.currentVersion || '未提供';
    $('updateAvailable').textContent = available ? state.availableVersion : (state.status === 'idle' ? '尚未检查' : state.status === 'failed' ? '尚未确认' : busy ? '检查中…' : '暂无新版本');
    $('updateBadge').textContent = busy ? '处理中' : state.status === 'rolled_back' ? '已回滚' : state.status === 'failed' ? '检查或更新未完成' : available ? '发现新版本' : '应用更新';
    $('updateBadge').classList.toggle('update-badge-error', ['failed','rolled_back'].includes(state.status));
    $('updateNotes').textContent = state.notes || ''; $('updateNotes').hidden = !state.notes;
    const bytes = Number(state.totalBytes || state.packageSize || 0);
    $('updateSummary').textContent = [bytes ? `更新包 ${(bytes / 1048576).toFixed(1)} MiB` : '', state.requiresReboot ? '此更新需要重启设备' : '安装时重启相关应用服务'].filter(Boolean).join(' · ');
    $('updateSummary').hidden = !available && !busy;
    $('updateMessage').textContent = localNeedsRecheck ? '本地包校验信息已更新，请重新上传后确认安装。' : (state.message || '点击检查更新，获取管理端已发布的新版本。');
    $('updateProgress').hidden = !busy;
    if (busy && state.progress == null) $('updateProgress').removeAttribute('value');
    else $('updateProgress').value = Math.max(0, Math.min(100, Number(state.progress || 0)));
    $('checkUpdate').disabled = busy || !caps.manage;
    $('downloadUpdate').disabled = busy || !available || !!state.downloaded || !caps.manage;
    $('uploadUpdate').hidden = platform;
    $('uploadUpdate').disabled = busy || !caps.manage;
    $('updateFile').disabled = busy || !caps.manage;
    $('installUpdate').disabled = busy || !available || !state.downloaded || !caps.manage || localNeedsRecheck;
    $('cancelUpdate').hidden = !(state.status === 'downloading' || state.phase === 'downloading');
    $('cancelUpdate').disabled = updateRequestBusy || !caps.manage;
  }
  async function refreshUpdateState() {
    try { renderUpdateState(await request('updates', {signal: AbortSignal.timeout(8000)})); }
    catch (error) { $('updateMessage').textContent = error.message || '无法读取更新状态'; }
  }
  function syncUpdatePolling() {
    if (updateTimer) clearTimeout(updateTimer);
    updateTimer = null;
    if (activePage !== 'maintenance' || document.visibilityState !== 'visible') return;
    if (!updateRequestBusy) void refreshUpdateState();
    void refreshClock();
    updateTimer = setTimeout(syncUpdatePolling, 5000);
  }
  async function requestUpdateAction(action) {
    if (updateRequestBusy || !caps.manage) return;
    const version = updateState.availableVersion;
    if (['download','install'].includes(action) && (!updateState.available || !version)) return;
    updateRequestBusy = true; renderUpdateState(updateState);
    try {
      await request(`updates/${action}`, {method: 'POST', body: JSON.stringify({version: version || '', source: updateState.source || '', packageSha256: updateState.packageSha256 || ''}), signal: AbortSignal.timeout(12000)});
      await refreshUpdateState();
    } catch (error) { $('updateMessage').textContent = error.message || '更新请求失败'; }
    finally { updateRequestBusy = false; renderUpdateState({...updateState, message: $('updateMessage').textContent}); }
  }
  $('checkUpdate').addEventListener('click', () => requestUpdateAction('check'));
  $('downloadUpdate').addEventListener('click', () => requestUpdateAction('download'));
  $('uploadUpdate').addEventListener('click', () => {
    if (!$('uploadUpdate').disabled) $('updateFile').click();
  });
  $('updateFile').addEventListener('change', async (event) => {
    const input = event.currentTarget;
    const file = input.files?.[0];
    if (!file) return;
    input.value = '';
    if (file.size > 256 * 1024 * 1024) {
      $('updateMessage').textContent = '本地更新包不能超过 256 MiB。';
      return;
    }
    if (!file.name.toLowerCase().endsWith('.tar.gz')) {
      $('updateMessage').textContent = '请选择 .tar.gz 格式的本地更新包。';
      return;
    }
    if (updateRequestBusy || !caps.manage) return;
    updateRequestBusy = true;
    renderUpdateState({...updateState, message: '正在上传本地签名更新包…'});
    try {
      await request('updates/upload', {
        method: 'POST', body: file,
        headers: {'Content-Type': 'application/gzip'},
        signal: AbortSignal.timeout(180000),
      });
      $('updateMessage').textContent = '本地更新包已上传，正在后台校验。';
      await refreshUpdateState();
    } catch (error) {
      $('updateMessage').textContent = error.message || '本地更新包上传失败';
    } finally {
      updateRequestBusy = false;
      input.value = '';
      renderUpdateState({...updateState, message: $('updateMessage').textContent});
    }
  });
  $('cancelUpdate').addEventListener('click', () => requestUpdateAction('cancel'));
  $('installUpdate').addEventListener('click', () => {
    if ($('installUpdate').disabled) return;
    pendingInstallVersion = updateState.availableVersion;
    pendingInstallSource = updateState.source || '';
    pendingInstallPackageSHA256 = updateState.packageSha256 || '';
    $('installUpdateDescription').textContent = `将从 ${updateState.currentVersion || '当前版本'} 更新至 ${updateState.availableVersion}。${updateState.requiresReboot ? '此更新需要重启设备。' : ''}`;
    $('installUpdateDialog').showModal();
  });
  $('dismissInstallUpdate').addEventListener('click', () => $('installUpdateDialog').close());
  $('confirmInstallUpdate').addEventListener('click', () => { $('installUpdateDialog').close(); if (pendingInstallVersion !== updateState.availableVersion || pendingInstallSource !== (updateState.source || '') || pendingInstallPackageSHA256 !== (updateState.packageSha256 || '')) { $('updateMessage').textContent = '可用版本或升级包已变化，请重新确认安装。'; return; } void requestUpdateAction('install'); });

  async function loadKnownWifi() {
    if (knownWifiBusy || knownWifiLoading || !(caps.manage || caps.read)) return;
    const device = $('wifiNetDevice').value;
    knownWifiLoading = true;
    try {
      const query = device ? '?device=' + encodeURIComponent(device) : '';
      const result = await request('network/known-wifi' + query, { signal: AbortSignal.timeout(10000) });
      if (!knownWifiBusy && device === $('wifiNetDevice').value) renderKnownWifi(Array.isArray(result.networks) ? result.networks : [], result.ipDraft);
    } catch (error) { message('knownWifiStatus', error.message || '读取已保存网络失败。', true); }
    finally {
      knownWifiLoading = false;
      if (device !== $('wifiNetDevice').value) void loadKnownWifi();
    }
  }
  function renderWifiConnection() {
    const device = networkDevices.find((dev) => networkDeviceType(dev) === 'wifi');
    const active = knownWifiNetworks.find((item) => item.active);
    const connected = device?.state?.startsWith('connected') && device.wifiMode !== 'ap';
    $('currentWifiStatus').textContent = !device ? '未检测到无线网卡' : connected ? `已连接 · ${active?.ssid || device.connection || 'Wi-Fi'}${device.ipv4 ? ' · ' + device.ipv4 : ''}` : '尚未连接 Wi-Fi';
    $('openKnownWifi').textContent = `已保存网络${knownWifiNetworks.length ? '（' + knownWifiNetworks.length + '）' : ''}`;
  }
  function renderKnownWifi(networks, ipDraft) {
    knownWifiNetworks = networks;
    const select = $('wifiProfile');
    const prior = select.value;
    const nextDraft = ipDraft || null;
    if (prior === 'draft' && JSON.stringify(wifiIPDraft) !== JSON.stringify(nextDraft)) delete select.dataset.loaded;
    wifiIPDraft = nextDraft;
    select.replaceChildren(...networks.map(item => new Option(item.ssid + (item.active ? '（当前连接）' : ''), item.uuid)));
    if (!networks.length || wifiIPDraft) select.add(new Option('下次连接的新 Wi-Fi', 'draft'));
    $('wifiProfileLabel').hidden = select.hidden = !networks.length;
    select.value = Array.from(select.options).some(option => option.value === prior) ? prior : networks.find(item => item.active)?.uuid || networks[0]?.uuid || 'draft';
    populateNetworkConfig('wifi');
    renderWifiConnection();
    renderWifiScan();
    const list = $('knownWifiList'); list.replaceChildren();
    if (!networks.length) { list.textContent = '还没有保存的 Wi-Fi 网络。'; return; }
    for (const item of networks) {
      const row = document.createElement('div'); row.className = 'wifi-row known-wifi-row';
      const details = document.createElement('div'); details.className = 'wifi-row-details';
      const name = document.createElement('strong'); name.textContent = item.ssid || '未命名网络';
      const meta = document.createElement('span'); meta.textContent = [item.active ? '已连接' : '已保存', item.autoconnect ? '自动连接' : '手动连接'].join(' · ');
      details.append(name, meta);
      const actions = document.createElement('div'); actions.className = 'wifi-row-actions';
      const connect = document.createElement('button'); connect.type = 'button'; connect.className = 'secondary'; connect.textContent = item.active ? '已连接' : '连接'; connect.disabled = !!item.active || !caps.manage || networkChangePending(); connect.dataset.fixedDisabled = String(!!item.active || !caps.manage);
      connect.addEventListener('click', () => connectKnownWifi(item));
      const forget = document.createElement('button'); forget.type = 'button'; forget.className = 'secondary danger-button'; forget.textContent = '忘记'; forget.disabled = !caps.manage || networkChangePending(); forget.dataset.fixedDisabled = String(!caps.manage);
      forget.addEventListener('click', () => forgetKnownWifi(item));
      actions.append(connect, forget); row.append(details, actions); list.append(row);
    }
  }
  async function connectKnownWifi(item) {
    if (networkChangePending()) { message('knownWifiStatus', '请先确认或恢复上方待确认的网络更改。', true); return; }
    if (knownWifiBusy || !item.uuid) return;
    knownWifiBusy = true; syncWifiCheckpointControls();
    try {
      const result = await request('network/known-wifi', { method: 'POST', body: JSON.stringify({ action: 'connect', uuid: item.uuid }), signal: AbortSignal.timeout(15000) });
      $('knownWifiDialog').close();
      beginWifiAutoProgress(result, item.ssid);
      message('knownWifiStatus', `正在连接“${item.ssid}”，成功后会自动保存，无需确认。`);
    } catch (error) {
      const target = $('knownWifiDialog').open ? 'knownWifiStatus' : 'wifiConnectStatus';
      message(target, error.message || '连接已保存网络失败。', true);
    }
    finally { knownWifiBusy = false; syncWifiCheckpointControls(); loadKnownWifi(); }
  }
  async function forgetKnownWifi(item) {
    if (networkChangePending()) { message('knownWifiStatus', '请先确认或恢复上方待确认的网络更改。', true); return; }
    const warning = item.active ? `Wi-Fi“${item.ssid}”当前正在连接，忘记后会立即断开终端网络。仍要忘记吗？` : `忘记 Wi-Fi“${item.ssid}”？终端将不再自动连接此网络。`;
    if (knownWifiBusy || !item.uuid || !await confirmNetworkForget(warning)) return;
    if (knownWifiBusy || networkChangePending()) return;
    knownWifiBusy = true; setKnownWifiButtons(true);
    let forgotten = false;
    try {
      await request('network/known-wifi', { method: 'POST', body: JSON.stringify({ action: 'forget', uuid: item.uuid }), signal: AbortSignal.timeout(15000) });
      forgotten = true; message('knownWifiStatus', `已忘记“${item.ssid}”。`);
    } catch (error) { message('knownWifiStatus', error.message || '忘记网络失败。', true); }
    finally { knownWifiBusy = false; setKnownWifiButtons(false); if (forgotten) loadKnownWifi(); }
  }
  function setKnownWifiButtons(busy) { $('knownWifiList').querySelectorAll('button').forEach((button) => { button.disabled = busy || networkChangePending() || button.dataset.fixedDisabled === 'true'; }); }
  function syncWifiCheckpointControls() {
    const pending = networkChangePending();
    $('connectWifi').disabled = pending || !caps.manage || !$('wifiNetDevice').value || !wifiSelection || wifiConnectBusy || knownWifiBusy;
    $('wifiApplyNetwork').disabled = pending || !caps.manage || !$('wifiNetDevice').value || !$('wifiProfile').value || $('wifiApplyNetwork').dataset.saving === 'true';
    $('applyNetwork').disabled = pending || !caps.manage || !$('netDevice').value;
    setKnownWifiButtons(knownWifiBusy);
  }
  function networkField(type, id) { return $(type === 'wifi' ? 'wifi' + id[0].toUpperCase() + id.slice(1) : id); }
  function populateNetworkConfig(type) {
    const select = type === 'wifi' ? $('wifiProfile') : networkField(type, 'netDevice');
    const fields = ['netAddress', 'netPrefix', 'netGateway', 'netDns', 'netMode'];
    const editingDraft = type === 'wifi' && select.value === 'draft';
    if (type === 'wifi') {
      $('wifiIPHelp').textContent = editingDraft ? '可先保存地址参数，下次连接新的 Wi-Fi 时应用。' : '修改当前连接时需要确认。其他网络的配置在下次连接时生效。';
    }
    if (select.dataset.loaded === select.value) return;
    if (select.dataset.loaded && select.dataset.loaded !== 'draft') networkDrafts.set(type + ':' + select.dataset.loaded, Object.fromEntries(fields.map((id) => [id, networkField(type, id).value])));
    select.dataset.loaded = select.value;
    let dev = type === 'wifi' ? knownWifiNetworks.find(item => item.uuid === select.value) || {} : networkDevices.find(item => item.device === select.value);
    if (editingDraft && wifiIPDraft) {
      dev = { ipv4Method: 'manual', configuredIPv4: `${wifiIPDraft.address}/${wifiIPDraft.prefix}`, configuredGateway: wifiIPDraft.gateway, configuredDNS: wifiIPDraft.dns };
    }
    if (!dev) return;
    const draft = networkDrafts.get(type + ':' + select.value);
    const [ip, prefix] = String(dev.configuredIPv4 || dev.ipv4 || '').split(',', 1)[0].trim().split('/', 2);
    const dns = dev.configuredDNS || dev.dns || '';
    const values = draft || { netAddress: ip, netPrefix: /^\d+$/.test(prefix || '') ? prefix : '24', netGateway: dev.configuredGateway || dev.gateway || '', netDns: Array.isArray(dns) ? dns.join(', ') : String(dns).replace(/\n/g, ', '), netMode: dev.ipv4Method === 'manual' ? 'static' : 'dhcp' };
    for (const id of fields) networkField(type, id).value = values[id];
    syncNetworkFields(type);
  }
  function syncNetworkFields(type) {
    networkField(type, 'netMode').syncChoice?.();
    const fields = networkField(type, 'staticFields');
    const isStatic = networkField(type, 'netMode').value === 'static';
    fields.hidden = !isStatic;
    for (const input of fields.querySelectorAll('input')) input.disabled = !isStatic;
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
    wifiAutoFinished = false;
    $('networkCheckpoint').classList.remove('is-auto', 'is-auto-failed');
    $('networkCheckpoint').hidden = false;
    $('checkpointKicker').textContent = '需要确认的网络更改';
    $('checkpointTitle').textContent = '网络更改正在应用，请确认连接';
    $('checkpointMessage').hidden = false;
    $('checkpointMessage').textContent = '网络更改正在应用。终端可能断开并使用新的 IP 地址；请连接回同一网络，在新的终端地址打开此页面，再点击“连接正常，确认保存”。如果无法确认，系统会在倒计时结束后自动恢复原设置。';
    $('checkpointManualActions').hidden = false;
    $('confirmNetwork').hidden = false; $('restoreNetwork').hidden = false;
    const tick = () => {
      const remaining = Math.max(0, Math.ceil((data.expiresAt - Date.now()) / 1000));
      $('checkpointClock').textContent = remaining ? `剩余 ${remaining} 秒` : '确认时间已到，请等待系统恢复';
      if (!remaining) { clearInterval(checkpointTimer); localStorage.removeItem(checkpointKey); $('networkCheckpoint').hidden = true; syncWifiCheckpointControls(); message('networkStatus', '网络确认期限已到，系统正在自动恢复此前配置。', true); }
    };
    clearInterval(checkpointTimer); tick(); checkpointTimer = setInterval(tick, 1000); syncWifiCheckpointControls();
  }
  function beginNetworkConfirmation(result, profile, address = '') {
    const expiresAt = checkpointDeadline(result);
    if (!result.token || !expiresAt) throw new Error('服务器没有返回网络确认信息，请刷新查看当前状态。');
    const saved = { token: result.token, expiresAt, profile, address };
    localStorage.setItem(checkpointKey, JSON.stringify(saved));
    showCheckpoint(saved);
    $('networkCheckpoint').scrollIntoView({ behavior: 'smooth', block: 'start' });
  }
  async function restoreNetworkCheckpoint() {
    try {
      let saved = JSON.parse(localStorage.getItem(checkpointKey) || 'null');
      const query = saved?.token ? `?token=${encodeURIComponent(saved.token)}` : '';
      const state = await request(`network/confirm${query}`, { signal: AbortSignal.timeout(6000) });
      const savedAuto = saved?.mode === 'auto' && saved.token;
      const discoverPendingAuto = state.confirmationRequired === false && state.pending && state.token;
      if ((savedAuto || discoverPendingAuto) && (saved?.token || state.token)) {
        saved = { ...(saved || {}), token: state.token || saved?.token, mode: 'auto', ssid: state.ssid || saved?.ssid || '', expiresAt: checkpointDeadline(state, saved?.expiresAt || Date.now() + 90000) };
        localStorage.setItem(checkpointKey, JSON.stringify(saved)); activatePage('network');
        if (['connected', 'failed', 'expired'].includes(state.result)) finishWifiAuto(saved, state.result, state);
        else if (state.pending === false) finishWifiAuto(saved, 'unknown', state);
        else { showWifiAutoProgress(saved); pollWifiAuto(saved); }
        return;
      }
      if (state.pending && (saved?.token || state.token)) {
        saved = { ...(saved || {}), token: state.token || saved?.token, expiresAt: checkpointDeadline(state, saved?.expiresAt), address: state.address || saved?.address || '' };
        localStorage.setItem(checkpointKey, JSON.stringify(saved)); showCheckpoint(saved); activatePage('network');
      } else if (saved?.token) localStorage.removeItem(checkpointKey);
    } catch (_) { /* Keep the saved token for an explicit retry after reconnect. */ }
  }
  function showWifiAutoProgress(saved) {
    clearInterval(checkpointTimer); clearTimeout(wifiAutoPollTimer); wifiAutoFinished = false;
    $('networkCheckpoint').classList.add('is-auto'); $('networkCheckpoint').hidden = false;
    $('checkpointKicker').textContent = 'Wi-Fi 自动连接'; $('checkpointTitle').textContent = '正在连接 Wi-Fi';
    $('checkpointMessage').hidden = false;
    $('checkpointClock').textContent = '';
    $('checkpointMessage').textContent = `正在连接“${saved.ssid || 'Wi-Fi 网络'}”，成功后会自动保存，无需确认。关闭页面不会中断后台连接；如果终端地址改变，请通过新地址重新打开页面查看结果。`;
    $('checkpointManualActions').hidden = true; $('confirmNetwork').hidden = true; $('restoreNetwork').hidden = true; syncWifiCheckpointControls();
  }
  function finishWifiAuto(saved, result, state = {}) {
    clearTimeout(wifiAutoPollTimer); wifiAutoPollGeneration += 1; wifiAutoFinished = true;
    localStorage.removeItem(checkpointKey); clearInterval(checkpointTimer);
    $('networkCheckpoint').classList.add('is-auto'); $('networkCheckpoint').classList.toggle('is-auto-failed', result !== 'connected'); $('networkCheckpoint').hidden = false;
    $('checkpointKicker').textContent = 'Wi-Fi 自动连接结果'; $('checkpointTitle').textContent = result === 'connected' ? 'Wi-Fi 已连接' : result === 'unknown' ? '无法获取连接结果' : result === 'expired' ? 'Wi-Fi 连接已超时' : 'Wi-Fi 连接失败';
    $('checkpointManualActions').hidden = true; $('checkpointClock').textContent = '';
    $('confirmNetwork').hidden = true; $('restoreNetwork').hidden = true;
    $('checkpointMessage').hidden = false;
    if (result === 'connected') $('checkpointMessage').textContent = `已连接并保存“${saved.ssid || state.ssid || 'Wi-Fi 网络'}”。`;
    else if (result === 'unknown') $('checkpointMessage').textContent = '无法获取结果，请查看当前网络状态。关闭页面不会中断后台连接操作。';
    else $('checkpointMessage').textContent = 'Wi-Fi 连接失败，系统正在恢复原有网络；如果没有可用 Wi-Fi，维护热点会自动恢复。请稍后重新连接终端。';
    message('networkStatus', $('checkpointMessage').textContent, result !== 'connected');
    syncWifiCheckpointControls();
    refreshNetwork();
  }
  function pollWifiAuto(saved) {
    const generation = ++wifiAutoPollGeneration;
    const check = async () => {
      if (generation !== wifiAutoPollGeneration || wifiAutoFinished) return;
      try {
        const state = await request(`network/confirm?token=${encodeURIComponent(saved.token)}`, { signal: AbortSignal.timeout(7000) });
        if (generation !== wifiAutoPollGeneration || wifiAutoFinished) return;
        if (['connected', 'failed', 'expired'].includes(state.result)) { finishWifiAuto({ ...saved, ssid: state.ssid || saved.ssid }, state.result, state); return; }
        if (state.pending === false) { finishWifiAuto(saved, 'unknown', state); return; }
        if (state.ssid && !saved.ssid) saved.ssid = state.ssid;
        localStorage.setItem(checkpointKey, JSON.stringify({ ...saved, expiresAt: checkpointDeadline(state, saved.expiresAt) }));
        $('checkpointMessage').textContent = `正在连接“${saved.ssid || 'Wi-Fi 网络'}”，成功后会自动保存，无需确认。页面关闭不会中断后台连接；终端地址改变后可从新地址查看结果。`;
      } catch (_) {
        $('checkpointMessage').textContent = `正在等待“${saved.ssid || 'Wi-Fi 网络'}”连接结果。页面关闭不会中断后台连接；终端恢复后可再次打开页面查看结果。`;
      }
      if (saved.expiresAt && Date.now() > saved.expiresAt + 15000) { finishWifiAuto(saved, 'unknown'); return; }
      if (generation === wifiAutoPollGeneration && !wifiAutoFinished) wifiAutoPollTimer = setTimeout(check, 2000);
    };
    wifiAutoPollTimer = setTimeout(check, 0);
  }
  async function checkpointAction(confirmed) {
    const buttons = [$('confirmNetwork'), $('restoreNetwork')]; if (buttons.some((b) => b.disabled)) return;
    let saved; try { saved = JSON.parse(localStorage.getItem(checkpointKey) || 'null'); } catch (_) { saved = null; }
    if (!saved?.token) { message('networkStatus', '没有找到待确认的网络更改。', true); return; }
    setBusy(buttons, true);
    try {
      await request('network/confirm', { method: 'POST', body: JSON.stringify({ token: saved.token, confirmed }), signal: AbortSignal.timeout(10000) });
      localStorage.removeItem(checkpointKey); clearInterval(checkpointTimer); $('networkCheckpoint').hidden = true;
      if (confirmed && saved.profile && $('wifiProfile').value === saved.profile) {
        networkDrafts.delete('wifi:' + saved.profile);
        delete $('wifiProfile').dataset.loaded;
        $('wifiProfile').selectedIndex = -1;
      }
      syncWifiCheckpointControls(); message('networkStatus', confirmed ? '网络配置已确认保存。' : '已请求恢复原网络配置。'); refreshNetwork();
    } catch (error) { message('networkStatus', error.message || '操作失败，请重试。', true); }
    finally { setBusy(buttons, false); }
  }
  function beginWifiAutoProgress(result, ssid) {
    if (!result?.token) throw new Error('连接请求已提交，但服务器没有返回连接状态凭据。连接仍可能在后台处理，请检查当前网络状态。');
    const saved = { token: result.token, mode: 'auto', ssid, expiresAt: checkpointDeadline(result, Date.now() + 90000) };
    localStorage.setItem(checkpointKey, JSON.stringify(saved)); showWifiAutoProgress(saved); activatePage('network');
    $('networkCheckpoint').scrollIntoView({ behavior: 'smooth', block: 'start' });
    if (['connected', 'failed', 'expired'].includes(result.result)) finishWifiAuto(saved, result.result, result);
    else pollWifiAuto(saved);
  }
  $('confirmNetwork').addEventListener('click', () => checkpointAction(true));
  $('restoreNetwork').addEventListener('click', () => checkpointAction(false));
  $('refreshNetwork').addEventListener('click', refreshNetwork);
  $('wifiProfile').addEventListener('change', () => populateNetworkConfig('wifi'));
  for (const type of ['ethernet', 'wifi']) {
    networkField(type, 'netDevice').addEventListener('change', () => populateNetworkConfig(type));
    networkField(type, 'netMode').addEventListener('change', () => syncNetworkFields(type));
    syncNetworkFields(type);
    networkField(type, 'applyNetwork').addEventListener('click', async () => {
      const button = networkField(type, 'applyNetwork'); if (button.disabled || !caps.manage || !networkField(type, 'netDevice').value) return; button.disabled = true;
      if (type === 'wifi') button.dataset.saving = 'true';
      try {
        const dns = networkField(type, 'netDns').value.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);
        const body = { type, device: networkField(type, 'netDevice').value, mode: networkField(type, 'netMode').value, address: networkField(type, 'netAddress').value.trim(), prefix: networkPrefix(networkField(type, 'netPrefix').value.trim()), gateway: networkField(type, 'netGateway').value.trim(), dns };
        if (type === 'wifi') {
          if ($('wifiProfile').value === 'draft') body.saveOnly = true;
          else body.profile = $('wifiProfile').value;
        }
        const result = await request('network/apply', { method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(15000) });
        if (result.saved) {
          const status = body.saveOnly ? '无线 IP 参数已保存，下次连接新的 Wi-Fi 时应用。' : type === 'wifi' ? 'Wi-Fi 配置已保存，下次连接该网络时生效。' : '有线配置已保存，插上网线后生效。';
          message(type + 'ApplyStatus', status);
          if (body.saveOnly) void loadKnownWifi();
          return;
        }
        beginNetworkConfirmation(result, body.profile, body.mode === 'static' ? body.address : '');
        message(type + 'ApplyStatus', '网络更改已提交，请在重新连通后确认。');
      } catch (error) { message(type + 'ApplyStatus', error.message || '应用网络配置失败。', true); }
      finally { delete button.dataset.saving; syncWifiCheckpointControls(); }
    });
  }
  $('connectWifi').addEventListener('click', async () => {
    const button = $('connectWifi');
    if (networkChangePending()) { message('wifiConnectStatus', '请先确认或恢复上方待确认的网络更改。', true); return; }
    if (button.disabled || !caps.manage || !wifiSelection) return;
    const choice = wifiSelection;
    const saved = savedWifiFor(choice.ssid);
    if (saved && wifiUseSaved) { connectKnownWifi(saved); return; }
    wifiConnectBusy = true;
    syncWifiCheckpointControls();
    try {
      const device = $('wifiNetDevice').value;
      const body = { type: 'wifi', device, mode: 'dhcp', prefix: 24, dns: [], ssid: choice.ssid, password: wifiSecure(choice.security) ? $('wifiPassword').value : '', autoConfirm: true, hidden: !!choice.manual };
      const result = await request('network/apply', { method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(15000) });
      const stillSelected = wifiSelection === choice;
      if (stillSelected) $('wifiPassword').value = '';
      if (result.confirmationRequired) {
        beginNetworkConfirmation(result);
        if (stillSelected) message('wifiConnectStatus', '正在使用预存的静态地址连接，连通后请确认。');
      } else {
        beginWifiAutoProgress(result, choice.ssid);
        if (stillSelected) message('wifiConnectStatus', '正在连接；成功后自动保存，无需确认。');
      }
    } catch (error) { message(wifiSelection === choice ? 'wifiConnectStatus' : 'wifiStatus', error.message || '连接失败。', true); }
    finally { wifiConnectBusy = false; syncWifiCheckpointControls(); }
  });
  $('scanWifi').addEventListener('click', async () => {
    const button = $('scanWifi'); button.disabled = true;
    try {
      const device = $('wifiNetDevice').value;
      const result = await request(`network/wifi${device ? '?device=' + encodeURIComponent(device) : ''}`, { signal: AbortSignal.timeout(25000) }); wifiScanResults = (result.networks || []).filter((item) => item.ssid);
      if (wifiSelection && !wifiSelection.manual && !wifiScanResults.some((item) => item.ssid === wifiSelection.ssid)) selectWifi(null);
      renderWifiScan();
      const count = wifiScanRows.size;
      message('wifiStatus', count ? `发现 ${count} 个网络。选择一个网络后再连接。` : '没有发现 Wi-Fi 网络，请重试或确认终端附近有可用网络。');
    } catch (error) { message('wifiStatus', error.message || '扫描失败。', true); }
    finally { button.disabled = false; }
  });
  $('showManualWifi').addEventListener('click', () => { $('manualWifiForm').hidden = false; $('manualWifiSSID').focus(); });
  $('cancelManualWifi').addEventListener('click', () => { $('manualWifiForm').hidden = true; });
  $('useManualWifi').addEventListener('click', () => {
    const name = $('manualWifiSSID');
    if (!name.reportValidity()) return;
    $('manualWifiForm').hidden = true;
    selectWifi({ ssid: name.value, security: $('manualWifiSecurity').value === 'open' ? 'open' : 'WPA2', signal: null, inUse: false, manual: true });
  });
  $('openKnownWifi').addEventListener('click', () => { $('knownWifiDialog').showModal(); loadKnownWifi(); });
  $('closeKnownWifi').addEventListener('click', () => $('knownWifiDialog').close());
  $('knownWifiDialog').addEventListener('click', (event) => {
    const box = event.currentTarget.getBoundingClientRect();
    if (event.target === event.currentTarget && (event.clientX < box.left || event.clientX > box.right || event.clientY < box.top || event.clientY > box.bottom)) event.currentTarget.close();
  });
  $('refreshKnownWifi').addEventListener('click', loadKnownWifi);
  async function hotspotAction(action) {
    const buttons = [$('startHotspot'), $('stopHotspot'), $('revealHotspot')]; if (hotspotBusy) return;
    if (networkChangePending() && action !== 'credentials') { message('hotspotMessage', 'Wi-Fi 正在切换或等待网络确认，请稍后再操作热点。', true); return; }
    hotspotBusy = true;
    hotspotGeneration += 1;
    $('hotspotCredentials').textContent = ''; $('hotspotCredentials').hidden = true;
    setBusy(buttons, true);
    try {
      const timeout = action === 'start' ? 60000 : 15000;
      const result = await request('network/hotspot', { method: 'POST', body: JSON.stringify({ action, interface: $('hotspotInterface').value }), signal: AbortSignal.timeout(timeout) });
      if (action === 'credentials' && result.active) { $('hotspotCredentials').textContent = `网络：${result.ssid || '未提供'}　密码：${result.password || '未提供'}`; $('hotspotCredentials').hidden = false; }
      else $('hotspotCredentials').hidden = true;
      message('hotspotMessage', action === 'start' ? '热点已开启。' : action === 'stop' ? '热点已关闭。' : '凭据仅在本次操作后显示。');
    } catch (error) { message('hotspotMessage', error.message || '热点操作失败。', true); }
    finally { hotspotBusy = false; setBusy(buttons, false); await refreshHotspot(); }
  }
  async function refreshHotspot() {
    if (hotspotBusy) return;
    const generation = ++hotspotGeneration;
    try { const state = await request('network/hotspot', { signal: AbortSignal.timeout(8000) });
      if (generation !== hotspotGeneration || hotspotBusy) return; const node = $('hotspotStatus'); node.textContent = state.supported ? `${state.active ? '已开启' : '已关闭'}${state.interface ? ` · ${state.interface}` : ''}${state.ssid ? ` · ${state.ssid}` : ''}` : '此设备不支持维护热点。请连接以太网，或使用现有 Wi-Fi 接入设备。'; const select = $('hotspotInterface'); const prior = select.value; select.replaceChildren(); const available = (state.interfaces || []).filter((i) => i.ap); for (const iface of available) { const option = document.createElement('option'); option.value = iface.name; option.textContent = iface.name; select.append(option); } if ([...select.options].some((o) => o.value === prior)) select.value = prior; else if (state.interface) select.value = state.interface; for (const id of ['startHotspot','stopHotspot','revealHotspot']) $(id).disabled = !state.supported || !caps.manage || hotspotBusy || (networkChangePending() && id !== 'revealHotspot'); $('startHotspot').disabled ||= !!state.active || !available.length; $('stopHotspot').disabled ||= !state.active; $('revealHotspot').disabled ||= !state.active || !available.length; if (!state.active) { $('hotspotCredentials').textContent = ''; $('hotspotCredentials').hidden = true; } }
    catch (error) { if (generation === hotspotGeneration && !hotspotBusy) $('hotspotStatus').textContent = error.message || '无法读取热点状态。'; }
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
      const client = new RFB($('desktopMount'), ws.href, { nativeCursor: true });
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
    const keys = { Return: [0xff0d, 'Enter'], Escape: [0xff1b, 'Escape'], Tab: [0xff09, 'Tab'], BackSpace: [0xff08, 'Backspace'], F5: [0xffc2, 'F5'], Up: [0xff52, 'ArrowUp'], Down: [0xff54, 'ArrowDown'] };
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
  function focusRemoteOnHover(event) {
    if (event.pointerType !== 'mouse' || !remotePageVisible() || document.activeElement === remotePasteInput) return;
    if (realtimeActive()) {
      const canvas = $('desktopMount').querySelector('canvas');
      if (canvas && document.activeElement !== canvas) rfb.focus({ preventScroll: true });
    } else if (document.activeElement !== remoteFrame) {
      remoteFrame.focus({ preventScroll: true });
    }
  }
  remoteFrame.addEventListener('pointerenter', focusRemoteOnHover);
  remoteFrame.addEventListener('pointermove', focusRemoteOnHover);
  remoteFrame.addEventListener('pointerleave', (event) => {
    if (event.pointerType !== 'mouse') return;
    if (rfb) rfb.blur();
    releaseScreenshotInput();
    const focused = document.activeElement;
    if (remoteFrame.contains(focused) && focused !== remotePasteInput) focused.blur();
  });


  const remotePasteInput = document.createElement('textarea');
  remotePasteInput.className = 'remote-paste-input';
  remotePasteInput.tabIndex = -1;
  remotePasteInput.setAttribute('aria-label', '粘贴文字到远端');
  remoteFrame.append(remotePasteInput);
  let remotePasteFocus = null;
  remoteFrame.addEventListener('keydown', (event) => {
    if (!remotePageVisible() || event.isComposing) return;
    if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.code === 'KeyV') {
      event.stopImmediatePropagation();
      remotePasteFocus = document.activeElement;
      remotePasteInput.value = '';
      remotePasteInput.focus({ preventScroll: true });
    }
  }, true);
  remotePasteInput.addEventListener('paste', async (event) => {
    event.preventDefault();
    event.stopPropagation();
    const text = event.clipboardData?.getData('text/plain') || '';
    const target = remotePasteFocus;
    remotePasteFocus = null;
    remotePasteInput.value = '';
    if (target?.isConnected) target.focus({ preventScroll: true });
    else remoteFrame.focus({ preventScroll: true });
    if (!text) { message('remoteStatus', '剪贴板中没有可粘贴的文字。', true); return; }
    if (new TextEncoder().encode(text).length > 4096) {
      message('remoteStatus', '粘贴内容超过 4096 字节，请分段粘贴。', true); return;
    }
    try {
      await request('input', {
        method: 'POST', headers: { 'Idempotency-Key': newIdempotencyKey() },
        body: JSON.stringify({ text }),
      });
      message('remoteStatus', '剪贴板文字已粘贴到远端。');
      refreshAfterRemoteAction();
    } catch (error) { message('remoteStatus', error.message, true); }
  });

  const remoteViewCard = $('remoteViewCard');
  const remoteToolbar = remoteViewCard.querySelector('.card-heading');
  const toolbarHandle = $('dragRemoteToolbar');
  let toolbarDrag = null;
  toolbarHandle.addEventListener('pointerdown', (event) => {
    if (document.fullscreenElement !== remoteViewCard || event.button !== 0) return;
    event.preventDefault();
    const bounds = remoteToolbar.getBoundingClientRect();
    toolbarDrag = { id: event.pointerId, x: event.clientX - bounds.left, y: event.clientY - bounds.top };
    toolbarHandle.setPointerCapture(event.pointerId);
  });
  toolbarHandle.addEventListener('pointermove', (event) => {
    if (!toolbarDrag || toolbarDrag.id !== event.pointerId) return;
    const bounds = remoteViewCard.getBoundingClientRect();
    const left = Math.max(0, Math.min(bounds.width - remoteToolbar.offsetWidth, event.clientX - bounds.left - toolbarDrag.x));
    const top = Math.max(0, Math.min(bounds.height - remoteToolbar.offsetHeight, event.clientY - bounds.top - toolbarDrag.y));
    Object.assign(remoteToolbar.style, { left: left + 'px', top: top + 'px', right: 'auto' });
  });
  for (const eventName of ['pointerup', 'pointercancel', 'lostpointercapture']) {
    toolbarHandle.addEventListener(eventName, () => { toolbarDrag = null; });
  }
  document.addEventListener('fullscreenchange', () => {
    toolbarDrag = null;
    remoteToolbar.style.removeProperty('left');
    remoteToolbar.style.removeProperty('top');
    remoteToolbar.style.removeProperty('right');
  });

  $('expandRemote').addEventListener('click', () => {
    const expanded = $('page-remote').classList.toggle('remote-expanded');
    $('expandRemote').textContent = expanded ? '恢复大小' : '放大';
    $('expandRemote').setAttribute('aria-pressed', String(expanded));
    remoteViewCard.scrollIntoView({ block: 'start' });
    window.dispatchEvent(new Event('resize'));
  });
  $('fullscreenRemote').hidden = !remoteViewCard.requestFullscreen;
  $('fullscreenRemote').addEventListener('click', async () => {
    try {
      if (document.fullscreenElement === remoteViewCard) await document.exitFullscreen();
      else await remoteViewCard.requestFullscreen();
    } catch (error) {
      message('remoteStatus', '无法进入全屏，请使用放大按钮。', true);
    }
  });
  document.addEventListener('fullscreenchange', () => {
    $('fullscreenRemote').textContent = document.fullscreenElement === remoteViewCard ? '退出全屏' : '全屏';
    window.dispatchEvent(new Event('resize'));
  });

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
  document.addEventListener('visibilitychange', () => { syncAgentStatusPolling(true); syncNetworkPolling(true); syncUpdatePolling(); syncRemoteDisplay(remotePageVisible()); });

  load();
})();
