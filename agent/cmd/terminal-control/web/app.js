(() => {
  'use strict';

  const $ = (id) => document.getElementById(id);
  const platform = location.pathname.startsWith('/terminal-config/');
  const jobKey = 'screen-terminal-cache-job:' + location.pathname;
  const agentJobKey = 'screen-terminal-agent-job:' + location.pathname;
  localStorage.removeItem('screen-terminal-control-token');

  let caps = { read: true, manage: true, input: true };
  let activePage = 'screen';
  let agentStatusTimer = null;
  let agentStatusGeneration = 0;
  let agentStatusInFlight = false;
  let agentStatusAbortController = null;
  const pageInfo = {
    screen: { title: '大屏设置', description: '管理当前大屏启动页面与设备信息。' },
    input: { title: '文字输入', description: '向大屏当前选中的页面控件发送文字或按键。' },
    maintenance: { title: '设备维护', description: '维护浏览器资源缓存与运维平台连接。' },
  };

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

    for (const button of document.querySelectorAll('.nav-item')) {
      const allowed = button.dataset.page === 'screen' ||
        (button.dataset.page === 'input' && caps.input) ||
        (button.dataset.page === 'maintenance' && caps.manage);
      setVisible(button, allowed);
    }
  }

  function activatePage(name) {
    const section = $(`page-${name}`);
    const allowed = name === 'screen' ||
      (name === 'input' && caps.input) ||
      (name === 'maintenance' && caps.manage);
    if (!section || !pageInfo[name] || !allowed) return;
    activePage = name;
    section.hidden = false;
    for (const page of document.querySelectorAll('.page-section')) page.hidden = page !== section;
    for (const button of document.querySelectorAll('.nav-item')) {
      if (button.dataset.page === name) button.setAttribute('aria-current', 'page');
      else button.removeAttribute('aria-current');
    }
    $('pageTitle').textContent = pageInfo[name].title;
    $('pageDescription').textContent = pageInfo[name].description;
    syncAgentStatusPolling(name === 'maintenance');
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
    const agentVersion = info.agentVersion || '未提供';
    $('sideIp').textContent = ip;
    $('mobileIp').textContent = ip;
    $('topIp').textContent = ip;
    $('sideHostname').textContent = hostname;
    $('topHostname').textContent = hostname;
    $('sideVersion').textContent = terminalVersion;
    updateDetailList('deviceDetails', [
      ['设备 IP', ip], ['主机名', hostname], ['终端版本', terminalVersion], ['Agent 版本', agentVersion],
    ]);
    updateDetailList('versionDetails', [
      ['终端系统', terminalVersion], ['Agent', agentVersion],
      ['安装来源', info.installMode || '未提供'], ['构建提交', info.commit || '未提供'],
    ]);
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
    try {
      if (platform) caps = await request('capabilities');
      configurePermissions();
      const firstPage = caps.manage ? 'screen' : (caps.input ? 'input' : 'screen');
      activatePage(firstPage);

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
    button.disabled = true;
    try {
      await request('input', {
        method: 'POST',
        headers: { 'Idempotency-Key': newIdempotencyKey() },
        body: JSON.stringify({ text: $('inputText').value }),
      });
      message('inputStatus', '文字已发送到大屏。');
      $('inputText').value = '';
    } catch (error) {
      message('inputStatus', error.message, true);
    } finally {
      button.disabled = false;
    }
  });

  async function sendKey(action) {
    const button = action === 'enter' ? $('sendEnter') : $('clearInput');
    button.disabled = true;
    try {
      await request('input', {
        method: 'POST',
        headers: { 'Idempotency-Key': newIdempotencyKey() },
        body: JSON.stringify({ action }),
      });
      message('inputStatus', action === 'enter' ? '已发送回车。' : '已清空当前输入框。');
    } catch (error) {
      message('inputStatus', error.message, true);
    } finally {
      button.disabled = false;
    }
  }

  $('sendEnter').addEventListener('click', () => sendKey('enter'));
  $('clearInput').addEventListener('click', () => sendKey('clear'));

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

  document.addEventListener('visibilitychange', () => syncAgentStatusPolling(true));

  load();
})();
