import * as React from 'react';
import { AlertTriangle, ExternalLink, Plus, Trash2 } from 'lucide-react';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { SERVICE_KIND_LABELS } from '@/lib/labels';
import { networkGatewayName } from '@/lib/mesh';
import { formatDateTime } from '@/lib/time';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import type { ClientGrant, Device, Gateway, HeadscaleClient, LanGrant, PolicyStatus } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { CopyButton } from '@/components/ui/CopyButton';
import { Field, Input, Select } from '@/components/ui/FormControls';

export function GrantsSubTab() {
  const { allOrganizations: organizations, departments, refreshMeshClients } = useOrg();
  const toast = useToast();
  const confirm = useConfirm();

  const [clients, setClients] = React.useState<HeadscaleClient[]>([]);
  const [devices, setDevices] = React.useState<Device[]>([]);
  const [gateways, setGateways] = React.useState<Gateway[]>([]);
  const [clientGrants, setClientGrants] = React.useState<ClientGrant[]>([]);
  const [lanGrants, setLanGrants] = React.useState<LanGrant[]>([]);
  const [policyStatus, setPolicyStatus] = React.useState<PolicyStatus | null>(null);
  const [saving, setSaving] = React.useState(false);

  // Form state
  const [selClient, setSelClient] = React.useState('');
  const [selScope, setSelScope] = React.useState('@all');
  const [selDevice, setSelDevice] = React.useState('gateway');
  const [selService, setSelService] = React.useState('ssh');
  const [targetPort, setTargetPort] = React.useState('80');
  const [duration, setDuration] = React.useState('');

  const load = React.useCallback(async () => {
    const [cRes, dRes, gRes, cgRes, lgRes] = await Promise.allSettled([
      apiJSON<{ clients?: HeadscaleClient[] }>('/api/v1/admin/headscale/clients'),
      apiJSON<Device[]>('/api/v1/devices'),
      apiJSON<Gateway[]>('/api/v1/gateways'),
      apiJSON<{ grants?: ClientGrant[]; status?: PolicyStatus }>('/api/v1/admin/headscale/client-grants'),
      apiJSON<{ grants?: LanGrant[] }>('/api/v1/admin/headscale/lan-grants'),
    ]);
    if (cRes.status === 'fulfilled') {
      const reg = (cRes.value?.clients || []).filter((c) => !c.system && c.state === 'registered');
      setClients(reg);
      setSelClient((prev) => (prev && reg.some((r) => r.id === prev) ? prev : reg[0]?.id || ''));
    }
    if (dRes.status === 'fulfilled') setDevices(unwrapList(dRes.value));
    if (gRes.status === 'fulfilled') setGateways(unwrapList(gRes.value));
    if (cgRes.status === 'fulfilled') {
      setClientGrants(cgRes.value?.grants || []);
      setPolicyStatus(cgRes.value?.status || null);
    }
    if (lgRes.status === 'fulfilled') setLanGrants(lgRes.value?.grants || []);
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  const clientsById = React.useMemo(() => new Map(clients.map((c) => [c.id, c])), [clients]);
  const isGlobalScope = selScope === '@all' || selScope === '@mesh';
  const isSubnetScope = selScope.startsWith('@route/');
  const isBroad = isGlobalScope || isSubnetScope;

  const boundGateways = gateways.filter((g) => Boolean(g.canteenId));
  const gwDevices = !isBroad ? devices.filter((d) => d.gatewayId === selScope) : [];
  const selectedDeviceObj = gwDevices.find((d) => d.id === selDevice);

  const serviceOptions: Array<{ value: string; label: string }> = React.useMemo(() => {
    if (selDevice === 'gateway') {
      return [
        { value: 'ssh', label: 'SSH (22)' },
        { value: 'web', label: 'Web (80)' },
        { value: 'tcp', label: '其他 TCP' },
      ];
    }
    const opts: Array<{ value: string; label: string }> = [];
    if (selectedDeviceObj?.webEnabled) opts.push({ value: 'web', label: 'Web' });
    if (selectedDeviceObj?.sshEnabled) opts.push({ value: 'ssh', label: 'SSH' });
    opts.push({ value: 'tcp', label: '其他 TCP' }, { value: 'udp', label: '其他 UDP' });
    return opts;
  }, [selDevice, selectedDeviceObj]);

  const routeOptions = React.useMemo(
    () =>
      clients.flatMap((c) =>
        (c.subnets || [])
          .filter((r) => r.approved && r.serving && !r.reason)
          .map((r) => ({ client: c, prefix: r.prefix, value: `@route/${c.id}/${r.prefix}` })),
      ),
    [clients],
  );

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selClient) return;
    const expiresAt =
      duration && !isGlobalScope && selDevice !== 'gateway'
        ? new Date(Date.now() + Number(duration) * 3600_000).toISOString()
        : undefined;

    if (isGlobalScope) {
      const ok = await confirm({
        title: selScope === '@mesh' ? '授予完全互访权限' : '授予全部网关访问权限',
        message:
          selScope === '@mesh'
            ? '此操作将允许该客户端与所有已授权节点及内网路由完全互访，请确认。'
            : '允许该客户端长期访问全部可授权网关的 SSH/Web 服务？',
        confirmLabel: '确认授权',
      });
      if (!ok) return;
    } else if (isSubnetScope) {
      const ok = await confirm({
        title: '授予子网路由访问',
        message: '确定为该客户端开通所选子网路由访问权限？',
        confirmLabel: '确认授权',
      });
      if (!ok) return;
    } else if (selDevice === 'gateway' && (selService === 'web' || (selService === 'tcp' && Number(targetPort) === 80))) {
      const ok = await confirm({
        title: '确认授权网关 80 端口',
        message: '网关 80 端口包含本机设置页与远程桌面控制，请确认是否授权？',
        confirmLabel: '确认授权',
      });
      if (!ok) return;
    }

    setSaving(true);
    try {
      let res: { verified?: boolean } = {};
      if (isGlobalScope) {
        res = await apiJSON('/api/v1/admin/headscale/client-grants', {
          method: 'POST',
          json: { clientId: selClient, scope: selScope === '@mesh' ? 'mesh' : 'all', enabled: true },
        });
      } else if (isSubnetScope) {
        const rest = selScope.slice('@route/'.length);
        const slash = rest.indexOf('/');
        const providerId = rest.slice(0, slash);
        const prefix = rest.slice(slash + 1);
        res = await apiJSON('/api/v1/admin/headscale/client-grants', {
          method: 'POST',
          json: { clientId: selClient, scope: 'subnet', providerId, prefix, enabled: true, expiresAt },
        });
      } else if (selDevice === 'gateway') {
        const port = selService === 'ssh' ? 22 : selService === 'web' ? 80 : Number(targetPort);
        res = await apiJSON('/api/v1/admin/headscale/client-grants', {
          method: 'POST',
          json: { clientId: selClient, gatewayId: selScope, port, enabled: true },
        });
      } else {
        const body: Record<string, unknown> = {
          clientId: selClient,
          deviceId: selDevice,
          serviceKind: selService,
          enabled: true,
          expiresAt,
        };
        if (selService === 'tcp' || selService === 'udp') body.targetPort = Number(targetPort);
        res = await apiJSON('/api/v1/admin/headscale/lan-grants', { method: 'POST', json: body });
      }
      toast.success(res.verified === false ? '授权已保存，策略待确认。' : '授权已保存并生效');
      await load();
      await refreshMeshClients();
    } catch (err) {
      toast.error(getErrorMessage(err, '保存授权失败'));
    } finally {
      setSaving(false);
    }
  };

  const removeClientGrant = async (g: ClientGrant) => {
    const ok = await confirm({
      title: '移除客户端授权',
      message: '确定移除这条访问授权记录？',
      confirmLabel: '移除',
      danger: true,
    });
    if (!ok) return;
    try {
      const res = await apiJSON<{ verified?: boolean }>('/api/v1/admin/headscale/client-grants', {
        method: 'POST',
        json: { ...g, enabled: false },
      });
      toast.success(res.verified === false ? '已移除，撤权策略待确认。' : '授权已移除');
      await load();
      await refreshMeshClients();
    } catch (err) {
      toast.error(getErrorMessage(err, '移除授权失败'));
    }
  };

  const removeLanGrant = async (g: LanGrant) => {
    const ok = await confirm({
      title: '移除内网设备授权',
      message: `确定移除对 ${g.targetIp}:${g.targetPort} 的访问授权？`,
      confirmLabel: '移除',
      danger: true,
    });
    if (!ok) return;
    try {
      const body: Record<string, unknown> = {
        clientId: g.clientId,
        deviceId: g.deviceId,
        serviceKind: g.serviceKind,
        enabled: false,
      };
      if (g.serviceKind === 'tcp' || g.serviceKind === 'udp') body.targetPort = g.targetPort;
      const res = await apiJSON<{ verified?: boolean }>('/api/v1/admin/headscale/lan-grants', {
        method: 'POST',
        json: body,
      });
      toast.success(res.verified === false ? '已移除，撤权策略待确认。' : '授权已移除');
      await load();
      await refreshMeshClients();
    } catch (err) {
      toast.error(getErrorMessage(err, '移除授权失败'));
    }
  };

  const visibleClientGrants = clientGrants.filter((g) => clientsById.has(g.clientId));

  return (
    <div className="space-y-4">
      {(policyStatus?.pendingSha256 || policyStatus?.lastError) && (
        <div className="flex items-start gap-2 rounded-xl border border-amber-200 bg-amber-50 px-3.5 py-2.5 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-950/30 dark:text-amber-200">
          <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
          <span>{policyStatus.lastError || '策略正在同步中…'}</span>
        </div>
      )}

      {clients.length > 0 && (
        <Card className="p-4 sm:p-5">
          <h3 className="mb-3 text-sm font-semibold text-[var(--text-primary)]">新增访问授权</h3>
          <form onSubmit={handleCreate} className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4 items-end">
            <Field label="已登记客户端">
              <Select value={selClient} onChange={(e) => setSelClient(e.target.value)}>
                {clients.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.username} · {c.name || c.id}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label="授权范围">
              <Select value={selScope} onChange={(e) => {
                setSelScope(e.target.value);
                setSelDevice('gateway');
                setSelService('ssh');
              }}>
                <option value="@all">全部可授权网关 · SSH / Web</option>
                <option
                  value="@mesh"
                  disabled={clientGrants.some((g) => g.clientId === selClient && g.scope === 'mesh')}
                >
                  完全互访 · 含内网
                </option>
                {routeOptions.map((r) => (
                  <option key={r.value} value={r.value} disabled={r.client.id === selClient}>
                    子网 · {r.client.name || r.client.username} · {r.prefix}
                  </option>
                ))}
                {boundGateways.map((g) => (
                  <option key={g.gatewayId} value={g.gatewayId}>
                    {networkGatewayName(g, organizations, departments)}
                  </option>
                ))}
              </Select>
            </Field>

            {!isBroad && (
              <>
                <Field label="设备">
                  <Select value={selDevice} onChange={(e) => setSelDevice(e.target.value)}>
                    <option value="gateway">网关本机</option>
                    {gwDevices.map((d) => (
                      <option key={d.id} value={d.id}>
                        {d.name || d.currentIp || d.id}
                      </option>
                    ))}
                  </Select>
                </Field>
                <Field label="服务">
                  <Select value={selService} onChange={(e) => setSelService(e.target.value)}>
                    {serviceOptions.map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </Select>
                </Field>
                {(selService === 'tcp' || selService === 'udp') && (
                  <Field label="目标端口">
                    <Input
                      type="number"
                      min={1}
                      max={65535}
                      value={targetPort}
                      onChange={(e) => setTargetPort(e.target.value)}
                      className="tabular-mono"
                      required
                    />
                  </Field>
                )}
              </>
            )}

            <Field label="有效期">
              <Select
                value={isGlobalScope || (!isBroad && selDevice === 'gateway') ? '' : duration}
                disabled={isGlobalScope || (!isBroad && selDevice === 'gateway')}
                onChange={(e) => setDuration(e.target.value)}
              >
                <option value="">长期</option>
                <option value="1">1 小时</option>
                <option value="24">24 小时</option>
                <option value="168">7 天</option>
              </Select>
            </Field>

            <div>
              <Button type="submit" variant="primary" loading={saving} className="w-full">
                <Plus className="h-3.5 w-3.5" />
                添加授权
              </Button>
            </div>
          </form>
        </Card>
      )}

      {/* Client Grants */}
      <Card className="overflow-hidden">
        <div className="border-b border-[var(--border-subtle)] px-4 py-3 text-xs font-semibold text-[var(--text-primary)]">
          客户端授权 ({visibleClientGrants.length})
        </div>
        {visibleClientGrants.length === 0 ? (
          <EmptyState title="暂无客户端授权" />
        ) : (
          <>
            {/* Mobile cards */}
            <div className="divide-y divide-[var(--border-subtle)] md:hidden">
              {visibleClientGrants.map((g, idx) => {
                const c = clientsById.get(g.clientId);
                const expired = g.expiresAt ? Date.parse(g.expiresAt) <= Date.now() : false;
                const scopeText =
                  g.scope === 'mesh'
                    ? '完全互访（含内网）'
                    : g.scope === 'all'
                      ? '全部可授权网关'
                      : g.scope === 'subnet'
                        ? `子网 ${g.prefix || ''}`
                        : `${g.gatewayId || '—'}:${g.port || ''}`;
                return (
                  <div key={`mcg-${idx}`} className="flex items-start justify-between gap-3 p-4 text-xs">
                    <div className="min-w-0 space-y-1">
                      <div className="text-sm font-medium text-[var(--text-primary)] break-words">
                        {c?.name || c?.username || g.clientId}
                      </div>
                      <div className="tabular-mono text-[var(--text-secondary)] break-all">{scopeText}</div>
                      <div className="tabular-mono text-[11px] text-[var(--text-muted)]">
                        {g.expiresAt ? `${formatDateTime(g.expiresAt)}${expired ? '（已到期）' : ''}` : '长期'}
                      </div>
                    </div>
                    <Button size="xs" variant="danger-ghost" className="shrink-0" onClick={() => void removeClientGrant(g)}>
                      <Trash2 className="h-3 w-3" />
                      移除
                    </Button>
                  </div>
                );
              })}
            </div>

            {/* Desktop table */}
            <div className="hidden md:block overflow-x-auto">
              <table className="w-full min-w-[540px] text-left text-xs">
                <thead>
                  <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                    <th className="px-4 py-2.5 font-medium">客户端</th>
                    <th className="px-4 py-2.5 font-medium">授权范围</th>
                    <th className="px-4 py-2.5 font-medium">有效期</th>
                    <th className="px-4 py-2.5 font-medium text-right whitespace-nowrap">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-subtle)]">
                  {visibleClientGrants.map((g, idx) => {
                    const c = clientsById.get(g.clientId);
                    const expired = g.expiresAt ? Date.parse(g.expiresAt) <= Date.now() : false;
                    const scopeText =
                      g.scope === 'mesh'
                        ? '完全互访（含内网）'
                        : g.scope === 'all'
                          ? '全部可授权网关'
                          : g.scope === 'subnet'
                            ? `子网 ${g.prefix || ''}`
                            : `${g.gatewayId || '—'}:${g.port || ''}`;
                    return (
                      <tr key={idx} className="hover:bg-[var(--bg-hover)]/40">
                        <td className="px-4 py-2.5 font-medium">{c?.name || c?.username || g.clientId}</td>
                        <td className="px-4 py-2.5 tabular-mono">{scopeText}</td>
                        <td className="px-4 py-2.5 tabular-mono text-[var(--text-muted)]">
                          {g.expiresAt ? `${formatDateTime(g.expiresAt)}${expired ? '（已到期）' : ''}` : '长期'}
                        </td>
                        <td className="px-4 py-2.5 text-right whitespace-nowrap">
                          <Button size="xs" variant="danger-ghost" onClick={() => void removeClientGrant(g)}>
                            <Trash2 className="h-3 w-3" />
                            移除
                          </Button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </>
        )}
      </Card>

      {/* LAN Grants */}
      <Card className="overflow-hidden">
        <div className="border-b border-[var(--border-subtle)] px-4 py-3 text-xs font-semibold text-[var(--text-primary)]">
          内网设备授权 ({lanGrants.length})
        </div>
        {lanGrants.length === 0 ? (
          <EmptyState title="暂无内网设备授权" />
        ) : (
          <>
            {/* Mobile cards */}
            <div className="divide-y divide-[var(--border-subtle)] md:hidden">
              {lanGrants.map((g, i) => {
                const expired = g.expiresAt ? Date.parse(g.expiresAt) <= Date.now() : false;
                const canOpenWeb =
                  g.serviceKind === 'web' && g.viaAddress && /^\[[0-9a-f:]+\]:\d+$/i.test(g.viaAddress);
                const webUrl = canOpenWeb
                  ? `${g.webProtocol === 'https' ? 'https' : 'http'}://${g.viaAddress}/`
                  : '';
                return (
                  <div key={`mlg-${i}`} className="p-4 space-y-2.5 text-xs">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="text-sm font-medium text-[var(--text-primary)] break-words">
                          {devices.find((d) => d.id === g.deviceId)?.name || g.deviceId}
                        </div>
                        <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">
                          {clientsById.get(g.clientId)?.name || g.clientId} · {SERVICE_KIND_LABELS[g.serviceKind] || g.serviceKind}
                        </div>
                      </div>
                      <Badge tone={expired ? 'danger' : g.routeReady ? 'success' : 'warning'} className="shrink-0">
                        {expired ? '已到期' : g.routeReady ? '路由已批准' : '等待路由批准'}
                      </Badge>
                    </div>
                    <div className="space-y-1.5 rounded-lg bg-[var(--bg-surface-subtle)]/60 p-2.5 tabular-mono text-[11px]">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-[var(--text-muted)] shrink-0">内网</span>
                        <span className="break-all text-[var(--text-primary)]">{g.targetIp}:{g.targetPort}</span>
                      </div>
                      <div className="flex items-start justify-between gap-2">
                        <span className="text-[var(--text-muted)] shrink-0">4via6</span>
                        {g.viaAddress ? (
                          <div className="flex items-center gap-1 min-w-0">
                            <span className="break-all text-right text-[var(--text-primary)]" title={g.viaAddress}>{g.viaAddress}</span>
                            <CopyButton value={g.viaAddress} label="4via6" size="xs" />
                            {webUrl && (
                              <a
                                href={webUrl}
                                target="_blank"
                                rel="noopener noreferrer"
                                className="inline-flex shrink-0 items-center text-blue-600 dark:text-blue-400"
                                title="打开 Web"
                              >
                                <ExternalLink className="h-3.5 w-3.5" />
                              </a>
                            )}
                          </div>
                        ) : (
                          <span className="text-[var(--text-muted)]">待分配站点</span>
                        )}
                      </div>
                    </div>
                    <div className="flex justify-end">
                      <Button size="xs" variant="danger-ghost" onClick={() => void removeLanGrant(g)}>
                        <Trash2 className="h-3 w-3" />
                        移除授权
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>

            {/* Desktop table */}
            <div className="hidden md:block overflow-x-auto">
              <table className="w-full min-w-[780px] text-left text-xs">
                <thead>
                  <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                    <th className="px-4 py-2.5 font-medium">客户端</th>
                    <th className="px-4 py-2.5 font-medium">设备 / 服务</th>
                    <th className="px-4 py-2.5 font-medium">4via6 入口</th>
                    <th className="px-4 py-2.5 font-medium">内网目标</th>
                    <th className="px-4 py-2.5 font-medium">状态</th>
                    <th className="px-4 py-2.5 font-medium text-right whitespace-nowrap">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-subtle)]">
                  {lanGrants.map((g, i) => {
                    const expired = g.expiresAt ? Date.parse(g.expiresAt) <= Date.now() : false;
                    const canOpenWeb =
                      g.serviceKind === 'web' && g.viaAddress && /^\[[0-9a-f:]+\]:\d+$/i.test(g.viaAddress);
                    const webUrl = canOpenWeb
                      ? `${g.webProtocol === 'https' ? 'https' : 'http'}://${g.viaAddress}/`
                      : '';
                    return (
                      <tr key={i} className="hover:bg-[var(--bg-hover)]/40">
                        <td className="px-4 py-2.5">{clientsById.get(g.clientId)?.name || g.clientId}</td>
                        <td className="px-4 py-2.5">
                          <div className="font-medium">{devices.find((d) => d.id === g.deviceId)?.name || g.deviceId}</div>
                          <div className="text-[11px] text-[var(--text-muted)]">{SERVICE_KIND_LABELS[g.serviceKind] || g.serviceKind}</div>
                        </td>
                        <td className="px-4 py-2.5 tabular-mono">
                          {g.viaAddress ? (
                            <div className="flex items-center gap-1.5">
                              <span className="break-all" title={g.viaAddress}>{g.viaAddress}</span>
                              <CopyButton value={g.viaAddress} label="4via6" size="xs" />
                              {webUrl && (
                                <a
                                  href={webUrl}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  className="inline-flex items-center text-blue-600 dark:text-blue-400"
                                  title="打开 Web"
                                >
                                  <ExternalLink className="h-3 w-3" />
                                </a>
                              )}
                            </div>
                          ) : (
                            <span className="text-[var(--text-muted)]">待分配站点</span>
                          )}
                        </td>
                        <td className="px-4 py-2.5 tabular-mono">
                          {g.targetIp}:{g.targetPort}
                        </td>
                        <td className="px-4 py-2.5">
                          <Badge tone={expired ? 'danger' : g.routeReady ? 'success' : 'warning'}>
                            {expired ? '已到期' : g.routeReady ? '路由已批准' : '等待路由批准'}
                          </Badge>
                        </td>
                        <td className="px-4 py-2.5 text-right whitespace-nowrap">
                          <Button size="xs" variant="danger-ghost" onClick={() => void removeLanGrant(g)}>
                            <Trash2 className="h-3 w-3" />
                            移除
                          </Button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </>
        )}
      </Card>
    </div>
  );
}
