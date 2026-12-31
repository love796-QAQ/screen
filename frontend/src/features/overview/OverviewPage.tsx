import * as React from 'react';
import { useQuery } from '@tanstack/react-query';
import { AlertCircle, ArrowRight, Building2, Cpu, HardDrive, MonitorCheck, Server, Wifi, WifiOff } from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { useOrg } from '@/context/OrgContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { formatBytes, formatShortTime, formatUptime } from '@/lib/time';
import { actionLabel, auditResultLabel } from '@/lib/labels';
import type { AuditRecord } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { cn } from '@/lib/cn';

function ProgressBar({ value, total, tone }: { value: number; total: number; tone: 'muted' | 'success' | 'warning' | 'danger' | 'info' }) {
  const pct = total > 0 ? Math.min(100, Math.max(0, (value / total) * 100)) : 0;
  const barColors: Record<string, string> = {
    muted: 'bg-zinc-400/50',
    success: 'bg-emerald-500',
    warning: 'bg-amber-500',
    danger: 'bg-rose-500',
    info: 'bg-[var(--accent-brand)]',
  };
  return (
    <div className="h-1 w-full overflow-hidden rounded-full bg-[var(--bg-surface-subtle)]" aria-hidden="true">
      <div
        className={cn('h-full rounded-full transition-all duration-500', barColors[tone])}
        style={{ width: `${pct}%` }}
      />
    </div>
  );
}

