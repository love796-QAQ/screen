(() => {
  const endpoint = '/api/v1/admin/headscale/derp';
  function el(tag, text, cls) {
    const n = document.createElement(tag);
    if (text != null) n.textContent = text;
    if (cls) n.className = cls;
    return n;
  }
  function btn(label, action, cls) {
    const n = el('button', label, cls);
    n.type = 'button';
    n.onclick = action;
    return n;
  }
  window.loadHeadscaleDERP = async function () {
    const panel = document.getElementById('headscaleDERP');
    if (!panel || !isPlatformAdmin()) return;
    panel.classList.add('net-card', 'derp-card');
    panel.replaceChildren(el('p', '正在读取中继配置…'));
    const checks = new Map();
    function render(state) {
      if (!panel.isConnected || !isPlatformAdmin()) return;
      const active = state.active || [], inactive = [...(state.inactive || [])];
      const builtin = state.builtin;
      if (builtin && ![...active, ...inactive].some(r => r.id === builtin.id)) inactive.push(builtin);
      const internal = r => !!builtin && r.id === builtin.id;
      const head = el('header', null, 'management-detail-head');
      const intro = el('div');
      intro.append(el('h3', 'DERP 中继'), el('p', '设备无法直连时通过中继通信。启用新中继后，至少等待 60 秒并确认客户端已迁移，再停用旧中继。'));
      head.append(intro);
      const feedback = el('div', '', 'derp-feedback');
      feedback.setAttribute('role', 'status');
      panel.replaceChildren(head);
      if (!state.enabled) {
        panel.append(el('p', '尚未配置共享中继文件，请检查部署配置。'));
        return;
      }
      async function submit(action, values = {}, dialog = null) {
        const controls = [...panel.querySelectorAll('button'), ...(dialog ? dialog.querySelectorAll('button,input') : [])].filter(c => !c.disabled);
        controls.forEach(c => c.disabled = true);
        if (dialog) dialog.dataset.busy = 'true';
        feedback.textContent = action === 'probe' ? '正在检测 DERP 服务和 STUN…' : '正在保存中继配置…';
        const error = dialog?.querySelector('[role=status]');
        if (error) error.textContent = '';
        try {
          const result = await api(endpoint, {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({revision:state.revision, action, ...values})});
          if (action === 'probe' || action === 'enable') checks.set(result.checkedId ?? values.id, true);
          else checks.clear();
          if (dialog) dialog.close();
          render(result);
        } catch (e) {
          const message = e.message || '操作失败，请刷新后重试。';
          if (action === 'probe') {
            checks.delete(values.id);
            render(state);
            panel.querySelector('.derp-feedback').textContent = message;
          } else feedback.textContent = message;
          if (error) error.textContent = message;
          controls.forEach(c => c.disabled = false);
        } finally {
          if (dialog) delete dialog.dataset.busy;
        }
      }
      function edit(r) {
        const dialog = el('dialog', null, 'net-dialog derp-dialog modal-shell');
        const form = el('form', null, 'modal-form');
        const head = el('header', null, 'modal-head'), body = el('div', null, 'modal-body');
        const title = el('h2', r ? '编辑外部中继' : '添加外部中继');
        const fields = {};
        head.append(title, el('p', '保存后中继保持停用，可先检测再启用。'));
        for (const [key, label, initial] of [['name','中继名称',''],['host','服务器域名',''],['derpPort','DERP TCP 端口',443],['stunPort','STUN UDP 端口',3478]]) {
          const field = el('label', label);
          const input = el('input');
          input.required = true;
          input.value = r?.[key] ?? initial;
          if (typeof initial === 'number') {
            input.type = 'number'; input.min = '1'; input.max = '65535'; input.step = '1';
          } else {
            input.maxLength = key === 'name' ? 120 : 253;
            input.placeholder = key === 'name' ? '例如：北京中继' : 'derp.example.com';
          }
          fields[key] = input;
          field.append(input); body.append(field);
        }
        const status = el('div', '', 'derp-feedback'); status.setAttribute('role','status');
        const actions = el('div', null, 'management-action-row');
        actions.append(btn('取消', () => dialog.close()));
        const save = el('button', '保存', 'primary'); save.type = 'submit'; actions.append(save);
        body.append(status); actions.classList.add('form-actions'); form.append(head,body,actions);
        form.onsubmit = e => {
          e.preventDefault();
          const region = {id:r?.id ?? 0, name:fields.name.value.trim(), host:fields.host.value.trim().toLowerCase(), derpPort:fields.derpPort.valueAsNumber, stunPort:fields.stunPort.valueAsNumber};
          if (!region.name || !region.host.includes('.') || /[\s/:]/.test(region.host)) {
            status.textContent = '请填写名称和完整域名，域名无需协议或端口。'; return;
          }
          submit('save', {regions:[region]}, dialog);
        };
        dialog.append(form);
        dialog.addEventListener('cancel', e => { if (dialog.dataset.busy) e.preventDefault(); });
        dialog.addEventListener('close', () => dialog.remove(), {once:true});
        document.body.append(dialog); dialog.showModal();
      }
      head.append(btn('添加外部中继', () => edit(), 'primary'));
      const scroll = el('div', null, 'table-scroll');
      const table = el('table');
      const row = table.createTHead().insertRow();
      for (const label of ['中继','服务器','状态','连通性检测','操作']) row.append(el('th', label));
      const body = table.createTBody();
      for (const r of [...active, ...inactive]) {
        const on = active.some(x => x.id === r.id);
        const tr = body.insertRow();
        const name = tr.insertCell();
        name.append(el('strong', internal(r) ? '内置中继' : r.name), el('small', internal(r) ? 'Headscale' : '外部中继'));
        const host = tr.insertCell();
        host.append(el('span', r.host), el('small', 'DERP ' + r.derpPort + ' / TCP · STUN ' + r.stunPort + ' / UDP'));
        tr.insertCell().append(el('span', on ? '已启用' : '已停用', 'net-tag' + (on ? ' good' : '')));
        const result = tr.insertCell();
        const check = checks.get(r.id);
        if (check) {
          result.append(el('span', 'DERP 服务响应正常'), el('small', 'STUN：通过'));
        } else result.append(el('small', '尚未检测'));
        const actions = tr.insertCell();
        const group = el('div', null, 'derp-actions');
        group.append(btn('检测', () => submit('probe', {id:r.id})));
        const toggle = btn(on ? '停用' : '启用', async () => {
          if (on) {
            if (active.length <= 1) return;
            if (await askConfirm('停用中继','停用“'+r.name+'”前，请确认替代中继可用，且没有会话正在使用此中继。','确认停用',true)) submit('disable', {id:r.id, confirmed:true});
          } else submit('enable', {id:r.id});
        });
        if (on && active.length <= 1) { toggle.disabled = true; toggle.title = '必须保留至少一个启用的中继'; }
        toggle.className = 'relay-toggle';
        toggle.setAttribute('role','switch');
        toggle.setAttribute('aria-checked',String(on));
        toggle.setAttribute('aria-label',toggle.textContent + (internal(r) ? '内置中继' : r.name));
        toggle.textContent = '';
        tr.cells[2].prepend(toggle);
        if (!on && !internal(r)) {
          group.append(btn('编辑', () => edit(r)), btn('删除', async () => {
            if (await askConfirm('删除中继','确认删除已停用的外部中继“'+r.name+'”？','确认删除',true)) submit('delete', {id:r.id});
          }, 'management-danger'));
        }
        actions.append(group);
      }
      scroll.append(table); panel.append(scroll, el('p', '检测由管理端发起，结果不能代表客户端网络的实际连通性。', 'derp-note'), feedback);
    }
    try { render(await api(endpoint)); }
    catch (e) { panel.replaceChildren(el('p', e.message || '读取中继配置失败')); }
  };
})();
