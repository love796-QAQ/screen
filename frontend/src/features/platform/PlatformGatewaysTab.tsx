import * as React from 'react';
import { ArrowUpCircle, Link2, Plus, RefreshCw, Server, Settings, Trash2, Unlink, X } from 'lucide-react';
import { useQuery } from '@tanstack/react-query';
import { useAuth } from '@/context/AuthContext';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { isGatewaySubnet } from '@/lib/mesh';
import { departmentOptionLabel, isDepartmentAssignable } from '@/lib/org-helpers';
import type { AgentUpdateStatus, Department, Gateway, GatewayTerminalInfo, GatewayTerminalUpdateStatus } from '@/types/api';
import { Badge, Card, EmptyState, Spinner } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Field, Input, Select } from '@/components/ui/FormControls';

const ACTIVE_APP_UPDATE_STATUSES = new Set([
  'running',
  'queued',
  'checking',
  'downloading',
  'installing',
  'verifying',
  'recovering',
  'applying',
  'rolling_back',
]);

const subnetError = '请输入私有 IPv4 网段，如 192.168.1.0/24';

function CidrChipsInput({
  values,
  onChange,
}: {
  values: string[];
  onChange: (next: string[]) => void;
}) {
  const [draft, setDraft] = React.useState('');
  const [err, setErr] = React.useState('');

  const add = () => {
    const v = draft.trim();
    if (!v) return;
    if (!isGatewaySubnet(v)) {
      setErr(subnetError);
      return;
    }
    if (!values.includes(v)) onChange([...values, v]);
    setDraft('');
    setErr('');
  };

  return (
    <div className="space-y-2">
      <div className="flex gap-2">
        <Input
          name="networkDraft"
          value={draft}
          onChange={(e) => {
            setDraft(e.target.value);
            setErr('');
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              add();
            }
          }}
          placeholder="如 192.168.1.0/24，回车添加"
          className="tabular-mono"
        />
        <Button type="button" variant="secondary" size="sm" onClick={add} className="h-9 shrink-0">
          <Plus className="h-3.5 w-3.5" />
          添加
        </Button>
      </div>
      {err && <p className="text-[11px] text-rose-600 dark:text-rose-400">{err}</p>}
      {values.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {values.map((cidr) => (
            <span
              key={cidr}
              className="inline-flex items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2 py-0.5 tabular-mono text-xs"
            >
              {cidr}{!isGatewaySubnet(cidr) && '（不广播）'}
              <button
                type="button"
                aria-label={`移除 ${cidr}`}
                onClick={() => onChange(values.filter((v) => v !== cidr))}
                className="text-[var(--text-muted)] hover:text-rose-600 cursor-pointer"
              >
                <X className="h-3 w-3" />
              </button>
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

function versionLabel(version?: string) {
  return version ? 'v' + version.replace(/^v/, '') : '—';
}

function agentCheckLabel(s: AgentUpdateStatus) {
  if (!s.supported) return '当前 Agent 不支持独立升级';
  if (s.result === 'running') return '正在升级';
  if (!s.latest) return '当前架构暂无已发布的升级包';
  if (s.available) return '发现新版本';
  if (!s.version) return '未获取到当前版本';
  if (s.version === s.latest) return '已是最新版本';
  return s.version.localeCompare(s.latest, 'en', { numeric: true }) > 0
    ? '当前版本高于已发布版本'
    : '当前版本不满足升级条件';
}

function GatewayUpdatePanel({ gateway }: { gateway: Gateway }) {
  const toast = useToast();
  const confirm = useConfirm();
  const [termInfo, setTermInfo] = React.useState<GatewayTerminalInfo | null>(null);
  const [appStatus, setAppStatus] = React.useState<GatewayTerminalUpdateStatus | null>(null);
  const [appBusy, setAppBusy] = React.useState(false);

  const [agentStatus, setAgentStatus] = React.useState<AgentUpdateStatus | null>(null);
  const [agentBusy, setAgentBusy] = React.useState(false);

  const [agentNotice, setAgentNotice] = React.useState('');
  const agentURL = '/api/v1/admin/agent-update?gateway=' + encodeURIComponent(gateway.gatewayId);
  const active = React.useRef(true);
  React.useEffect(() => {
    active.current = true;
    return () => { active.current = false; };
  }, []);
  const online = gateway.status === 'online' || Boolean(gateway.connected);

  const pollAppUpdate = React.useCallback(async () => {
    const deadline = Date.now() + 20 * 60 * 1000;
    setAppBusy(true);
    try {
      while (active.current && Date.now() < deadline) {
        const res = await apiJSON<GatewayTerminalUpdateStatus>(
          `/api/v1/terminal-config/${encodeURIComponent(gateway.gatewayId)}/api/v1/terminal/updates`,
          { timeoutMs: 8000 },
        );
        setAppStatus(res);
        if (!res.status || !ACTIVE_APP_UPDATE_STATUSES.has(res.status)) return;

        await new Promise((r) => setTimeout(r, 1000));
      }
      if (active.current) toast.info('等待应用更新超时，请重新检查');
    } catch (err) {
      toast.error(getErrorMessage(err, '读取应用更新状态失败'));
    } finally {
      setAppBusy(false);
    }
  }, [gateway.gatewayId, toast]);

  const checkAppUpdate = async () => {
    setAppStatus(null);
    setAppBusy(true);
    try {
      const [info] = await Promise.allSettled([
        apiJSON<GatewayTerminalInfo>(
          `/api/v1/terminal-config/${encodeURIComponent(gateway.gatewayId)}/api/v1/terminal/info`,
          { timeoutMs: 35_000 },
        ),
      ]);
      if (info.status === 'fulfilled') setTermInfo(info.value);
      await apiJSON(
        `/api/v1/terminal-config/${encodeURIComponent(gateway.gatewayId)}/api/v1/terminal/updates/check`,
        { method: 'POST', json: {} },
      );
      await pollAppUpdate();
    } catch (err) {
      toast.error(getErrorMessage(err, '检查应用更新失败'));
    } finally {
      setAppBusy(false);
    }
  };

  const startAppUpdate = async () => {
    if (!appStatus?.availableVersion) return;
    const ok = await confirm({
      title: '远程升级大屏应用',
      message: `确定将网关「${gateway.name || gateway.gatewayId}」的大屏应用升级至 v${appStatus.availableVersion}？升级过程中大屏可能会短暂重启。`,
      confirmLabel: '开始升级',
    });
    if (!ok) return;
    try {
      setAppBusy(true);
      await apiJSON(
        `/api/v1/terminal-config/${encodeURIComponent(gateway.gatewayId)}/api/v1/terminal/updates/start`,
        { method: 'POST', json: { version: appStatus.availableVersion } },
      );
      toast.info('已启动远程升级');
      void pollAppUpdate();
    } catch (err) {
      setAppBusy(false);
      toast.error(getErrorMessage(err, '启动升级失败'));
    }
  };

  const checkAgentUpdate = async () => {
    setAgentBusy(true);
    setAgentNotice('');
    setAgentStatus(null);
    try {
      const res = await apiJSON<AgentUpdateStatus>(agentURL);
      setAgentStatus(res);
      if (res.available) toast.info(agentCheckLabel(res));
    } catch (err) {
      setAgentNotice(getErrorMessage(err, '检查更新失败'));
    } finally {
      setAgentBusy(false);
    }
  };

  const startAgentUpdate = async () => {
    if (!agentStatus?.id) return;
    const ok = await confirm({
      title: '独立升级网关 Agent',
      message: `确定将「${gateway.name || gateway.gatewayId}」的 Agent 升级至 v${agentStatus.latest}？`,
      confirmLabel: '开始升级',
    });
    if (!ok) return;
    setAgentBusy(true);
    setAgentNotice('正在提交升级任务…');
    try {
      await apiJSON(agentURL, { method: 'POST', json: { id: agentStatus.id } });
      setAgentNotice('已提交，等待网关确认…');
      let started = false;
      const deadline = Date.now() + 20 * 60 * 1000;
      while (active.current && Date.now() < deadline) {
        await new Promise((resolve) => setTimeout(resolve, 3000));
        if (!active.current) return;
        try {
          const st = await apiJSON<AgentUpdateStatus>(agentURL, { timeoutMs: 8000 });
          setAgentStatus(st);
          if (st.result === 'running') {
            started = true;
            setAgentNotice('正在升级，请勿断电');
          } else if (st.version === agentStatus.latest) {
            setAgentNotice('升级成功');
            return;
          } else if ((started || st.result !== agentStatus.result) &&
                     (st.result === 'failed' || st.result === 'rolled-back')) {
            setAgentNotice(st.result === 'failed' ? '升级失败' : '升级失败，已自动回退');
            return;
          }
        } catch {
          setAgentNotice('等待网关重新连接…');
        }
      }
      setAgentNotice('未确认升级结果，请重新检查');
    } catch (err) {
      setAgentStatus(null);
      setAgentNotice(getErrorMessage(err, '升级 Agent 失败，请重新检查'));
    } finally {
      setAgentBusy(false);
    }
  };

  if (!online) return <p className="text-xs text-[var(--text-muted)]">网关离线，暂时无法检查更新</p>;
  const busy = agentBusy || appBusy;
  const lastResult = { installed: '安装成功', 'rolled-back': '已自动回退', failed: '升级失败' }[agentStatus?.result || ''];

  return (
    <div className="grid grid-cols-1 gap-2.5 border-t border-[var(--border-subtle)] pt-3 sm:grid-cols-2 text-xs">
      <div className="rounded-lg bg-[var(--bg-surface-subtle)]/50 p-2.5 space-y-2">
        <div className="flex items-center justify-between gap-2">
          <span className="font-medium text-[var(--text-secondary)]">大屏应用更新</span>
          <span className="tabular-mono text-[11px] text-[var(--text-muted)]">
            {versionLabel(appStatus?.currentVersion || termInfo?.terminalVersion || termInfo?.version || gateway.appVersion)}
          </span>
        </div>
        {appStatus && <div role="status" className="text-[11px] text-[var(--text-muted)]">
          {appStatus.availableVersion && <div>已发布 v{appStatus.availableVersion}</div>}
          {appStatus.message || appStatus.status}
        </div>}
        <div className="flex flex-wrap items-center gap-1.5">
          <Button size="xs" variant="secondary" disabled={busy || agentStatus?.result === 'running'} loading={appBusy} onClick={() => void checkAppUpdate()}>
            检查更新
          </Button>
          {appStatus?.available && appStatus.availableVersion && (
            <Button size="xs" variant="primary" disabled={busy || agentStatus?.result === 'running'} onClick={() => void startAppUpdate()}>
              <ArrowUpCircle className="h-3 w-3" />
              升级至 v{appStatus.availableVersion}
            </Button>
          )}
        </div>
      </div>

      <div className="rounded-lg bg-[var(--bg-surface-subtle)]/50 p-2.5 space-y-2">
        <div className="flex items-center justify-between gap-2">
          <span className="font-medium text-[var(--text-secondary)]">网关 Agent 更新</span>
          <span className="tabular-mono text-[11px] text-[var(--text-muted)]">
            {versionLabel(agentStatus?.version || gateway.agentVersion)}
          </span>
        </div>
        <div role="status" className="space-y-1 text-[11px] text-[var(--text-muted)]">
          {agentStatus?.latest && <div>已发布 v{agentStatus.latest}</div>}
          {agentNotice || (agentStatus && agentCheckLabel(agentStatus))}
          {!agentNotice && lastResult && <div>上次升级 · {lastResult}</div>}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Button size="xs" variant="secondary" disabled={busy} loading={agentBusy} onClick={() => void checkAgentUpdate()}>
            检查更新
          </Button>
          {agentStatus?.available && agentStatus.id && agentStatus.supported && agentStatus.result !== 'running' && (
            <Button size="xs" variant="primary" disabled={busy} onClick={() => void startAgentUpdate()}>
              <ArrowUpCircle className="h-3 w-3" />
              升级至 v{agentStatus.latest}
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}

export function PlatformGatewaysTab() {
  const { organizations, allOrganizations, gateways, gatewaysError, initialLoading, refreshGateways, refreshAll } = useOrg();
  const { identity } = useAuth();
  const toast = useToast();
  const confirm = useConfirm();


  const [modal, setModal] = React.useState<{ mode: 'bind' | 'settings'; gw: Gateway } | null>(null);
  const [orgId, setOrgId] = React.useState('');
  const [depts, setDepts] = React.useState<Department[]>([]);
  const [deptsStatus, setDeptsStatus] = React.useState<'idle' | 'loading' | 'ready' | 'error'>('idle');
  const [deptId, setDeptId] = React.useState('');
  const [name, setName] = React.useState('');
  const [cidrs, setCidrs] = React.useState<string[]>([]);
  const [saving, setSaving] = React.useState(false);
  const departmentsRequest = React.useRef(0);
  const deptsReady = deptsStatus === 'ready' && depts.length > 0;
  const deptPlaceholder = {
    idle: '请先选择组织',
    loading: '正在加载部门列表…',
    error: '部门列表加载失败',
    ready: depts.length ? '请选择部门…' : '该组织暂无可选部门',
  }[deptsStatus];

  // Share the verified gateway list with the workspace. Pending inventory
  // stays platform-only and a failed refresh keeps the last good result.
  const pending = useQuery({
    queryKey: ['pending-gateways', identity?.id || identity?.userId || identity?.username],
    queryFn: async ({ signal }) =>
      unwrapList(await apiJSON<Gateway[]>('/api/v1/gateways/pending', { signal })),
    staleTime: 0,
  });
  const rows = React.useMemo(() => {
    const map = new Map(gateways.map((gw) => [gw.gatewayId, gw]));
    for (const gw of pending.data || []) {
      if (!map.has(gw.gatewayId)) map.set(gw.gatewayId, gw);
    }
    return [...map.values()];
  }, [gateways, pending.data]);
  const { refetch: refreshPending } = pending;
  const load = React.useCallback(
    () => Promise.all([refreshGateways(), refreshPending()]),
    [refreshGateways, refreshPending],
  );
  const loading = initialLoading || pending.isLoading;
  const loadError = gatewaysError || (pending.isError ? '待绑定网关加载失败，请刷新重试' : '');

  React.useEffect(() => {
    if (modal) return;
    const id = window.setInterval(() => {
      if (!document.hidden) void load();
    }, 30_000);
    return () => window.clearInterval(id);
  }, [load, modal]);

  const loadDepts = async (targetOrgId: string) => {
    const requestId = ++departmentsRequest.current;
    setDepts([]);
    if (!targetOrgId) {
      setDeptsStatus('idle');
      return;
    }
    setDeptsStatus('loading');
    try {
      const res = await apiJSON<Department[] | { items?: Department[] }>(
        `/api/v1/organizations/${encodeURIComponent(targetOrgId)}/departments`,
        { timeoutMs: 12_000 },
      );
      const list = unwrapList(res).filter((d) => !d.deletedAt && d.state !== 'disabled' && d.state !== 'trashed');
      if (requestId === departmentsRequest.current) {
        setDepts(list);
        setDeptsStatus('ready');
      }
    } catch {
      if (requestId === departmentsRequest.current) setDeptsStatus('error');
    }
  };

  const openBind = (gw: Gateway) => {
    const initialOrg = organizations.length === 1 ? organizations[0].id : '';
    setOrgId(initialOrg);
    setDeptId('');
    setName(gw.name || gw.hostname || gw.gatewayId);
    setCidrs(gw.reportedLanCidr && isGatewaySubnet(gw.reportedLanCidr) ? [gw.reportedLanCidr] : gw.allowedNetworks || []);
    setModal({ mode: 'bind', gw });
    void loadDepts(initialOrg);
  };

  const openSettings = (gw: Gateway) => {
    const initialOrg = gw.organizationId || gw.schoolId || '';
    if (!initialOrg || !gw.canteenId) {
      toast.error('网关组织或所属部门信息缺失，无法安全打开设置；请刷新后重试');
      return;
    }
    setOrgId(initialOrg);
    setDeptId(gw.canteenId || gw.departmentId || '');
    setName(gw.name || gw.gatewayId);
    setCidrs(gw.allowedNetworks || []);
    setModal({ mode: 'settings', gw });
    void loadDepts(initialOrg);
  };

  const handleSave = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (saving || !deptsReady) return;
    const target = modal;
    if (!target || !orgId || !deptId || !name.trim()) {
      toast.warning('请完整填写组织、部门与网关名称');
      return;
    }
    if (target.mode === 'settings' && orgId !== (target.gw.organizationId || target.gw.schoolId)) {
      toast.error('所选组织与网关当前组织不一致，请刷新网关信息后重试');
      return;
    }
    if (!depts.some((d) => d.id === deptId && isDepartmentAssignable(d))) {
      toast.warning('当前部门不可用，请选择正常启用的部门');
      return;
    }
    const draft = String(new FormData(e.currentTarget).get('networkDraft') || '').trim();
    if (draft && !isGatewaySubnet(draft)) {
      toast.warning(subnetError);
      return;
    }
    setSaving(true);
    try {
      const body = {
        organizationId: orgId,
        departmentId: deptId,
        canteenId: deptId,
        name: name.trim(),
        allowedNetworks: draft && !cidrs.includes(draft) ? [...cidrs, draft] : cidrs,
      };
      if (target.mode === 'bind') {
        await apiJSON(`/api/v1/gateways/${encodeURIComponent(target.gw.gatewayId)}/bind`, {
          method: 'POST',
          json: body,
        });
        toast.success('网关绑定成功');
      } else {
        await apiJSON(`/api/v1/gateways/${encodeURIComponent(target.gw.gatewayId)}/settings`, {
          method: 'PUT',
          json: body,
        });
        toast.success('网关设置已保存');
      }
      setModal(null);
      await Promise.all([refreshPending(), refreshAll()]);
    } catch (err) {
      toast.error(getErrorMessage(err, '保存网关失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleUnbind = async (gw: Gateway) => {
    const ok = await confirm({
      title: '解除网关绑定',
      message: `确定解除网关「${gw.name || gw.gatewayId}」与当前部门的绑定关系？解除后将回到待绑定列表。`,
      confirmLabel: '确认解绑',
      danger: true,
    });
    if (!ok) return;
    try {
      await apiJSON(`/api/v1/gateways/${encodeURIComponent(gw.gatewayId)}/unbind`, { method: 'POST', json: {} });
      toast.success('已解除绑定');
      await Promise.all([refreshPending(), refreshAll()]);
    } catch (err) {
      toast.error(getErrorMessage(err, '解绑失败'));
    }
  };

  const handleDelete = async (gw: Gateway) => {
    const ok = await confirm({
      title: '删除未绑定网关',
      message: `确定删除网关「${gw.gatewayId}」？`,
      confirmLabel: '确认删除',
      danger: true,
    });
    if (!ok) return;
    try {
      await apiJSON(`/api/v1/gateways/${encodeURIComponent(gw.gatewayId)}`, { method: 'DELETE' });
      toast.success('已删除网关');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '删除失败'));
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">网关管理与远程升级</h3>
          <p className="text-xs text-[var(--text-muted)]">管理已绑定及待绑定的边缘网关，支持应用与 Agent 独立升级</p>
        </div>
        <Button size="sm" variant="secondary" loading={loading} onClick={() => void load()}>
          <RefreshCw className="h-3.5 w-3.5" />
          刷新
        </Button>
      </div>

      {loadError && <p role="alert" className="text-sm text-rose-600 dark:text-rose-400">{loadError}</p>}
      {rows.length === 0 ? (
        <Card>
          <EmptyState icon={<Server className="h-5 w-5" />} title={loading ? '正在加载网关…' : loadError ? '网关数据暂不可用' : '暂无网关节点'} />
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-3">
          {rows.map((gw) => {
            const bound = Boolean(gw.canteenId || gw.departmentId);
            const online = gw.status === 'online' || Boolean(gw.connected);
            return (
              <Card key={gw.gatewayId} className="p-4 space-y-3">
                <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-semibold text-[var(--text-primary)] break-words">
                        {gw.name || gw.gatewayId}
                      </span>
                      <Badge tone={gw.meshPending ? 'warning' : online ? 'success' : 'danger'} dot>
                        {gw.meshPending ? '组网准备中' : online ? '在线' : '离线'}
                      </Badge>
                      <Badge tone={bound ? 'info' : 'warning'}>{bound ? '已绑定' : '待绑定'}</Badge>
                    </div>
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-muted)] tabular-mono">
                      <span>{gw.gatewayId}</span>
                      {gw.lanIp && <span>LAN {gw.lanIp}</span>}
                      {gw.agentVersion && <span>Agent v{gw.agentVersion}</span>}
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                    {bound ? (
                      <>
                        <Button size="xs" variant="secondary" onClick={() => openSettings(gw)}>
                          <Settings className="h-3 w-3" />
                          设置
                        </Button>
                        <Button size="xs" variant="danger-ghost" onClick={() => void handleUnbind(gw)}>
                          <Unlink className="h-3 w-3" />
                          解除绑定
                        </Button>
                      </>
                    ) : (
                      <>
                        <Button size="xs" variant="primary" onClick={() => openBind(gw)}>
                          <Link2 className="h-3 w-3" />
                          绑定到组织
                        </Button>
                        <Button size="xs" variant="danger-ghost" onClick={() => void handleDelete(gw)}>
                          <Trash2 className="h-3 w-3" />
                          删除
                        </Button>
                      </>
                    )}
                  </div>
                </div>
                {bound && <GatewayUpdatePanel gateway={gw} />}
              </Card>
            );
          })}
        </div>
      )}

      <Dialog
        open={Boolean(modal)}
        onClose={() => setModal(null)}
        dismissible={!saving}
        size="md"
        title={modal?.mode === 'bind' ? '绑定网关' : '网关设置'}
        description={modal?.gw.gatewayId}
        footer={
          <>
            <Button variant="secondary" disabled={saving} onClick={() => setModal(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} disabled={!deptsReady} type="submit" form="gwBindForm">
              保存
            </Button>
          </>
        }
      >
        <form key={modal?.gw.gatewayId} id="gwBindForm" onSubmit={handleSave} noValidate className="space-y-4">
          <Field label="所属组织" required>
            <Select
              value={orgId}
              disabled={modal?.mode === 'settings'}
              onChange={(e) => {
                setOrgId(e.target.value);
                setDeptId('');
                void loadDepts(e.target.value);
              }}
            >
              <option value="">请选择组织…</option>
              {(modal?.mode === 'settings' ? allOrganizations : organizations).map((o) => (
                <option key={o.id} value={o.id}>
                  {o.name}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="所属部门" required>
            <div className="flex items-center gap-2" aria-live="polite">
              <Select
                aria-label="所属部门"
                value={deptsReady ? deptId : ''}
                onValueChange={setDeptId}
                disabled={!deptsReady}
                wrapperClassName="flex-1"
                className={deptsStatus === 'error'
                  ? 'disabled:opacity-100 data-[placeholder]:text-rose-700 dark:data-[placeholder]:text-rose-400'
                  : 'disabled:opacity-100 disabled:data-[placeholder]:text-[var(--text-secondary)]'}
                required
              >
                <option value="">{deptPlaceholder}</option>
                {depts.map((d) => (
                  <option key={d.id} value={d.id} disabled={!isDepartmentAssignable(d)}>
                    {departmentOptionLabel(d)}
                  </option>
                ))}
              </Select>
              {deptsStatus === 'error' && (
                <Button variant="secondary" onClick={() => void loadDepts(orgId)}>
                  <RefreshCw className="h-3.5 w-3.5" />
                  重试
                </Button>
              )}
            </div>
          </Field>
          <Field label="网关名称" required>
            <Input value={name} onChange={(e) => setName(e.target.value)} required />
          </Field>
          <Field label="子网广播范围 (CIDR)">
            <CidrChipsInput values={cidrs} onChange={setCidrs} />
            <p className="mt-1 text-[11px] text-[var(--text-muted)]">
              通过 4via6 广播私有 IPv4 网段，同时限制内网扫描和转发。清空后仅访问网关本机。
            </p>
          </Field>
        </form>
      </Dialog>
    </div>
  );
}