export function OverviewPage({
  onOpenWorkspace,
  onOpenAudits,
}: {
  onOpenWorkspace: (opts?: { department?: string; status?: 'online' | 'offline'; gateway?: string }) => void;
  onOpenAudits: () => void;
}) {
  const { identity } = useAuth();
  const { activeOrgId, departments, gateways, devices, initialLoading, gatewaysError, devicesError } = useOrg();
  const userKey = identity?.id || identity?.userId || identity?.username || '';

  const auditsQuery = useQuery({
    queryKey: ['org', userKey, activeOrgId, 'audits'],
    enabled: Boolean(userKey && activeOrgId),
    queryFn: async ({ signal }) => {
      const url = activeOrgId
        ? `/api/v1/audits?organizationId=${encodeURIComponent(activeOrgId)}`
        : '/api/v1/audits';
      const res = await apiJSON<AuditRecord[] | { items?: AuditRecord[] }>(url, { signal });
      return unwrapList(res);
    },
  });

  const audits = auditsQuery.data ?? [];
  const auditError = auditsQuery.isError ? getErrorMessage(auditsQuery.error, '加载最近操作失败') : '';

  const deptIds = React.useMemo(() => new Set(departments.map((d) => d.id)), [departments]);
  const orgGateways = React.useMemo(() => {
    if (deptIds.size === 0) return gateways;
    return gateways.filter((g) => !g.canteenId || deptIds.has(g.canteenId) || g.organizationId === activeOrgId);
  }, [gateways, deptIds, activeOrgId]);

  const gwIds = React.useMemo(() => new Set(orgGateways.map((g) => g.gatewayId)), [orgGateways]);
  const fixedDevices = React.useMemo(
    () => devices.filter((d) => d.isFixed && gwIds.has(d.gatewayId)),
    [devices, gwIds],
  );

  const gwOnline = orgGateways.filter((g) => g.status === 'online' || g.connected).length;
  const gwOffline = orgGateways.length - gwOnline;
  const devOnline = fixedDevices.filter((d) => d.status !== 'offline').length;
  const devOffline = fixedDevices.length - devOnline;

  const sortedGateways = React.useMemo(
    () =>
      [...orgGateways].sort((a, b) => {
        const aOn = a.status === 'online' || a.connected ? 1 : 0;
        const bOn = b.status === 'online' || b.connected ? 1 : 0;
        if (aOn !== bOn) return aOn - bOn; // offline first
        return (a.name || a.gatewayId).localeCompare(b.name || b.gatewayId, 'zh-CN');
      }),
    [orgGateways],
  );

  const deptMap = React.useMemo(() => new Map(departments.map((d) => [d.id, d])), [departments]);
  const gwMap = React.useMemo(() => new Map(gateways.map((g) => [g.gatewayId, g])), [gateways]);

  return (
    <div className="mx-auto max-w-[1440px] space-y-4 sm:space-y-6">
      {/* KPI Bento Strip */}
      <div className="grid grid-cols-2 gap-2.5 sm:gap-4 xl:grid-cols-4">
        <Card className="flex flex-col justify-between gap-3 p-3.5 sm:p-5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[11px] sm:text-xs font-medium text-[var(--text-muted)]">在线网关</span>
            <Server className="h-3.5 w-3.5 sm:h-4 sm:w-4 text-[var(--text-muted)] shrink-0" />
          </div>
          <div className="space-y-2">
            <div className="flex items-baseline gap-1">
              <span className="tabular-mono text-2xl sm:text-3xl font-semibold tracking-[-0.03em] text-[var(--text-primary)]">
                {initialLoading || gatewaysError ? '—' : gwOnline}
              </span>
              {!initialLoading && !gatewaysError && (
                <span className="tabular-mono text-xs sm:text-sm text-[var(--text-muted)]">/ {orgGateways.length}</span>
              )}
            </div>
            <ProgressBar
              value={initialLoading || gatewaysError ? 0 : gwOnline}
              total={initialLoading || gatewaysError ? 0 : orgGateways.length}
              tone={
                initialLoading || gatewaysError || orgGateways.length === 0
                  ? 'muted'
                  : gwOffline > 0
                    ? 'warning'
                    : 'success'
              }
            />
          </div>
          {initialLoading ? (
            <div className="text-[11px] sm:text-xs text-[var(--text-muted)]">正在加载…</div>
          ) : gatewaysError ? (
            <div className="inline-flex items-center gap-1 text-[11px] sm:text-xs text-rose-600 dark:text-rose-400" title={gatewaysError}>
              <AlertCircle className="h-3 w-3 shrink-0" />
              <span className="truncate">加载失败</span>
            </div>
          ) : orgGateways.length === 0 ? (
            <div className="inline-flex items-center gap-1 text-[11px] sm:text-xs text-[var(--text-muted)]">
              <span className="truncate">暂无绑定网关</span>
            </div>
          ) : gwOffline > 0 ? (
            <button
              type="button"
              onClick={() => onOpenWorkspace({ status: 'offline' })}
              className="inline-flex items-center gap-1 text-[11px] sm:text-xs font-medium text-rose-600 hover:underline dark:text-rose-400 cursor-pointer"
            >
              <WifiOff className="h-3 w-3 shrink-0" />
              <span className="truncate">查看 {gwOffline} 台离线</span>
            </button>
          ) : (
            <div className="inline-flex items-center gap-1 text-[11px] sm:text-xs text-emerald-600 dark:text-emerald-400">
              <Wifi className="h-3 w-3 shrink-0" />
              <span className="truncate">全部在线</span>
            </div>
          )}
        </Card>

        <Card className="flex flex-col justify-between gap-3 p-3.5 sm:p-5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[11px] sm:text-xs font-medium text-[var(--text-muted)]">固定设备</span>
            <MonitorCheck className="h-3.5 w-3.5 sm:h-4 sm:w-4 text-[var(--text-muted)] shrink-0" />
          </div>
          <div className="space-y-2">
            <div className="flex items-baseline gap-1">
              <span className="tabular-mono text-2xl sm:text-3xl font-semibold tracking-[-0.03em] text-[var(--text-primary)]">
                {initialLoading || devicesError ? '—' : devOnline}
              </span>
              {!initialLoading && !devicesError && (
                <span className="tabular-mono text-xs sm:text-sm text-[var(--text-muted)]">/ {fixedDevices.length}</span>
              )}
            </div>
            <ProgressBar
              value={initialLoading || devicesError ? 0 : devOnline}
              total={initialLoading || devicesError ? 0 : fixedDevices.length}
              tone={
                initialLoading || devicesError || fixedDevices.length === 0
                  ? 'muted'
                  : devOffline > 0
                    ? 'warning'
                    : 'info'
              }
            />
          </div>
          {initialLoading ? (
            <div className="text-[11px] sm:text-xs text-[var(--text-muted)]">正在加载…</div>
          ) : devicesError ? (
            <div className="inline-flex items-center gap-1 text-[11px] sm:text-xs text-rose-600 dark:text-rose-400" title={devicesError}>
              <AlertCircle className="h-3 w-3 shrink-0" />
              <span className="truncate">加载失败</span>
            </div>
          ) : fixedDevices.length === 0 ? (
            <div className="inline-flex items-center gap-1 text-[11px] sm:text-xs text-[var(--text-muted)]">
              <span className="truncate">暂无固定设备</span>
            </div>
          ) : devOffline > 0 ? (
            <div className="inline-flex items-center gap-1 text-[11px] sm:text-xs font-medium text-amber-600 dark:text-amber-400">
              <span className="truncate">{devOffline} 台离线</span>
            </div>
          ) : (
            <div className="inline-flex items-center gap-1 text-[11px] sm:text-xs text-emerald-600 dark:text-emerald-400">
              <span className="truncate">全部在线</span>
            </div>
          )}
        </Card>

        <Card className="flex flex-col justify-between gap-3 p-3.5 sm:p-5">
          <div className="flex items-center justify-between">
            <span className="text-[11px] sm:text-xs font-medium text-[var(--text-muted)]">部门</span>
            <Building2 className="h-3.5 w-3.5 sm:h-4 sm:w-4 text-[var(--text-muted)]" />
          </div>
          <div className="tabular-mono text-2xl sm:text-3xl font-semibold tracking-[-0.03em]">
            {initialLoading ? '—' : departments.length}
          </div>
          <button
            type="button"
            onClick={() => onOpenWorkspace()}
            className="inline-flex items-center gap-1 text-[11px] sm:text-xs font-medium text-[var(--accent-brand)] hover:underline cursor-pointer"
          >
            进入工作台 <ArrowRight className="h-3 w-3" />
          </button>
        </Card>

        <Card className="flex flex-col justify-between gap-3 p-3.5 sm:p-5">
          <div className="flex items-center justify-between">
            <span className="text-[11px] sm:text-xs font-medium text-[var(--text-muted)]">审计事件</span>
            <Server className="h-3.5 w-3.5 sm:h-4 sm:w-4 text-[var(--text-muted)]" />
          </div>
          <div className="tabular-mono text-2xl sm:text-3xl font-semibold tracking-[-0.03em]">
            {auditsQuery.isLoading || auditError ? '—' : audits.length}
          </div>
          <button
            type="button"
            onClick={onOpenAudits}
            className="inline-flex items-center gap-1 text-[11px] sm:text-xs font-medium text-[var(--accent-brand)] hover:underline cursor-pointer"
          >
            查看记录 <ArrowRight className="h-3 w-3" />
          </button>
        </Card>
      </div>

      {/* Main Grid */}
      <div className="grid grid-cols-1 gap-6 xl:grid-cols-[1.5fr_1fr]">
        {/* Gateway Fleet */}
        <Card className="overflow-hidden">
          <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-5 py-3.5">
            <div>
              <h2 className="text-sm font-semibold text-[var(--text-primary)]">网关运行状态</h2>
              <p className="text-xs text-[var(--text-muted)]">离线节点优先显示，点击进入工作台</p>
            </div>
            <Button size="xs" variant="ghost" onClick={() => onOpenWorkspace()}>
              全部网关 <ArrowRight className="h-3 w-3" />
            </Button>
          </div>
          {sortedGateways.length === 0 ? (
            <EmptyState icon={<Server className="h-5 w-5" />} title="暂无网关" description="当前组织下尚未绑定边缘网关。" />
          ) : (
            <div className="divide-y divide-[var(--border-subtle)]">
              {sortedGateways.map((gw) => {
                const online = gw.status === 'online' || Boolean(gw.connected);
                const dept = gw.canteenId ? deptMap.get(gw.canteenId) : null;
                const memPct =
                  gw.memoryTotalBytes && gw.memoryUsedBytes
                    ? Math.round((gw.memoryUsedBytes / gw.memoryTotalBytes) * 100)
                    : null;
                return (
                  <button
                    key={gw.gatewayId}
                    type="button"
                    onClick={() => onOpenWorkspace({ gateway: gw.gatewayId })}
                    className="flex w-full flex-col gap-3 px-5 py-3.5 text-left transition-colors hover:bg-[var(--bg-hover)]/60 sm:flex-row sm:items-center sm:justify-between cursor-pointer"
                  >
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="truncate text-sm font-medium text-[var(--text-primary)]">
                          {gw.name || gw.gatewayId}
                        </span>
                        <Badge tone={gw.meshPending ? 'warning' : online ? 'success' : 'danger'} dot>
                          {gw.meshPending ? '组网准备中' : online ? '在线' : '离线'}
                        </Badge>
                      </div>
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-muted)]">
                        {dept && <span className="truncate">{dept.name}</span>}
                        {gw.lanIp && <span className="tabular-mono">{gw.lanIp.split('/')[0]}</span>}
                        {gw.agentVersion && <span className="tabular-mono">v{gw.agentVersion}</span>}
                      </div>
                    </div>

                    <div className="flex items-center gap-4 text-xs text-[var(--text-secondary)] shrink-0">
                      {online ? (
                        <div className="flex items-center gap-3 tabular-mono">
                          {gw.cpuPercent != null && (
                            <span className="inline-flex items-center gap-1" title="CPU 使用率">
                              <Cpu className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                              {gw.cpuPercent.toFixed(1)}%
                            </span>
                          )}
                          {gw.memoryTotalBytes != null && gw.memoryUsedBytes != null && (
                            <span
                              className="inline-flex items-center gap-1"
                              title={`${formatBytes(gw.memoryUsedBytes)} / ${formatBytes(gw.memoryTotalBytes)}`}
                            >
                              <HardDrive className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                              {memPct}%
                            </span>
                          )}
                          {gw.uptimeSeconds != null && (
                            <span className="hidden sm:inline text-[var(--text-muted)]">
                              运行 {formatUptime(gw.uptimeSeconds)}
                            </span>
                          )}
                        </div>
                      ) : (
                        <span className="text-[11px] text-[var(--text-muted)]">离线 · 无实时指标</span>
                      )}
                      <ArrowRight className="h-4 w-4 text-[var(--text-muted)]" />
                    </div>
                  </button>
                );
              })}
            </div>
          )}
        </Card>

        {/* Recent Audits */}
        <Card className="overflow-hidden">
          <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-5 py-3.5">
            <div>
              <h2 className="text-sm font-semibold text-[var(--text-primary)]">最近操作</h2>
              <p className="text-xs text-[var(--text-muted)]">最新 6 条运维审计事件</p>
            </div>
            <Button size="xs" variant="ghost" onClick={onOpenAudits}>
              详情 <ArrowRight className="h-3 w-3" />
            </Button>
          </div>
          {auditError ? (
            <EmptyState title="无法加载最近操作" description={auditError} />
          ) : audits.length === 0 ? (
            <EmptyState title="暂无操作记录" description="产生扫描、远程会话或配置变更后将在此显示。" />
          ) : (
            <div className="divide-y divide-[var(--border-subtle)]">
              {audits.slice(0, 6).map((item, idx) => {
                const gwName = (item.gatewayId && gwMap.get(item.gatewayId)?.name) || item.gatewayId || '—';
                const tone =
                  item.outcome === 'failed' || item.outcome === 'denied'
                    ? 'danger'
                    : item.outcome === 'success' || item.outcome === 'completed'
                      ? 'success'
                      : 'neutral';
                return (
                  <div key={`${item.sessionId || ''}-${idx}`} className="flex items-start justify-between gap-3 px-5 py-3">
                    <div className="min-w-0 space-y-0.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-xs font-medium text-[var(--text-primary)]">
                          {actionLabel(item.action || item.type)}
                        </span>
                        <Badge tone={tone}>{auditResultLabel(item.outcome || item.result)}</Badge>
                      </div>
                      <div className="truncate text-[11px] text-[var(--text-muted)]">
                        {item.username || '—'} · {gwName}
                        {item.targetHost ? ` · ${item.targetHost}` : ''}
                      </div>
                    </div>
                    <span className="tabular-mono shrink-0 text-[11px] text-[var(--text-muted)]">
                      {formatShortTime(item.startedAt || item.createdAt)}
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </Card>
      </div>

      {/* Departments Grid */}
      <Card className="overflow-hidden">
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-5 py-3.5">
          <div>
            <h2 className="text-sm font-semibold text-[var(--text-primary)]">部门与网关分布</h2>
            <p className="text-xs text-[var(--text-muted)]">点击部门卡片可直接筛选对应网关</p>
          </div>
        </div>
        {departments.length === 0 ? (
          <EmptyState icon={<Building2 className="h-5 w-5" />} title="暂无部门" />
        ) : (
          <div className="grid grid-cols-1 gap-3 p-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
            {departments.map((dept) => {
              const dGateways = orgGateways.filter((g) => g.canteenId === dept.id);
              const dGwIds = new Set(dGateways.map((g) => g.gatewayId));
              const dFixed = fixedDevices.filter((d) => dGwIds.has(d.gatewayId)).length;
              const dOff = dGateways.filter((g) => g.status !== 'online' && !g.connected).length;
              const statusText =
                dGateways.length === 0
                  ? '未绑定网关'
                  : dOff === 0
                    ? '全部在线'
                    : dOff === dGateways.length
                      ? '全部离线'
                      : `${dOff} 台离线`;
              const dotClass =
                dGateways.length === 0 ? 'bg-slate-400' : dOff === 0 ? 'bg-emerald-500' : 'bg-rose-500';
              return (
                <button
                  key={dept.id}
                  type="button"
                  onClick={() => onOpenWorkspace({ department: dept.id })}
                  className="group flex flex-col justify-between rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-4 text-left transition-all hover:border-blue-300 hover:bg-[var(--bg-hover)]/40 dark:hover:border-blue-500/40 cursor-pointer"
                >
                  <div className="flex items-start justify-between gap-2">
                    <span className="text-sm font-medium text-[var(--text-primary)] break-words line-clamp-2">
                      {dept.name}
                    </span>
                    <span className={cn('mt-1.5 h-2 w-2 shrink-0 rounded-full', dotClass)} />
                  </div>
                  <div className="mt-4 flex items-center justify-between text-xs text-[var(--text-muted)]">
                    <span className="tabular-mono">
                      {dGateways.length} 网关 · {dFixed} 固定设备
                    </span>
                    <span className={cn(dOff > 0 ? 'text-rose-600 dark:text-rose-400 font-medium' : '')}>
                      {statusText}
                    </span>
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </Card>
    </div>
  );
}
