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
  let updateReadGeneration = 0;
  let updateReadPending = null;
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
  let networkRefreshQueued = false;
  let networkConfigAvailable = true;
  let networkAddressRead = false;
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
  let hotspotReadPending = null;
  let kioskAddressGeneration = 0;
  let wifiScanResults = [];
  let wifiScanOnEntry = false;
  let wifiScanning = false;
  const wifiScanRows = new Map();
  let wifiSelection = null;
  let wifiUseSaved = false;
  let wifiConnectBusy = false;
  let knownWifiNetworks = [];
  const knownWifiRows = new Map();
  let knownWifiBusy = false;
  let knownWifiLoading = false;
  let knownWifiLoaded = false;
  let wifiIPDraft = null;
  let screenshotController = null;
  const networkDrafts = new Map();
  const networkForms = { ethernet: {}, wifi: {} };
  const networkFormFields = ['netAddress', 'netPrefix', 'netGateway', 'netDns', 'netMode'];
  let screenshotTimer = null;
  let screenshotUrl = null;
  let lastScreenshotAt = 0;
  let remoteBusy = false;
  const pointerSession = newIdempotencyKey();
  const remoteQueue = [];
  let remoteInputSocket = null;
  let remoteInputReady = false;
  let remoteInputHeartbeat = null;
  let remoteInputSequence = 0;
  const remoteInputPending = new Map();
  const remoteKeysHeld = new Map();
  let remoteInputChanged = false;
  let screenshotInputIssue = '';
  let screenshotInputRetry = null;
  let screenshotInputAttempts = 0;
  let screenshotCapsLock = null;
  let activePointer = null;
  let pointerMoveTimer = null;
  let pointerMovePending = null;
  let screenshotNotBefore = 0;
  let screenGeometry = { width: 0, height: 0 };
  let realtimeMode = localStorage.getItem(pageKey + ':remote-mode') !== 'screenshot';
  let rfb = null;
  let rfbModulePromise = null;
  let desktopRetry = null;
  let desktopAttempts = 0;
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
    setVisible($('ntpServerForm'), caps.manage);
    setBusy([$('syncNtp'), $('syncClock'), $('saveNtpServer'), $('ntpServerInput')], !caps.manage || clockBusy);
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
    if (name === 'network' && activePage !== 'network') wifiScanOnEntry = true;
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
    const hostname = info.hostname || '未提供';
    const versionLabel = v => !v || v.includes('未提供') ? '暂不可用' : v.replace(/^v?(?=\d)/, 'v');
    const terminalVersion = versionLabel(info.terminalVersion || info.version);
    const agentVersion = versionLabel(info.agentVersion);
    $('sideAgentVersion').textContent = $('systemAgentVersion').textContent = agentVersion;
    if ($('systemVersion')) $('systemVersion').textContent = terminalVersion;
    if (!networkAddressRead) renderDeviceIP(deviceAddress(info.addresses));
    $('mobileHostname').textContent = hostname;
    $('topHostname').textContent = hostname;
    $('sideVersion').textContent = terminalVersion;

  }

  function renderDeviceIP(ip) {
    $('mobileIp').textContent = $('topIp').textContent = ip;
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

      const initialKioskGeneration = kioskAddressGeneration;
      const kioskInput = $('kioskUrl');
      const initialDraft = kioskInput.value;
      const info = await request('info');
      renderInfo(info);
      const kiosk = await request('kiosk');
      if (initialKioskGeneration === kioskAddressGeneration) {
        if (kioskInput.value === initialDraft) kioskInput.value = kiosk.url || '';
        renderKioskURL(kiosk.url);
      }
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
    const input = $('kioskUrl');
    const draft = input.value;
    kioskAddressGeneration += 1;
    button.disabled = true;
    async function readSavedURL() {
      return (await request('kiosk', { signal: AbortSignal.timeout(8000) })).url;
    }
    try {
      const result = await request('kiosk', { method: 'PUT', body: JSON.stringify({ url: draft.trim() }), signal: AbortSignal.timeout(12000) });
      const saved = typeof result.url === 'string' ? result.url : await readSavedURL();
      renderKioskURL(saved);
      if (input.value === draft) input.value = saved;
      message('kioskStatus', '地址已保存，已请求重新打开大屏。');
    } catch (error) {
      message('kioskStatus', error.message, true);
      try { renderKioskURL(await readSavedURL()); }
      catch (_) {
        $('currentUrl').textContent = '暂无法读取已保存的启动地址';
        $('urlState').textContent = '状态未知';
        $('urlState').classList.remove('unconfigured');
      }
    } finally {
      button.disabled = false;
    }
  });

  $('saveAgent').addEventListener('click', async () => {
    const button = $('saveAgent');
    const input = $('agentUrl');
    const draft = input.value;
    button.disabled = true;
    try {
      const job = await request('agent', { method: 'PUT', body: JSON.stringify({ url: draft.trim() }) });
      if (typeof job.url === 'string' && input.value === draft) input.value = job.url;
      localStorage.setItem(agentJobKey, job.id);
      message('agentStatus', job.message || '地址已保存，正在应用。');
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
        body: JSON.stringify({ text: $('inputText').value, session: pointerSession }),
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
        body: JSON.stringify({ action: 'clear', session: pointerSession }),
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
  function networkPollDelay() { return networkChangePending() || hotspotBusy ? 1000 : 4000; }
  function syncNetworkPolling(immediate = false) {
    networkGeneration += 1;
    const generation = networkGeneration;
    if (networkTimer) clearTimeout(networkTimer);
    networkTimer = null;
    if (networkPageVisible()) networkTimer = setTimeout(() => { networkTimer = null; if (generation === networkGeneration) refreshNetwork(); }, immediate ? 0 : networkPollDelay());
  }
  function addNetworkStatusRow(rows, label, values) {
    const key = document.createElement('dt'); key.textContent = label;
    const value = document.createElement('dd'); value.textContent = values.join('、');
    rows.append(key, value);
  }
  function renderNetworkStatus(result) {
    const { activeInterfaces = [], systemDNS, addresses } = result || {};
    const host = $('networkDevices'); host.replaceChildren();
    $('interfaceDetails').hidden = !activeInterfaces.length;
    $('networkConnectionSummary').textContent = !result ? '暂无法读取当前网络状态。' : activeInterfaces.length
      ? `检测到 ${activeInterfaces.length} 个活动网卡`
      : '暂未检测到活动的 IPv4 网卡。请检查网线、Wi‑Fi 或 DHCP 配置。';
    networkAddressRead = true;
    renderDeviceIP(result ? deviceAddress(addresses || activeInterfaces.flatMap(iface =>
      (iface.addresses || []).map(address => iface.device + ': ' + address.split('/')[0]))) : '暂无法读取');
    for (const iface of activeInterfaces) {
      const card = document.createElement('div'); card.className = 'network-device';
      const heading = document.createElement('div'); heading.className = 'network-device-heading';
      const name = document.createElement('strong'); name.textContent = iface.device;
      const state = document.createElement('span'); state.textContent = iface.wifi ? '已连接 Wi‑Fi' : '活动';
      heading.append(name, state);
      const rows = document.createElement('dl'); rows.className = 'network-device-values';
      const missing = [];
      for (const [label, values] of [['IPv4 地址', iface.addresses], ['子网掩码', iface.masks], ['默认网关', iface.gateways], ['DNS', iface.dns]]) {
        if (values?.length) addNetworkStatusRow(rows, label, values);
        else if (label !== 'IPv4 地址') missing.push(label);
      }
      card.append(heading, rows);
      if (missing.length) {
        const note = document.createElement('span'); note.textContent = `未获取到：${missing.join('、')}`;
        card.append(note);
      }
      host.append(card);
    }
    if (activeInterfaces.length && systemDNS?.length) {
      const rows = document.createElement('dl'); rows.className = 'network-device-values';
      addNetworkStatusRow(rows, '系统 DNS', systemDNS);
      const note = document.createElement('span'); note.textContent = 'DNS 来源为系统解析器配置';
      host.append(rows, note);
    }
  }
  async function refreshNetwork() {
    if (!networkPageVisible()) return;
    if (networkBusy) { networkRefreshQueued = true; return; }
    clearTimeout(networkTimer);
    networkTimer = null;
    void refreshClock();
    if (caps.manage) void refreshHotspot();
    networkBusy = true;
    try {
      const result = await request('network', { signal: AbortSignal.timeout(8000) });
      renderNetworkStatus(result);
      setNetworkConfigurationError(result.configurationError || '');
      if (!networkConfigAvailable) {
        renderWifiStatus();
        return;
      }
      const addresses = new Map((result.activeInterfaces || []).map(iface => [iface.device, iface.addresses || []]));
      networkDevices = (Array.isArray(result.devices) ? result.devices : []).filter((device) => {
        const type = String(device.type || device.deviceType || '').toLowerCase();
        return device.device !== 'lo' && !String(device.device || '').startsWith('p2p-dev-') && type !== 'loopback' && type !== 'wifi-p2p';
      }).map(device => ({ ...device, ipv4: [device.ipv4, ...(addresses.get(device.device) || [])].filter(Boolean).join(',') }));
      for (const type of ['ethernet', 'wifi']) {
        const select = networkField(type, 'netDevice'); select.replaceChildren();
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
        const connection = device?.activeConnection || device?.connection;
        networkField(type, 'connectionSummary').textContent = !device ? '' : type === 'ethernet'
          ? `设备：${device.device}　连接：${connection && connection !== '--' ? connection : '未连接'}`
          : `接口 ${device.device}`;
        if (type === 'wifi') $('wifiConnectUnavailable').hidden = available;
        populateNetworkConfig(type);
      }
      renderWifiStatus();
      if (wifiScanOnEntry && caps.manage && $('wifiNetDevice').value && networkPageVisible()) void scanWifiNetworks();
      void loadKnownWifi();
    } catch (error) {
      renderNetworkStatus(null);
      setNetworkConfigurationError(error.message || '读取网络状态失败。');
      renderWifiStatus();
    }
    finally {
      networkBusy = false;
      const delay = networkRefreshQueued ? 0 : networkPollDelay();
      networkRefreshQueued = false;
      if (networkPageVisible()) networkTimer = setTimeout(refreshNetwork, delay);
    }
  }
  function setNetworkConfigurationError(error) {
    networkConfigAvailable = !error;
    $('networkConfigurationError').hidden = !error;
    $('networkConfigurationError').textContent = error;
    if (error) {
      networkDevices = [];
      for (const type of ['ethernet', 'wifi']) {
        $(type + 'Fields').disabled = true;
        networkField(type, 'connectionSummary').textContent = '网卡状态暂不可用';
      }
      $('wifiConnectUnavailable').hidden = true;
    }
    syncWifiCheckpointControls();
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
    $('clockNtpSync').textContent = `系统时钟：${state.ntpSynchronized ? '已同步' : '尚未同步'}`;
    $('clockNtpServer').textContent = `配置的 NTP 服务器：${state.ntpServer || '未提供'}`;
    const source = [state.ntpServerName, state.ntpServerAddress].filter((value, index, values) => value && values.indexOf(value) === index).join(' · ');
    $('clockNtpSource').textContent = `当前校时目标：${source || '尚未选择'}`;
    const input = $('ntpServerInput');
    if (input.value === input.defaultValue) {
      const configured = (state.ntpServer || '').trim();
      input.value = input.defaultValue = /\s/.test(configured) ? '' : configured;
    }
    const badge = $('clockNtpState');
    badge.textContent = state.ntpEnabled ? (state.ntpSynchronized ? '系统时钟已同步' : '系统时钟尚未同步') : 'NTP 未启用';
    badge.classList.toggle('is-synced', !!(state.ntpEnabled && state.ntpSynchronized));
  }
  async function refreshClock() {
    if (!['network', 'maintenance'].includes(activePage) || document.visibilityState !== 'visible' || clockBusy || clockReadInFlight) return;
    clockReadInFlight = true;
    const generation = ++clockGeneration;
    try {
      const state = await request('time', { signal: AbortSignal.timeout(8000) });
      if (generation === clockGeneration && !clockBusy) showClockState(state);
    }
    catch (_error) {
      if (generation !== clockGeneration || clockBusy) return;
      $('deviceClock').textContent = '暂无法读取';
      $('deviceTimezone').textContent = '时区：未知';
      $('browserClock').textContent = formatClock(Date.now());
      $('clockNtpEnabled').textContent = 'NTP：状态未知';
      $('clockNtpSync').textContent = '系统时钟：状态未知';
      $('clockNtpServer').textContent = '配置的 NTP 服务器：暂无法读取';
      $('clockNtpSource').textContent = '当前校时目标：暂无法读取';
      $('clockNtpState').textContent = '校时状态暂不可用';
      $('clockNtpState').classList.remove('is-synced');
    }
    finally { clockReadInFlight = false; }
  }
  async function syncDeviceClock(mode) {
    const saveServer = mode === 'ntp-server';
    const useNtp = mode === 'ntp';
    const button = $(saveServer ? 'saveNtpServer' : useNtp ? 'syncNtp' : 'syncClock');
    if (button.disabled || !caps.manage || clockBusy) return;
    const buttons = [$('syncNtp'), $('syncClock'), $('saveNtpServer'), $('ntpServerInput')];
    const label = button.textContent;
    clockGeneration += 1;
    clockBusy = true;
    setBusy(buttons, true);
    button.textContent = saveServer ? '正在保存…' : useNtp ? '等待 NTP 响应…' : '正在同步…';
    message('clockStatus', '');
    try {
      const input = $('ntpServerInput');
      const body = saveServer ? { source: mode, ntpServer: input.value.trim() } :
        useNtp ? { source: mode } : { unixMillis: Date.now() };
      const state = await request('time', { method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(35000) });
      if (saveServer) input.value = input.defaultValue = state.ntpServer || '';
      showClockState(state);
      message('clockStatus', saveServer ? 'NTP 服务器已保存。' :
        useNtp ? '设备时间已通过 NTP 校准。' : '设备时间已按当前手机/电脑时间设置。');
    } catch (error) { message('clockStatus', error.message || '同步设备时间失败，请重试。', true); }
    finally {
      clockBusy = false;
      button.textContent = label;
      setBusy(buttons, !caps.manage);
    }
  }
  $('syncNtp').addEventListener('click', () => syncDeviceClock('ntp'));
  $('syncClock').addEventListener('click', () => syncDeviceClock('manual'));
  $('ntpServerForm').addEventListener('submit', (event) => {
    event.preventDefault();
    syncDeviceClock('ntp-server');
  });
  function networkDeviceType(dev) {
    const kind = String(dev.type || dev.deviceType || '').toLowerCase();
    if (kind.includes('wifi') || kind.includes('wireless') || kind.includes('802-11')) return 'wifi';
    if (kind.includes('ethernet') || kind.includes('802-3')) return 'ethernet';
    return kind;
  }
  function wifiSecure(security) { return !!String(security || '').trim() && !/^(open|none|[-–—]+|无|开放)$/i.test(String(security).trim()); }
  function savedWifiFor(network) {
    const open = !wifiSecure(network.security);
    const matches = knownWifiNetworks.filter(item => item.ssid === network.ssid && item.uuid && (item.open === true) === open);
    return matches.find(item => isCurrentWifiProfile(item)) || matches[0];
  }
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
      strongestBySSID.set(item.ssid, strongest);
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
      const isSaved = !!savedWifiFor(item);
      row.meta.textContent = `${item.signal == null ? '信号未知' : `信号 ${item.signal}%`}${item.security ? ` · ${item.security}` : ' · 开放网络'}${isSaved ? ' · 已保存' : ''}${currentWifi()?.ssid === item.ssid ? ' · 当前连接' : ''}`;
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
    if (!item || wifiSelection?.ssid !== item.ssid || wifiSelection?.profile?.uuid !== item.profile?.uuid || !!wifiSelection?.manual !== !!item.manual) {
      $('wifiPassword').value = '';
      message('wifiConnectStatus', '');
    }
    wifiSelection = item;
    wifiUseSaved = !!(item && !item.manual && !item.profile && savedWifiFor(item));
    renderWifiSelection();
  }
  function renderWifiSelection() {
    const selection = $('wifiSelection');
    const row = wifiSelection && !wifiSelection.manual ? wifiScanRows.get(wifiSelection.ssid) : null;
    const visible = !!(wifiSelection && (row || wifiSelection.manual || wifiSelection.profile) && $('wifiNetDevice').value && caps.manage);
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
    const saved = wifiSelection.profile || savedWifiFor(wifiSelection);
    $('wifiSavedNotice').hidden = !saved || !wifiUseSaved;
    $('wifiSavedNotice').textContent = '此网络已保存，可直接使用已保存的配置连接。';
    $('wifiPasswordLabel').hidden = !secured || (!!saved && wifiUseSaved);
    $('wifiPassword').hidden = !secured || (!!saved && wifiUseSaved);
    if (!secured) $('wifiPassword').value = '';
    $('connectWifi').textContent = saved ? (wifiUseSaved || !secured ? (isCurrentWifiProfile(saved) ? '重新连接' : '连接已保存网络') : '使用新密码连接') : '连接此网络';
  }
  function updateIsBusy(state) {
    return ['queued','running','checking','downloading','installing','verifying','recovering','applying','rolling_back'].includes(state.status) || ['checking','downloading','verifying','installing','applying','health_check','rolling_back','recovering'].includes(state.phase);
  }
  function renderUpdateState(state) {
    updateState = state;
    const known = !!state.status;
    const processing = updateIsBusy(state);
    const busy = updateRequestBusy || processing;
    const available = state.available === true && !!state.availableVersion;
    const localNeedsRecheck = state.source === 'local' && available && !state.packageSha256;
    const agentPackage = state.component === 'agent';
    $('updateCurrent').textContent = (agentPackage ? 'Agent ' : '') + (state.currentVersion || '暂无法读取');
    $('updateAvailable').textContent = available ? state.availableVersion : (!known ? '暂无法确认' : state.status === 'idle' ? '尚未检查' : state.status === 'failed' ? '尚未确认' : processing ? '检查中…' : '暂无新版本');
    $('updateBadge').textContent = !known ? '更新状态未知' : processing ? '处理中' : state.status === 'rolled_back' ? '已回滚' : state.status === 'failed' ? '检查或更新未完成' : available ? '发现新版本' : agentPackage ? 'Agent 更新' : '应用更新';
    $('updateBadge').classList.toggle('update-badge-error', !known || ['failed','rolled_back'].includes(state.status));
    $('updateNotes').textContent = state.notes || ''; $('updateNotes').hidden = !state.notes;
    const bytes = Number(state.totalBytes || state.packageSize || 0);
    $('updateSummary').textContent = [bytes ? `更新包 ${(bytes / 1048576).toFixed(1)} MiB` : '', state.requiresReboot ? '此更新需要重启设备' : agentPackage ? '仅重启 Agent 服务' : '安装时重启相关应用服务'].filter(Boolean).join(' · ');
    $('updateSummary').hidden = !available && !processing;
    $('updateMessage').textContent = localNeedsRecheck ? '本地包校验信息已更新，请重新上传后确认安装。' : (state.message || '点击检查更新，获取管理端已发布的新版本。');
    $('updateProgress').hidden = !processing;
    if (processing && state.progress == null) $('updateProgress').removeAttribute('value');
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
    if (updateReadPending === updateReadGeneration) return;
    const generation = ++updateReadGeneration;
    updateReadPending = generation;
    try {
      const state = await request('updates', {signal: AbortSignal.timeout(8000)});
      if (generation === updateReadGeneration) renderUpdateState(state);
    } catch (error) {
      if (generation === updateReadGeneration) renderUpdateState({ message: error.message || '无法读取更新状态' });
    } finally {
      if (updateReadPending === generation) updateReadPending = null;
    }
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
    updateRequestBusy = true;
    updateReadGeneration += 1;
    renderUpdateState(updateState);
    message('updateActionStatus', '正在提交更新请求…');
    try {
      await request(`updates/${action}`, {method: 'POST', body: JSON.stringify({version: version || '', source: updateState.source || '', packageSha256: updateState.packageSha256 || ''}), signal: AbortSignal.timeout(12000)});
      message('updateActionStatus', '');
      await refreshUpdateState();
    } catch (error) {
      message('updateActionStatus', error.message || '更新请求失败', true);
      await refreshUpdateState();
    }
    finally { updateRequestBusy = false; renderUpdateState(updateState); }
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
      message('updateActionStatus', '本地更新包不能超过 256 MiB。', true);
      return;
    }
    if (!file.name.toLowerCase().endsWith('.tar.gz')) {
      message('updateActionStatus', '请选择 .tar.gz 格式的本地更新包。', true);
      return;
    }
    if (updateRequestBusy || !caps.manage) return;
    updateRequestBusy = true;
    updateReadGeneration += 1;
    renderUpdateState(updateState);
    message('updateActionStatus', '正在上传本地签名更新包…');
    try {
      await request('updates/upload', {
        method: 'POST', body: file,
        headers: {'Content-Type': 'application/gzip'},
        signal: AbortSignal.timeout(180000),
      });
      message('updateActionStatus', '本地更新包已上传。');
      await refreshUpdateState();
    } catch (error) {
      message('updateActionStatus', error.message || '本地更新包上传失败', true);
      await refreshUpdateState();
    } finally {
      updateRequestBusy = false;
      input.value = '';
      renderUpdateState(updateState);
    }
  });
  $('cancelUpdate').addEventListener('click', () => requestUpdateAction('cancel'));
  $('installUpdate').addEventListener('click', () => {
    if ($('installUpdate').disabled) return;
    pendingInstallVersion = updateState.availableVersion;
    pendingInstallSource = updateState.source || '';
    pendingInstallPackageSHA256 = updateState.packageSha256 || '';
    const agentPackage = updateState.component === 'agent';
    $('installUpdateTitle').textContent = agentPackage ? '安装 Agent 更新？' : '安装应用更新？';
    $('installUpdateNotice').textContent = agentPackage ? '仅重启网关服务，远程连接会短暂中断，大屏继续运行。' : '现有配置会保留。大屏与远程连接将短暂中断，安装失败会尝试恢复上一版本。';
    $('installUpdateDescription').textContent = `将从 ${updateState.currentVersion || '当前版本'} 更新至 ${updateState.availableVersion}。${updateState.requiresReboot ? '此更新需要重启设备。' : ''}`;
    $('installUpdateDialog').showModal();
  });
  $('dismissInstallUpdate').addEventListener('click', () => $('installUpdateDialog').close());
  $('confirmInstallUpdate').addEventListener('click', () => { $('installUpdateDialog').close(); if (pendingInstallVersion !== updateState.availableVersion || pendingInstallSource !== (updateState.source || '') || pendingInstallPackageSHA256 !== (updateState.packageSha256 || '')) { message('updateActionStatus', '可用版本或升级包已变化，请重新确认安装。', true); return; } void requestUpdateAction('install'); });

  async function loadKnownWifi() {
    if (knownWifiBusy || knownWifiLoading || !networkConfigAvailable || !(caps.manage || caps.read)) return;
    const device = $('wifiNetDevice').value;
    knownWifiLoading = true;
    try {
      const query = device ? '?device=' + encodeURIComponent(device) : '';
      const result = await request('network/known-wifi' + query, { signal: AbortSignal.timeout(10000) });
      if (networkConfigAvailable && !knownWifiBusy && device === $('wifiNetDevice').value) renderKnownWifi(Array.isArray(result.networks) ? result.networks : [], result.ipDraft);
    } catch (error) { message('knownWifiStatus', error.message || '读取已保存网络失败。', true); }
    finally {
      knownWifiLoading = false;
      if (device !== $('wifiNetDevice').value) void loadKnownWifi();
    }
  }
  function wifiDevice() {
    const name = $('wifiNetDevice').value;
    return networkDevices.find(dev => dev.device === name && networkDeviceType(dev) === 'wifi');
  }
  function wifiLinkState(device) {
    if (!networkConfigAvailable) return 'unknown';
    if (!device) return 'missing';
    const state = device.state || '';
    const code = Number.parseInt(device.deviceState, 10);
    const hasCode = Number.isFinite(code);
    if (hasCode ? code === 110 : state.startsWith('disconnecting')) return 'disconnecting';
    if (code >= 70 && code <= 90) return 'configuring';
    if (hasCode ? code >= 40 && code <= 60 : state.startsWith('connecting')) return 'connecting';
    if (!(hasCode ? code === 100 : state.startsWith('connected'))) return state && state !== 'unknown' ? 'disconnected' : 'unknown';
    if (device.wifiMode === 'ap') return 'hotspot';
    if (device.wifiMode == null) return 'unknown';
    if (!['', 'infrastructure'].includes(device.wifiMode)) return 'disconnected';
    return String(device.ipv4 || '').split(',').some(usableWifiIPv4) ? 'connected' : 'no_ipv4';
  }
  function usableWifiIPv4(value) {
    if (!/^(?:(?:0|[1-9]\d{0,2})\.){3}(?:0|[1-9]\d{0,2})(?:\/\d{1,2})?$/.test(value)) return false;
    const [address, prefix = '32'] = value.split('/');
    const [first, second, third, fourth] = address.split('.').map(Number);
    return Number(prefix) <= 32 && [first, second, third, fourth].every(octet => octet <= 255) &&
      first !== 127 && !(first === 169 && second === 254) && !(first >= 224 && first < 240) &&
      address !== '0.0.0.0' && address !== '255.255.255.255';
  }
  function currentWifi() {
    const device = wifiDevice();
    if (!['connected', 'no_ipv4'].includes(wifiLinkState(device))) return null;
    return { ssid: device.ssid || knownWifiNetworks.find(item => item.uuid === device.activeProfile)?.ssid,
      uuid: device.activeProfile, device: device.device };
  }
  function isCurrentWifiProfile(item, current = currentWifi()) {
    if (!current || !item.uuid) return false;
    if (current.uuid) return item.uuid === current.uuid;
    // Older terminals report the active network name without its profile UUID.
    if (item.ssid !== current.ssid) return false;
    return knownWifiNetworks.filter(profile => profile.ssid === current.ssid).length === 1 ||
      (item.active && (!item.device || item.device === current.device));
  }
  function renderWifiStatus() {
    const state = wifiLinkState(wifiDevice());
    const current = currentWifi();
    const label = {
      unknown: '暂无法读取 Wi-Fi 连接状态', missing: '未检测到无线网卡', disconnected: '尚未连接 Wi‑Fi',
      connecting: '正在接入 Wi-Fi…', configuring: '正在获取 Wi-Fi 地址…', disconnecting: '正在断开 Wi-Fi…',
      no_ipv4: 'Wi-Fi 已接入，暂无可用 IPv4 地址', hotspot: '尚未连接 Wi-Fi（维护热点已开启）',
      connected: current?.ssid ? `已连接：${current.ssid}` : 'Wi-Fi 已连接',
    };
    $('currentWifiStatus').textContent = label[state];
    $('openKnownWifi').textContent = `已保存网络${knownWifiNetworks.length ? '（' + knownWifiNetworks.length + '）' : ''}`;
    for (const item of knownWifiNetworks) {
      const active = isCurrentWifiProfile(item, current);
      const entry = knownWifiRows.get(item.uuid);
      if (!entry) continue;
      const description = active ? (state === 'no_ipv4' ? '已接入，暂无可用 IPv4' : '已连接') :
        state === 'unknown' ? '连接状态未知' : '已保存';
      entry.meta.textContent = [description, item.autoconnect ? '自动连接' : '手动连接'].join(' · ');
      entry.connect.textContent = active ? '重新连接' : '连接';
      entry.option.textContent = item.ssid + (active ? '（当前连接）' : '');
    }
    renderWifiScan();
  }
  function renderKnownWifi(networks, ipDraft) {
    const nextDraft = ipDraft || null;
    if (knownWifiLoaded && JSON.stringify(networks) === JSON.stringify(knownWifiNetworks) &&
        JSON.stringify(nextDraft) === JSON.stringify(wifiIPDraft)) return;
    knownWifiLoaded = true;
    knownWifiNetworks = networks;
    const select = $('wifiProfile');
    const prior = select.value;
    wifiIPDraft = nextDraft;
    select.replaceChildren();
    const list = $('knownWifiList'); list.replaceChildren();
    knownWifiRows.clear();
    if (!networks.length) list.textContent = '还没有保存的 Wi-Fi 网络。';
    for (const item of networks) {
      const option = new Option(item.ssid, item.uuid);
      select.add(option);
      const row = document.createElement('div'); row.className = 'wifi-row known-wifi-row';
      const details = document.createElement('div'); details.className = 'wifi-row-details';
      const name = document.createElement('strong'); name.textContent = item.ssid || '未命名网络';
      const meta = document.createElement('span');
      details.append(name, meta);
      const actions = document.createElement('div'); actions.className = 'wifi-row-actions';
      const connect = document.createElement('button'); connect.type = 'button'; connect.className = 'secondary'; connect.disabled = !caps.manage || networkChangePending(); connect.dataset.fixedDisabled = String(!caps.manage);
      connect.addEventListener('click', () => connectKnownWifi(item));
      const password = document.createElement('button'); password.type = 'button'; password.className = 'secondary'; password.textContent = '重新输入密码';
      password.disabled = connect.disabled; password.dataset.fixedDisabled = connect.dataset.fixedDisabled;
      password.addEventListener('click', () => {
        $('knownWifiDialog').close();
        selectWifi({ ssid: item.ssid, profile: item, security: 'WPA' });
        $('wifiPassword').focus();
      });
      const forget = document.createElement('button'); forget.type = 'button'; forget.className = 'secondary danger-button'; forget.textContent = '忘记'; forget.disabled = !caps.manage || networkChangePending(); forget.dataset.fixedDisabled = String(!caps.manage);
      forget.addEventListener('click', () => forgetKnownWifi(item));
      actions.append(connect);
      if (item.canReplacePassword) actions.append(password);
      actions.append(forget); row.append(details, actions); list.append(row);
      knownWifiRows.set(item.uuid, { meta, connect, option });
    }
    if (!networks.length || wifiIPDraft) select.add(new Option('下次连接的新 Wi-Fi', 'draft'));
    $('wifiProfileLabel').hidden = select.hidden = !networks.length;
    select.value = Array.from(select.options).some(option => option.value === prior) ? prior :
      networks.find(item => isCurrentWifiProfile(item))?.uuid || networks[0]?.uuid || 'draft';
    populateNetworkConfig('wifi');
    renderWifiStatus();
  }
  async function connectKnownWifi(item, password = '') {
    if (networkChangePending()) { message('knownWifiStatus', '请先确认或恢复上方待确认的网络更改。', true); return; }
    if (knownWifiBusy || !item.uuid) return;
    knownWifiBusy = true; syncWifiCheckpointControls();
    try {
      const result = await request('network/known-wifi', { method: 'POST', body: JSON.stringify({ action: 'connect', uuid: item.uuid, device: $('wifiNetDevice').value, password }), signal: AbortSignal.timeout(15000) });
      $('wifiPassword').value = '';
      if ($('knownWifiDialog').open) $('knownWifiDialog').close();
      if (result.confirmationRequired) {
        beginNetworkConfirmation(result);
        message('knownWifiStatus','连接恢复后请确认保存，超时将自动恢复原网络。');
        return;
      }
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
    const device = wifiDevice();
    const confirmActive = isCurrentWifiProfile(item) || device?.activeProfile === item.uuid ||
      (!device?.activeProfile && !!(item.device || item.active) && ['unknown', 'connecting', 'configuring'].includes(wifiLinkState(device)));
    const warning = confirmActive ? `忘记“${item.ssid}”会断开该 Wi-Fi。终端会先检查其他接入，再尝试其他已保存网络或开启维护热点。仍要忘记吗？` : `忘记 Wi-Fi“${item.ssid}”？终端将不再自动连接此网络。`;
    if (knownWifiBusy || !item.uuid || !await confirmNetworkForget(warning)) return;
    if (knownWifiBusy || networkChangePending()) return;
    knownWifiBusy = true; setKnownWifiButtons(true);
    let forgotten = false;
    try {
      const result = await request('network/known-wifi', { method: 'POST', body: JSON.stringify({ action: 'forget', uuid: item.uuid, confirmActive }), signal: AbortSignal.timeout(15000) });
      if (result.pending) {
        $('knownWifiDialog').close();
        beginWifiAutoProgress(result, item.ssid);
      } else { forgotten = true; message('knownWifiStatus', `已忘记“${item.ssid}”。`); }
    } catch (error) { message('knownWifiStatus', error.message || '忘记网络失败。', true); }
    finally { knownWifiBusy = false; setKnownWifiButtons(false); if (forgotten || !networkChangePending()) loadKnownWifi(); }
  }
  function setKnownWifiButtons(busy) { $('knownWifiList').querySelectorAll('button').forEach((button) => { button.disabled = busy || !networkConfigAvailable || networkChangePending() || button.dataset.fixedDisabled === 'true'; }); }
  function syncWifiCheckpointControls() {
    const unavailable = !caps.manage || !networkConfigAvailable;
    const blocked = unavailable || networkChangePending();
    $('scanWifi').disabled = unavailable || wifiScanning || !$('wifiNetDevice').value;
    $('showManualWifi').disabled = blocked || !$('wifiNetDevice').value;
    $('useManualWifi').disabled = blocked || !$('wifiNetDevice').value;
    $('connectWifi').disabled = blocked || !$('wifiNetDevice').value || !wifiSelection || wifiConnectBusy || knownWifiBusy;
    $('wifiApplyNetwork').disabled = blocked || !$('wifiNetDevice').value || !$('wifiProfile').value || $('wifiApplyNetwork').dataset.saving === 'true';
    $('applyNetwork').disabled = blocked || !$('netDevice').value || $('applyNetwork').dataset.saving === 'true';
    setKnownWifiButtons(knownWifiBusy);
  }
  function networkField(type, id) { return $(type === 'wifi' ? 'wifi' + id[0].toUpperCase() + id.slice(1) : id); }
  function sameNetworkValues(first, second) { return networkFormFields.every(id => first[id] === second[id]); }
  function captureNetworkDraft(type) {
    const { key, baseline } = networkForms[type];
    if (!key || !baseline) return;
    const values = Object.fromEntries(networkFormFields.map(id => [id, networkField(type, id).value]));
    if (sameNetworkValues(values, baseline)) networkDrafts.delete(key);
    else networkDrafts.set(key, { values, baseline });
  }
  function clearNetworkDraft(key) {
    if (!key) return;
    networkDrafts.delete(key);
    for (const form of Object.values(networkForms)) if (form.key === key) form.baseline = null;
  }
  function populateNetworkConfig(type) {
    if (!networkConfigAvailable || networkChangePending()) return;
    const select = type === 'wifi' ? $('wifiProfile') : networkField(type, 'netDevice');
    captureNetworkDraft(type);
    const editingDraft = type === 'wifi' && select.value === 'draft';
    if (type === 'wifi') {
      $('wifiIPHelp').textContent = editingDraft ? '可先保存地址参数，下次连接新的 Wi-Fi 时应用。' : '修改当前连接时需要确认。其他网络的配置在下次连接时生效。';
    }
    let dev = type === 'wifi' ? knownWifiNetworks.find(item => item.uuid === select.value) || {} : networkDevices.find(item => item.device === select.value);
    if (editingDraft && wifiIPDraft) {
      dev = { ipv4Method: 'manual', configuredIPv4: `${wifiIPDraft.address}/${wifiIPDraft.prefix}`, configuredGateway: wifiIPDraft.gateway, configuredDNS: wifiIPDraft.dns };
    }
    if (!dev || !select.value) {
      networkForms[type] = {};
      $(type + 'ConfigConflict').hidden = true;
      return;
    }
    const key = type === 'wifi' && editingDraft ? `wifi:${$('wifiNetDevice').value}:draft` : `${type}:${select.value}`;
    const [ip, prefix = ''] = String(dev.configuredIPv4 || '').split(',', 1)[0].trim().split('/', 2);
    const dns = dev.configuredDNS || '';
    const saved = { netAddress: ip, netPrefix: prefix, netGateway: dev.configuredGateway || '', netDns: Array.isArray(dns) ? dns.join(' ') : String(dns).replace(/[,\n]/g, ' '), netMode: dev.ipv4Method === 'manual' ? 'static' : 'dhcp' };
    let draft = networkDrafts.get(key);
    if (draft && sameNetworkValues(draft.values, saved)) { networkDrafts.delete(key); draft = null; }
    networkForms[type] = { key, baseline: draft?.baseline || saved };
    $(type + 'ConfigConflict').hidden = !draft || sameNetworkValues(draft.baseline, saved);
    const values = draft?.values || saved;
    for (const id of networkFormFields) {
      const field = networkField(type, id);
      if (field.value !== values[id]) field.value = values[id];
    }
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
    clearTimeout(wifiAutoPollTimer);
    wifiAutoFinished = false;
    $('networkCheckpoint').classList.remove('is-auto', 'is-auto-failed');
    $('networkCheckpoint').hidden = false;
    $('checkpointKicker').textContent = '需要确认的网络更改';
    $('checkpointTitle').textContent = '网络更改正在应用，请确认连接';
    $('checkpointMessage').hidden = false;
    $('checkpointMessage').textContent = platform ? '请等待网关重新连接，再从管理端点击“连接正常，确认保存”。倒计时结束前未确认，终端会自动恢复原网络。' : '网络更改正在应用。终端可能断开并使用新的 IP 地址；请连接回同一网络，在新的终端地址打开此页面，再点击“连接正常，确认保存”。如果无法确认，系统会在倒计时结束后自动恢复原设置。';
    $('checkpointManualActions').hidden = false;
    $('confirmNetwork').hidden = false; $('restoreNetwork').hidden = false;
    $('confirmNetwork').disabled = !!data.applying;
    $('restoreNetwork').disabled = false;
    const tick = () => {
      const remaining = Math.max(0, Math.ceil((data.expiresAt - Date.now()) / 1000));
      $('checkpointClock').textContent = remaining ? `剩余 ${remaining} 秒` : '确认时间已到，请等待系统恢复';
      if (!remaining) $('confirmNetwork').disabled = true;
    };
    clearInterval(checkpointTimer); tick(); checkpointTimer = setInterval(tick, 1000); syncWifiCheckpointControls();
    pollWifiAuto(data);
  }
  function beginNetworkConfirmation(result, profile, address = '', formKey = '') {
    const expiresAt = checkpointDeadline(result);
    if (!result.token || !expiresAt) throw new Error('服务器没有返回网络确认信息，请刷新查看当前状态。');
    const saved = { token: result.token, expiresAt, profile, address, formKey, applying: !!result.applying };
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
        saved = { ...(saved || {}), token: state.token || saved?.token, mode: 'auto', kind: state.kind || saved?.kind, ssid: state.ssid || saved?.ssid || '', expiresAt: checkpointDeadline(state, saved?.expiresAt || Date.now() + 90000) };
        localStorage.setItem(checkpointKey, JSON.stringify(saved)); activatePage('network');
        if (state.result) finishWifiAuto(saved, state.result, state);
        else if (state.pending === false) finishWifiAuto(saved, 'unknown', state);
        else { showWifiAutoProgress(saved, state.operationStatus); pollWifiAuto(saved); }
        return;
      }
      if (state.pending && (saved?.token || state.token)) {
        saved = { ...(saved || {}), token: state.token || saved?.token, expiresAt: checkpointDeadline(state, saved?.expiresAt), applying: !!state.applying, address: state.address || saved?.address || '' };
        localStorage.setItem(checkpointKey, JSON.stringify(saved));
        if (state.operationStatus === 'recovering') { showWifiAutoProgress(saved, 'recovering'); pollWifiAuto(saved); }
        else showCheckpoint(saved);
        activatePage('network');
      } else if (state.token && state.result && (saved?.token || activePage === 'network')) { finishWifiAuto(saved || {}, state.result, state); }
      else if (saved?.token) localStorage.removeItem(checkpointKey);
    } catch (_) { /* Keep the saved token for an explicit retry after reconnect. */ }
  }
  function showWifiAutoProgress(saved, status) {
    clearInterval(checkpointTimer); wifiAutoFinished = false;
    $('networkCheckpoint').classList.add('is-auto'); $('networkCheckpoint').classList.remove('is-auto-failed'); $('networkCheckpoint').hidden = false;
    const forget = saved.kind === 'forget';
    const recovering = status === 'recovering';
    $('checkpointKicker').textContent = '网络操作'; $('checkpointTitle').textContent = forget ? '正在忘记 Wi-Fi' : recovering ? '正在恢复网络接入' : '正在连接 Wi-Fi';
    $('checkpointMessage').hidden = false;
    $('checkpointClock').textContent = '';
    $('checkpointMessage').textContent = forget || recovering ? '终端正在检查可用的网络入口。切换后可通过终端的新地址查看结果。' : `正在连接“${saved.ssid || 'Wi-Fi 网络'}”，成功后会自动保存，无需确认。终端地址改变后可通过新地址查看结果。`;
    $('checkpointManualActions').hidden = forget || recovering; $('confirmNetwork').hidden = true; $('restoreNetwork').hidden = forget || recovering; syncWifiCheckpointControls();
  }
  function finishWifiAuto(saved, result, state = {}) {
    clearTimeout(wifiAutoPollTimer); wifiAutoPollGeneration += 1; wifiAutoFinished = true;
    localStorage.removeItem(checkpointKey); clearInterval(checkpointTimer);
    clearNetworkDraft(saved.formKey);
    const ok = ['connected', 'rolled_back'].includes(result) || (result === 'forgotten' && !!state.recovery);
    const titles = { connected: 'Wi-Fi 连接操作已完成', forgotten: '已忘记 Wi-Fi', forget_failed: '忘记 Wi-Fi 未完成', rolled_back: '网络接入已恢复', recovery_failed: '未能确认网络恢复', expired: '网络操作已超时', unknown: '无法获取操作结果' };
    $('networkCheckpoint').classList.add('is-auto'); $('networkCheckpoint').classList.toggle('is-auto-failed', !ok); $('networkCheckpoint').hidden = false;
    $('checkpointKicker').textContent = '网络操作结果'; $('checkpointTitle').textContent = titles[result] || '网络操作失败';
    $('checkpointManualActions').hidden = true; $('checkpointClock').textContent = '';
    $('confirmNetwork').hidden = true; $('restoreNetwork').hidden = true;
    $('checkpointMessage').hidden = false;
    $('checkpointMessage').textContent = state.message || (result === 'connected' ? `此次已连接并保存“${saved.ssid || state.ssid || 'Wi-Fi 网络'}”。` : `${titles[result] || '网络操作失败'}。请查看终端的当前网络状态。`);
    message('networkStatus', $('checkpointMessage').textContent, !ok);
    syncWifiCheckpointControls();
    refreshNetwork();
  }
  function pollWifiAuto(saved) {
    clearTimeout(wifiAutoPollTimer);
    const generation = ++wifiAutoPollGeneration;
    const check = async () => {
      if (generation !== wifiAutoPollGeneration || wifiAutoFinished) return;
      try {
        const state = await request(`network/confirm?token=${encodeURIComponent(saved.token)}`, { signal: AbortSignal.timeout(7000) });
        if (generation !== wifiAutoPollGeneration || wifiAutoFinished) return;
        if (state.result) { finishWifiAuto({ ...saved, ssid: state.ssid || saved.ssid }, state.result, state); return; }
        if (state.pending === false) { finishWifiAuto(saved, 'unknown', state); return; }
        if (state.ssid && !saved.ssid) saved.ssid = state.ssid;
        saved.expiresAt = checkpointDeadline(state, saved.expiresAt);
        saved.kind = state.kind || saved.kind;
        saved.applying = !!state.applying;
        localStorage.setItem(checkpointKey, JSON.stringify(saved));
        if (state.operationStatus === 'recovering' || saved.mode === 'auto') showWifiAutoProgress(saved, state.operationStatus);
        else if (!$('networkCheckpoint').classList.contains('is-auto')) {
          $('confirmNetwork').disabled = saved.applying;
          $('checkpointTitle').textContent = saved.applying ? '网络更改正在应用' : '请确认新的网络连接';
        }
      } catch (_) {
        if (saved.mode === 'auto' || $('networkCheckpoint').classList.contains('is-auto')) $('checkpointMessage').textContent = '暂时无法访问终端，正在等待操作结果。网络恢复后可再次打开页面查看。';
      }
      if (saved.expiresAt && Date.now() > saved.expiresAt + 270000) { finishWifiAuto(saved, 'unknown'); return; }
      if (generation === wifiAutoPollGeneration && !wifiAutoFinished) wifiAutoPollTimer = setTimeout(check, 2000);
    };
    wifiAutoPollTimer = setTimeout(check, 0);
  }
  async function checkpointAction(confirmed) {
    const buttons = [$('confirmNetwork'), $('restoreNetwork')]; if (buttons[confirmed ? 0 : 1].disabled) return;
    let saved; try { saved = JSON.parse(localStorage.getItem(checkpointKey) || 'null'); } catch (_) { saved = null; }
    if (!saved?.token) { message('networkStatus', '没有找到待确认的网络更改。', true); return; }
    wifiAutoPollGeneration += 1; clearTimeout(wifiAutoPollTimer);
    setBusy(buttons, true);
    try {
      const state = await request('network/confirm', { method: 'POST', body: JSON.stringify({ token: saved.token, confirmed }), signal: AbortSignal.timeout(10000) });
      if (state.pending) {
        saved.expiresAt = checkpointDeadline(state, saved.expiresAt);
        localStorage.setItem(checkpointKey, JSON.stringify(saved)); showWifiAutoProgress(saved, state.operationStatus); pollWifiAuto(saved);
        return;
      }
      wifiAutoPollGeneration += 1; clearTimeout(wifiAutoPollTimer);
      localStorage.removeItem(checkpointKey); clearInterval(checkpointTimer); $('networkCheckpoint').hidden = true;
      clearNetworkDraft(saved.formKey || (saved.profile ? 'wifi:' + saved.profile : ''));
      syncWifiCheckpointControls(); message('networkStatus', confirmed ? '网络配置已确认保存。' : '已恢复原网络配置。'); refreshNetwork();
    } catch (error) { message('networkStatus', error.message || '操作失败，请重试。', true); pollWifiAuto(saved); }
    finally { setBusy(buttons, false); $('confirmNetwork').disabled = !!saved.applying; }
  }
  function beginWifiAutoProgress(result, ssid) {
    if (!result?.token) throw new Error('连接请求已提交，但服务器没有返回连接状态凭据。连接仍可能在后台处理，请检查当前网络状态。');
    const saved = { token: result.token, mode: 'auto', kind: result.kind, ssid, expiresAt: checkpointDeadline(result, Date.now() + 90000) };
    localStorage.setItem(checkpointKey, JSON.stringify(saved)); showWifiAutoProgress(saved, result.operationStatus); activatePage('network');
    $('networkCheckpoint').scrollIntoView({ behavior: 'smooth', block: 'start' });
    if (result.result) finishWifiAuto(saved, result.result, result);
    else pollWifiAuto(saved);
  }
  $('confirmNetwork').addEventListener('click', () => checkpointAction(true));
  $('restoreNetwork').addEventListener('click', () => checkpointAction(false));
  $('refreshNetwork').addEventListener('click', refreshNetwork);
  $('wifiProfile').addEventListener('change', () => populateNetworkConfig('wifi'));
  for (const type of ['ethernet', 'wifi']) {
    networkField(type, 'netDevice').addEventListener('change', () => populateNetworkConfig(type));
    networkField(type, 'netMode').addEventListener('change', () => syncNetworkFields(type));
    $(type + 'ReloadConfig').addEventListener('click', () => {
      if (!networkConfigAvailable || networkChangePending()) return;
      clearNetworkDraft(networkForms[type].key);
      populateNetworkConfig(type);
      void refreshNetwork();
    });
    syncNetworkFields(type);
    networkField(type, 'applyNetwork').addEventListener('click', async () => {
      const button = networkField(type, 'applyNetwork'); if (button.disabled || !caps.manage || !networkConfigAvailable || !networkField(type, 'netDevice').value) return; button.disabled = true;
      button.dataset.saving = 'true';
      const formKey = networkForms[type].key;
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
          clearNetworkDraft(formKey);
          void refreshNetwork();
          return;
        }
        beginNetworkConfirmation(result, body.profile, body.mode === 'static' ? body.address : '', formKey);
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
    const saved = choice.profile || savedWifiFor(choice);
    if (saved) {
      const replacing = !wifiUseSaved && wifiSecure(choice.security);
      if (replacing && !$('wifiPassword').value) { message('wifiConnectStatus', '请输入 Wi-Fi 密码。', true); return; }
      connectKnownWifi(saved, replacing ? $('wifiPassword').value : '');
      return;
    }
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
        if (stillSelected) message('wifiConnectStatus', '连接恢复后请确认保存，超时将自动恢复原网络。');
      } else {
        beginWifiAutoProgress(result, choice.ssid);
        if (stillSelected) message('wifiConnectStatus', '正在连接；成功后自动保存，无需确认。');
      }
    } catch (error) { message(wifiSelection === choice ? 'wifiConnectStatus' : 'wifiStatus', error.message || '连接失败。', true); }
    finally { wifiConnectBusy = false; syncWifiCheckpointControls(); }
  });
  async function scanWifiNetworks() {
    const device = $('wifiNetDevice').value;
    if (wifiScanning || !networkConfigAvailable || !caps.manage || !device) return;
    wifiScanOnEntry = false;
    wifiScanning = true;
    syncWifiCheckpointControls();
    message('wifiStatus', '正在读取附近的 Wi-Fi…');
    try {
      const result = await request('network/wifi?device=' + encodeURIComponent(device), { signal: AbortSignal.timeout(25000) });
      if (device !== $('wifiNetDevice').value) return;
      wifiScanResults = (result.networks || []).filter(item => item.ssid);
      if (wifiSelection && !wifiSelection.manual && !wifiSelection.profile && !wifiScanResults.some((item) => item.ssid === wifiSelection.ssid)) selectWifi(null);
      renderWifiScan();
      const count = wifiScanRows.size;
      message('wifiStatus', result.message || (count ? `发现 ${count} 个网络。选择一个网络后再连接。` : '没有发现 Wi-Fi 网络，请重试或确认终端附近有可用网络。'));
    } catch (error) {
      if (device !== $('wifiNetDevice').value) return;
      wifiScanResults = [];
      if (wifiSelection && !wifiSelection.manual && !wifiSelection.profile) selectWifi(null);
      renderWifiScan();
      message('wifiStatus', error.message || '扫描失败。', true);
    }
    finally { wifiScanning = false; syncWifiCheckpointControls(); }
  }
  $('scanWifi').addEventListener('click', scanWifiNetworks);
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
    const select = $('hotspotInterface');
    const needsConfirmation = action === 'start' && [...select.options].every((option) => option.dataset.inUse === 'true');
    if (needsConfirmation && !window.confirm('此操作会让无线网卡从 Wi-Fi 切换到维护热点。确认可以通过有线网络或本地屏幕管理终端后再继续。')) return;
    if (action === 'stop' && window.location.hostname === '192.168.50.1' &&
        !window.confirm('关闭维护热点会断开当前网页。关闭后终端仍会尝试连接已保存的 Wi-Fi。')) return;
    hotspotBusy = true;
    hotspotGeneration += 1;
    $('hotspotCredentials').textContent = ''; $('hotspotCredentials').hidden = true;
    setBusy(buttons, true);
    message('hotspotMessage', action === 'start' ? '正在请求开启热点…' : action === 'stop' ? '正在请求关闭热点…' : '正在读取热点凭据…');
    syncNetworkPolling(true);
    try {
      const timeout = action === 'credentials' ? 15000 : 110000;
      const result = await request('network/hotspot', { method: 'POST', body: JSON.stringify({ action, interface: select.value, confirmDisruption: needsConfirmation }), signal: AbortSignal.timeout(timeout) });
      hotspotGeneration += 1;
      renderHotspotStatus(result);
      if (action === 'credentials' && result.active) { $('hotspotCredentials').textContent = `网络：${result.ssid || '未提供'}　密码：${result.password || '未提供'}`; $('hotspotCredentials').hidden = false; }
      const resultVerified = !result.changing && (action === 'stop' ? result.active === false && !result.broadcasting : result.active === true);
      message('hotspotMessage', !resultVerified ? '操作请求已返回，当前结果暂未确认。' :
        action === 'start' ? '热点已开启。' : action === 'stop' ? '热点已关闭，终端会尝试自动连接已保存的 Wi-Fi。' : '');
    } catch (error) { message('hotspotMessage', error.message || '热点操作失败。', true); }
    finally { hotspotGeneration += 1; hotspotBusy = false; await refreshHotspot(); }
  }
  function renderHotspotStatus(state) {
    const known = !state.changing && (state.supported === false || typeof state.active === 'boolean');
    const broadcasting = state.broadcasting ?? state.active;
    const hotspotStatus = state.active ? '已开启' : broadcasting ? '热点已开启，接入恢复中' : '已关闭';
    const status = state.supported ? [hotspotStatus, state.interface, state.ssid].filter(Boolean).join(' · ') : '此设备不支持维护热点';
    $('hotspotStatus').textContent = known ? status : '当前热点状态暂未确认';
    const notice = $('hotspotNotice');
    notice.textContent = state.changing ? '网络正在切换，等待终端确认。' : state.error || '';
    notice.hidden = !notice.textContent;
    const select = $('hotspotInterface');
    const prior = select.value;
    const available = known ? (state.interfaces || []).filter(iface => iface.ap && !['unmanaged', 'unavailable'].includes(iface.state)) : [];
    select.replaceChildren(...available.map(iface => {
      const option = new Option(iface.name, iface.name);
      option.dataset.inUse = String(!!iface.state?.startsWith('connected') || !!iface.state?.startsWith('connecting'));
      return option;
    }));
    if (available.some(iface => iface.name === prior)) select.value = prior;
    else if (available.some(iface => iface.name === state.interface)) select.value = state.interface;
    const blocked = !known || !state.supported || !caps.manage || hotspotBusy;
    $('startHotspot').disabled = blocked || networkChangePending() || !!broadcasting || !available.length;
    $('stopHotspot').disabled = blocked || networkChangePending() || !broadcasting;
    $('revealHotspot').disabled = blocked || !state.active || !available.length;
    if (!known || !state.active) { $('hotspotCredentials').textContent = ''; $('hotspotCredentials').hidden = true; }
  }
  async function refreshHotspot() {
    if (hotspotReadPending === hotspotGeneration) return;
    const generation = ++hotspotGeneration;
    hotspotReadPending = generation;
    try {
      const state = await request('network/hotspot', { signal: AbortSignal.timeout(8000) });
      if (generation === hotspotGeneration) renderHotspotStatus(state);
    }
    catch (error) {
      if (generation === hotspotGeneration) renderHotspotStatus({ error: error.message || '无法读取热点状态。' });
    } finally {
      if (hotspotReadPending === generation) hotspotReadPending = null;
    }
  }
  $('startHotspot').addEventListener('click', () => hotspotAction('start'));
  $('stopHotspot').addEventListener('click', () => hotspotAction('stop'));
  $('revealHotspot').addEventListener('click', () => hotspotAction('credentials'));

  function remotePageVisible() { return caps.input && activePage === 'remote' && document.visibilityState === 'visible'; }
  function realtimeActive() { return !!rfb && realtimeMode && remotePageVisible(); }
  function syncRemoteDisplay(visible) {
    $('remoteMode').textContent = realtimeMode ? '切换截图模式' : '切换实时桌面';
    $('refreshScreen').hidden = realtimeMode;
    if (!realtimeMode) $('remoteHelp').textContent = '截图会自动刷新，画面支持点击、拖动和滚轮操作。';
    if (visible && realtimeMode) {
      syncScreenshotPolling();
      startDesktop();
    } else {
      stopDesktop();
      syncScreenshotPolling();
    }
  }
  function clearRFBScreen() { $('desktopMount').replaceChildren(); $('desktopMount').hidden = true; remoteFrame.classList.remove('is-live'); remoteFrame.style.removeProperty('--desktop-ratio'); }
  function stopDesktop() {
    clearTimeout(desktopRetry); desktopRetry = null; desktopAttempts = 0;
    desktopGeneration += 1;
    if (rfb) { const old = rfb; rfb = null; try { old.disconnect(); } catch (_) {} }
    clearRFBScreen();
  }
  function retryRealtime(reason) {
    if (!remotePageVisible() || !realtimeMode) return;
    $('remotePlaceholder').hidden = false;
    $('remotePlaceholder').textContent = '实时桌面连接已断开。';
    $('retryDesktop').hidden = false;
    message('remoteStatus', reason, true);
    if (desktopAttempts < 3 && !desktopRetry) {
      desktopRetry = setTimeout(() => { desktopRetry = null; startDesktop(); }, 1000 * 2 ** desktopAttempts++);
    }
  }
  async function startDesktop() {
    if (!remotePageVisible() || !realtimeMode || rfb) return;
    clearTimeout(desktopRetry); desktopRetry = null;
    const generation = ++desktopGeneration;
    $('desktopMount').hidden = false; remoteFrame.classList.add('is-live'); $('remotePlaceholder').hidden = false; $('remotePlaceholder').textContent = '正在连接实时桌面…';
    $('refreshScreen').hidden = true; $('retryDesktop').hidden = true;
    message('remoteStatus', '正在连接…');
    try {
      rfbModulePromise ||= import('./novnc/core/rfb.js');
      const [{ default: RFB }, keyboard] = await Promise.all([
        rfbModulePromise,
        request('remote/keyboard-state', { signal: AbortSignal.timeout(2500) }).catch(() => ({})),
      ]);
      if (generation !== desktopGeneration || !remotePageVisible() || !realtimeMode) return;
      const ws = new URL('api/v1/terminal/remote/desktop', location.href);
      ws.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
      const client = new RFB($('desktopMount'), ws.href, {
        nativeCursor: true, wsProtocols: ['binary', 'screen-input.' + pointerSession],
        remoteCapsLock: keyboard.capsLock, syncPhysicalShift: true,
      });
      rfb = client; client.scaleViewport = true; client.resizeSession = false;
      client.addEventListener('connect', () => { if (rfb === client) { desktopAttempts = 0; $('remotePlaceholder').hidden = true; $('remoteHelp').textContent = '实时画面，支持鼠标、键盘、触控和滚轮。离开本页自动断开。'; message('remoteStatus', '实时桌面已连接。'); } });
      client.addEventListener('disconnect', (event) => {
        if (rfb !== client) return;
        rfb = null; clearRFBScreen();
        retryRealtime(event.detail?.clean ? '实时桌面连接已关闭。' : '实时桌面连接中断。');
      });
      client.addEventListener('credentialsrequired', () => message('remoteStatus', '远程桌面需要凭据，暂时无法连接。', true));
      client.addEventListener('securityfailure', (event) => message('remoteStatus', event.detail?.reason || '远程桌面安全协商失败。', true));
    } catch (error) {
      if (generation !== desktopGeneration || !remotePageVisible() || !realtimeMode) return;
      clearRFBScreen();
      rfbModulePromise = null;
      retryRealtime(error.message || '实时桌面连接失败。');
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
    realtimeMode = !realtimeMode;
    localStorage.setItem(pageKey + ':remote-mode', realtimeMode ? 'desktop' : 'screenshot');
    if (realtimeMode) $('remoteHelp').textContent = '连接实时桌面，支持鼠标、键盘、触控和滚轮。';
    message('remoteStatus', '');
    $('retryDesktop').hidden = true;
    releaseRemotePointer(); syncRemoteDisplay(true);
  });
  $('retryDesktop').addEventListener('click', () => {
    if (realtimeMode) { stopDesktop(); startDesktop(); }
    else { stopScreenshotInput(false); screenshotInputAttempts = 0; connectScreenshotInput(); }
  });
  function syncScreenshotPolling() {
    clearTimeout(screenshotTimer); screenshotTimer = null;
    const visible = !realtimeMode && remotePageVisible();
    $('screenshotStatus').hidden = !visible;
    if (!visible) {
      stopScreenshotInput();
      if (!realtimeMode) message('remoteStatus', '');
      screenshotController?.abort();
      screenshotController = null;
      $('refreshScreen').disabled = false;
      if (screenshotUrl) URL.revokeObjectURL(screenshotUrl);
      screenshotUrl = null; lastScreenshotAt = 0; screenshotNotBefore = 0;
      $('remoteImage').removeAttribute('src'); $('remoteImage').hidden = true;
      message('screenshotStatus', '');
      return;
    }
    connectScreenshotInput();
    if (!screenshotController) screenshotTimer = setTimeout(refreshScreenshot, Math.max(0, 5000 - (Date.now() - lastScreenshotAt)));
  }
  function refreshAfterRemoteAction() {
    if (realtimeMode || !remotePageVisible()) return;
    screenshotNotBefore = Date.now() + 500;
    if (screenshotController) return;
    if (screenshotTimer) clearTimeout(screenshotTimer);
    screenshotTimer = setTimeout(refreshScreenshot, Math.max(0, screenshotNotBefore - Date.now()));
  }
  function screenshotReceiptTime() {
    return new Date(lastScreenshotAt).toLocaleTimeString('zh-CN', { hour12: false });
  }
  function showScreenshotStatus(text, error = false) {
    const frame = screenshotUrl ? `当前显示上一帧（接收于 ${screenshotReceiptTime()}）` : '尚未收到画面';
    message('screenshotStatus', `${text}，${frame}。`, error);
    if (!screenshotUrl) {
      $('remotePlaceholder').textContent = error ? '暂无可显示的截图' : '正在获取截图…';
      $('remotePlaceholder').hidden = false;
    }
  }
  async function refreshScreenshot() {
    if (realtimeMode || !remotePageVisible() || screenshotController) return;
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
    $('refreshScreen').disabled = true;
    showScreenshotStatus('正在刷新');
    const controller = new AbortController();
    screenshotController = controller;
    const timeoutError = new DOMException('截图刷新超时', 'TimeoutError');
    const timeout = setTimeout(() => controller.abort(timeoutError), 10000);
    let next;
    try {
      const response = await fetch('api/v1/terminal/remote/screen', { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
      if (!response.ok) {
        const detail = { 401: '登录已失效', 403: '当前账号没有截图权限', 429: '截图请求过于频繁', 504: '终端截屏超时' };
        throw new Error(detail[response.status] || `截图读取失败（HTTP ${response.status}）`);
      }
      const geometry = { width: Number(response.headers.get('X-Screen-Width')) || 0, height: Number(response.headers.get('X-Screen-Height')) || 0 };
      const blob = await response.blob();
      if (blob.size > 5 * 1024 * 1024) throw new Error('画面文件过大，已停止加载');
      if (screenshotController !== controller) return;
      next = URL.createObjectURL(blob);
      const candidate = new Image();
      candidate.src = next;
      await candidate.decode().catch(() => { throw new Error('截图无法解码'); });
      if (screenshotController !== controller || realtimeMode || !remotePageVisible()) return;
      if (controller.signal.aborted) throw controller.signal.reason;
      const image = $('remoteImage');
      candidate.id = image.id;
      candidate.alt = image.alt;
      image.replaceWith(candidate);
      if (screenshotUrl) URL.revokeObjectURL(screenshotUrl);
      screenshotUrl = next;
      next = undefined;
      screenGeometry = geometry; lastScreenshotAt = Date.now();
      $('remotePlaceholder').hidden = true;
      message('screenshotStatus', `当前画面接收于 ${screenshotReceiptTime()}。`);
    } catch (error) {
      if (screenshotController === controller && !realtimeMode && remotePageVisible()) {
        const detail = controller.signal.reason === timeoutError ? timeoutError.message :
          (error instanceof TypeError ? '截图读取失败' : error.message || '截图读取失败');
        showScreenshotStatus(detail, true);
      }
    } finally {
      clearTimeout(timeout);
      if (next) URL.revokeObjectURL(next);
      if (screenshotController === controller) {
        screenshotController = null;
        $('refreshScreen').disabled = false;
        clearTimeout(screenshotTimer);
        if (!realtimeMode && remotePageVisible()) screenshotTimer = setTimeout(refreshScreenshot, screenshotNotBefore ? Math.max(0, screenshotNotBefore - Date.now()) : 5000);
      }
    }
  }
  $('refreshScreen').addEventListener('click', () => { if (realtimeMode) return; if (screenshotTimer) clearTimeout(screenshotTimer); refreshScreenshot(); });
  function pointerPosition(event, clamp = false) {
    const image = $('remoteImage'); if (image.hidden) return null;
    const rect = image.getBoundingClientRect();
    if (!rect.width || !rect.height || !image.naturalWidth || !image.naturalHeight) return null;
    // The image box also contains the black margins in fullscreen.
    const scale = Math.min(rect.width / image.naturalWidth, rect.height / image.naturalHeight);
    const width = image.naturalWidth * scale, height = image.naturalHeight * scale;
    const left = rect.left + (rect.width - width) / 2, top = rect.top + (rect.height - height) / 2;
    if (!clamp && (event.clientX < left || event.clientX >= left + width || event.clientY < top || event.clientY >= top + height)) return null;
    const sourceWidth = screenGeometry.width || image.naturalWidth; const sourceHeight = screenGeometry.height || image.naturalHeight;
    const x = Math.max(0, Math.min(sourceWidth - 1, Math.round((event.clientX - left) / width * sourceWidth)));
    const y = Math.max(0, Math.min(sourceHeight - 1, Math.round((event.clientY - top) / height * sourceHeight)));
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
    const focused = document.activeElement;
    if (event.pointerType !== 'mouse' || !remotePageVisible() || focused?.matches('input, textarea, select') || focused?.isContentEditable) return;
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
  let remotePasteTimer = null;
  function releaseRemotePasteFocus() {
    clearTimeout(remotePasteTimer); remotePasteTimer = null;
    const target = remotePasteFocus;
    remotePasteFocus = null;
    remotePasteInput.value = '';
    if (document.activeElement === remotePasteInput && remotePageVisible()) {
      (target?.isConnected ? target : remoteFrame).focus({ preventScroll: true });
    }
  }
  remoteFrame.addEventListener('keydown', (event) => {
    if (!remotePageVisible() || event.isComposing) return;
    if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.code === 'KeyV') {
      event.stopImmediatePropagation();
      if (document.activeElement !== remotePasteInput) remotePasteFocus = document.activeElement;
      remotePasteInput.value = '';
      remotePasteInput.focus({ preventScroll: true });
      clearTimeout(remotePasteTimer);
      remotePasteTimer = setTimeout(releaseRemotePasteFocus, 350);
    }
  }, true);
  remoteFrame.addEventListener('keyup', (event) => {
    if (event.code === 'KeyV' && document.activeElement === remotePasteInput) releaseRemotePasteFocus();
  }, true);
  remotePasteInput.addEventListener('paste', async (event) => {
    event.preventDefault();
    event.stopPropagation();
    const text = event.clipboardData?.getData('text/plain') || '';
    releaseRemotePasteFocus();
    if (!text) { message('remoteStatus', '剪贴板中没有可粘贴的文字。', true); return; }
    if (new TextEncoder().encode(text).length > 4096) {
      message('remoteStatus', '粘贴内容超过 4096 字节，请分段粘贴。', true); return;
    }
    try {
      await request('input', {
        method: 'POST', headers: { 'Idempotency-Key': newIdempotencyKey() },
        body: JSON.stringify({ text, session: pointerSession }),
      });
      if (!screenshotInputIssue) message('remoteStatus', '已向远端发送粘贴操作。');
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
    if (screenshotInputIssue) { connectScreenshotInput(); return; }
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
    const names = {
      Control: 'ctrl', Alt: 'alt', Shift: 'shift', Meta: 'super', Enter: 'Return', Esc: 'Escape',
      Backspace: 'BackSpace', ' ': 'space', ArrowLeft: 'Left', ArrowRight: 'Right',
      ArrowUp: 'Up', ArrowDown: 'Down', PageUp: 'Page_Up', PageDown: 'Page_Down',
      CapsLock: 'Caps_Lock', NumLock: 'Num_Lock', ScrollLock: 'Scroll_Lock',
      PrintScreen: 'Print', Pause: 'Pause', ContextMenu: 'Menu',
    };
    const codes = {
      Minus: 'minus', Equal: 'equal', BracketLeft: 'bracketleft', BracketRight: 'bracketright',
      Backslash: 'backslash', Semicolon: 'semicolon', Quote: 'apostrophe', Backquote: 'grave',
      Comma: 'comma', Period: 'period', Slash: 'slash',
      Numpad0: 'KP_Insert', Numpad1: 'KP_End', Numpad2: 'KP_Down', Numpad3: 'KP_Next',
      Numpad4: 'KP_Left', Numpad5: 'KP_Begin', Numpad6: 'KP_Right', Numpad7: 'KP_Home',
      Numpad8: 'KP_Up', Numpad9: 'KP_Prior', NumpadDecimal: 'KP_Delete',
      NumpadDivide: 'KP_Divide', NumpadMultiply: 'KP_Multiply', NumpadSubtract: 'KP_Subtract',
      NumpadAdd: 'KP_Add', NumpadEnter: 'KP_Enter', NumpadEqual: 'KP_Equal', NumpadComma: 'KP_Separator',
    };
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
    if (remoteKeysHeld.has(code) || event.repeat || screenshotInputIssue) return;
    for (const [mod, pressed] of [['ctrl', event.ctrlKey], ['alt', event.altKey], ['shift', event.shiftKey], ['super', event.metaKey]]) {
      if (pressed && mod !== key && ![...remoteKeysHeld.values()].includes(mod)) {
        remoteKeysHeld.set('modifier:' + mod, mod);
        remoteAction({ action: 'keyboard', phase: 'down', key: mod });
      }
    }
    const alreadyHeld = [...remoteKeysHeld.values()].includes(key);
    remoteKeysHeld.set(code, key);
    if (!alreadyHeld) {
      const body = { action: 'keyboard', phase: 'down', key };
      if (key === 'Caps_Lock') screenshotCapsLock = null;
      if (/^[a-z]$/.test(key) && ![...remoteKeysHeld.values()].includes('Caps_Lock')) {
        const state = event.getModifierState('CapsLock');
        if (state !== screenshotCapsLock) {
          body.capsLock = state;
          screenshotCapsLock = state;
        }
      }
      remoteAction(body);
    }
  });
  remoteFrame.addEventListener('keyup', (event) => {
    if (realtimeMode || !remotePageVisible()) return;
    const code = event.code || event.key;
    const key = remoteKeysHeld.get(code) || screenshotKeyboardKey(event);
    if (!key) return;
    event.preventDefault();
    if (key === 'Print' && !remoteKeysHeld.has(code)) {
      // Windows can deliver PrintScreen to the browser only on release.
      remoteAction({ action: 'keyboard', phase: 'down', key });
    }
    remoteKeysHeld.delete(code);
    if (['ctrl', 'alt', 'shift', 'super'].includes(key)) remoteKeysHeld.delete('modifier:' + key);
    if (![...remoteKeysHeld.values()].includes(key)) remoteAction({ action: 'keyboard', phase: 'up', key });
  });
  function releaseScreenshotInput() {
    releaseRemotePointer(); remoteKeysHeld.clear();
    screenshotCapsLock = null;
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
  function screenshotInputFailed(reason) {
    stopScreenshotInput(false);
    if (realtimeMode || !remotePageVisible()) return;
    screenshotInputIssue = reason;
    $('retryDesktop').hidden = false;
    message('remoteStatus', reason, true);
    if (screenshotInputAttempts < 3) {
      screenshotInputRetry = setTimeout(() => {
        screenshotInputRetry = null;
        connectScreenshotInput();
      }, 1000 * 2 ** screenshotInputAttempts++);
    }
  }
  function connectScreenshotInput() {
    if (realtimeMode || !remotePageVisible() || remoteInputSocket || screenshotInputRetry) return;
    const url = new URL('api/v1/terminal/remote/input-stream', location.href);
    url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = new WebSocket(url); remoteInputSocket = socket;
    let openingSequence = null;
    const connectionTimeout = setTimeout(() => { if (socket.readyState === WebSocket.CONNECTING) socket.close(); }, 5000);
    socket.addEventListener('open', () => {
      clearTimeout(connectionTimeout);
      if (remoteInputSocket !== socket) { socket.close(); return; }
      openingSequence = ++remoteInputSequence;
      remoteInputPending.set(openingSequence, { changed: false, sentAt: Date.now() });
      socket.send(JSON.stringify({ action: 'heartbeat', session: pointerSession, sequence: openingSequence }));
      remoteInputHeartbeat = setInterval(() => {
        if ([...remoteInputPending.values()].some(item => Date.now() - item.sentAt > 8000)) {
          screenshotInputFailed('键鼠输入确认超时，正在恢复连接。'); return;
        }
        if (remoteInputReady) remoteAction({ action: 'heartbeat' });
      }, 1500);
      flushRemoteInputQueue();
    });
    socket.addEventListener('message', (event) => {
      if (remoteInputSocket !== socket) return;
      let ack;
      try { ack = JSON.parse(event.data); } catch { screenshotInputFailed('键鼠输入响应无效，正在恢复连接。'); return; }
      if (ack.error) { screenshotInputFailed(ack.error); return; }
      const pending = remoteInputPending.get(ack.sequence);
      remoteInputPending.delete(ack.sequence);
      if (!remoteInputReady && openingSequence !== null && ack.sequence === openingSequence && ack.sent) {
        remoteInputReady = true;
        if (screenshotInputIssue) message('remoteStatus', '截图键鼠已重新连接。');
        screenshotInputAttempts = 0; screenshotInputIssue = ''; $('retryDesktop').hidden = true;
        flushRemoteInputQueue();
      }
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
      screenshotInputFailed('截图键鼠连接已断开。');
    });
    socket.addEventListener('error', () => {
      if (remoteInputSocket === socket) screenshotInputFailed('无法连接截图键鼠，画面仍可查看。');
    });
  }
  function stopScreenshotInput(reset = true) {
    if (remoteInputHeartbeat) clearInterval(remoteInputHeartbeat); remoteInputHeartbeat = null;
    clearTimeout(screenshotInputRetry); screenshotInputRetry = null;
    if (reset) {
      screenshotInputIssue = ''; screenshotInputAttempts = 0;
      if (!realtimeMode) $('retryDesktop').hidden = true;
    }
    const socket = remoteInputSocket; remoteInputSocket = null;
    remoteInputReady = false;
    remoteQueue.length = 0; remoteInputPending.clear(); remoteInputChanged = false;
    remoteKeysHeld.clear();
    screenshotCapsLock = null;
    // Closing the ordered transport releases every owned key and pointer on the
    // server. Drop uncertain queued edges instead of replaying them later.
    releaseRemotePointer(false);
    if (socket) socket.close();
  }
  function flushRemoteInputQueue() {
    const socket = remoteInputSocket;
    if (socket?.readyState !== WebSocket.OPEN || !remoteInputReady) return;
    if (socket.bufferedAmount > 64 * 1024 || remoteInputPending.size + remoteQueue.length > 128) {
      screenshotInputFailed('键鼠输入积压，正在恢复连接。'); return;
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
    if (screenshotInputIssue) { connectScreenshotInput(); return; }
    body = { ...body, session: pointerSession };
    if (body.action === 'pointer' && body.phase === 'move') body.dragging = !!activePointer;
    if (body.action === 'pointer' && body.phase === 'move' && remoteQueue.at(-1)?.action === 'pointer' && remoteQueue.at(-1)?.phase === 'move') remoteQueue[remoteQueue.length - 1] = body;
    else remoteQueue.push(body);
    if (remoteQueue.length > 128) { screenshotInputFailed('键鼠输入积压，正在恢复连接。'); return; }
    connectScreenshotInput(); flushRemoteInputQueue();
  }
  document.addEventListener('visibilitychange', () => { syncAgentStatusPolling(true); syncNetworkPolling(true); syncUpdatePolling(); syncRemoteDisplay(remotePageVisible()); });

  load();
})();

(() => {
  const toggle = document.getElementById('themeToggle');
  if (!toggle) return;
  const root = document.documentElement;
  const syncLabel = () => {
    const isDark = root.dataset.theme === 'dark';
    const label = isDark ? '切换为浅色主题' : '切换为深色主题';
    toggle.setAttribute('aria-label', label);
    toggle.setAttribute('title', label);
    toggle.setAttribute('aria-pressed', String(isDark));
  };
  syncLabel();
  const systemTheme = window.matchMedia('(prefers-color-scheme: dark)');
  systemTheme.addEventListener?.('change', (event) => {
    try {
      const saved = localStorage.getItem('terminal-control.theme');
      if (saved === 'light' || saved === 'dark') return;
    } catch {}
    root.dataset.theme = event.matches ? 'dark' : 'light';
    syncLabel();
  });
  toggle.addEventListener('click', () => {
    const next = root.dataset.theme === 'dark' ? 'light' : 'dark';
    root.dataset.theme = next;
    try { localStorage.setItem('terminal-control.theme', next); } catch {}
    syncLabel();
  });
})();
