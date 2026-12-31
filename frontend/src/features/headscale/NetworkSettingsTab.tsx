import * as React from 'react';
import { AlertTriangle, RefreshCw } from 'lucide-react';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { NODE_CONNECTION_LABELS } from '@/lib/labels';
import { formatDateTime } from '@/lib/time';
import type { HeadscaleClient, HeadscaleNode, HeadscaleStatus } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { CopyButton } from '@/components/ui/CopyButton';
import { cn } from '@/lib/cn';
import { useConfirm } from '@/context/ConfirmContext';
import { useToast } from '@/context/ToastContext';
import { ClientsSubTab } from './ClientsSubTab';
import { GrantsSubTab } from './GrantsSubTab';
import { SharesSubTab } from './SharesSubTab';
import { DerpSubTab } from './DerpSubTab';

type NetTab = 'overview' | 'clients' | 'grants' | 'shares' | 'derp';

export function NetworkSettingsTab({
  onOpenDeviceShare,
}: {
  onOpenDeviceShare: (opts: { client?: string; subnet?: string }) => void;
}) {
  const confirm = useConfirm();
  const toast = useToast();
  const [tab, setTab] = React.useState<NetTab>('overview');
  const [status, setStatus] = React.useState<HeadscaleStatus | null>(null);
  const [nodes, setNodes] = React.useState<HeadscaleNode[]>([]);
  const [clients, setClients] = React.useState<HeadscaleClient[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [shareClientFilter, setShareClientFilter] = React.useState<string | undefined>(undefined);
  const [deletingNodeId, setDeletingNodeId] = React.useState<string | null>(null);

  const load = React.useCallback(async () => {
    setLoading(true);
    const [sRes, nRes, cRes] = await Promise.allSettled([
      apiJSON<HeadscaleStatus>('/api/v1/admin/headscale/status'),
      apiJSON<{ nodes?: HeadscaleNode[] }>('/api/v1/admin/headscale/nodes'),
      apiJSON<{ clients?: HeadscaleClient[] }>('/api/v1/admin/headscale/clients'),
    ]);
    if (sRes.status === 'fulfilled') setStatus(sRes.value);
    if (nRes.status === 'fulfilled') setNodes(nRes.value?.nodes || []);
    if (cRes.status === 'fulfilled') setClients(cRes.value?.clients || []);
    setLoading(false);
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  const pendingCount = clients.filter((c) => !c.system && c.state === 'pending').length;
  const registeredCount = clients.filter((c) => !c.system && c.state === 'registered').length;
  const onlineCount = nodes.filter((n) => n.online).length;
  const hasOrphans = nodes.some((n) => Boolean(n.orphanToken));

  const cleanupOrphan = async (node: HeadscaleNode) => {
    if (!node.orphanToken) return;
    const nodeId = String(node.id);
    const ok = await confirm({
      title: '清理未关联节点',
      message: `确定清理未关联节点「${node.givenName || node.name || nodeId}」？此操作会从组网中删除该节点。`,
      confirmLabel: '清理节点',
      danger: true,
    });
    if (!ok) return;
    setDeletingNodeId(nodeId);
    try {
      const result = await apiJSON<{ deleted: boolean; auditWarning?: boolean }>('/api/v1/admin/headscale/nodes', {
        method: 'DELETE',
        json: { nodeId, orphanToken: node.orphanToken },
      });
      if (!result?.deleted) throw new Error('未确认节点已删除，请刷新核对');
      if (result.auditWarning) toast.warning('节点已清理，审计记录写入失败，请核对管理端日志');
      else toast.success('未关联节点已清理');
      setNodes((current) => current.filter((n) => String(n.id) !== nodeId));
    } catch (err) {
      toast.error(getErrorMessage(err, '清理节点失败'));
    } finally {
      await load();
      setDeletingNodeId(null);
    }
  };

  const clientByNodeId = React.useMemo(() => {
    const map = new Map<string, HeadscaleClient>();
    for (const c of clients) {
      if (c.nodeId !== undefined) map.set(String(c.nodeId), c);
    }
    return map;
  }, [clients]);

  const lowStorage =
    status?.storage &&
    (status.storage.available < 1073741824 || status.storage.available / status.storage.total < 0.1);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {(
            [
              { key: 'overview', label: '组网概览' },
              { key: 'clients', label: `客户端管理${pendingCount > 0 ? ` (${pendingCount})` : ''}` },
              { key: 'grants', label: '访问授权' },
              { key: 'shares', label: '设备分享' },
              { key: 'derp', label: '中继管理' },
            ] as const
          ).map((t) => (
            <button
              key={t.key}
              type="button"
              onClick={() => setTab(t.key)}
              className={cn(
                'rounded-lg px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer',
                tab === t.key
                  ? 'bg-[var(--accent-soft)] text-blue-700 border border-[var(--accent-border)] dark:text-blue-300'
                  : 'border border-transparent text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]',
              )}
            >
              {t.label}
            </button>
          ))}
        </div>
        <Button size="xs" variant="secondary" loading={loading} onClick={() => void load()}>
          <RefreshCw className="h-3.5 w-3.5" />
          刷新
        </Button>
      </div>

      {tab === 'overview' && (
        <div className="space-y-4">
          {status?.compatibility === 'below_minimum' && (
            <div className="flex items-center gap-2 rounded-xl border border-amber-200 bg-amber-50 px-3.5 py-2.5 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-950/30 dark:text-amber-200">
              <AlertTriangle className="h-4 w-4 shrink-0" />
              Headscale 版本（{status.version}）低于建议的最低版本 0.29.8。
            </div>
          )}
          {lowStorage && status?.storage && (
            <div className="flex items-center gap-2 rounded-xl border border-rose-200 bg-rose-50 px-3.5 py-2.5 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/30 dark:text-rose-200">
              <AlertTriangle className="h-4 w-4 shrink-0" />
              组网节点可用磁盘空间不足（剩余 {(status.storage.available / 1073741824).toFixed(2)} GB），请及时清理。
            </div>
          )}

          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <Card className="p-4">
              <div className="text-xs text-[var(--text-muted)]">全部节点</div>
              <div className="mt-1 tabular-mono text-2xl font-semibold">{nodes.length}</div>
            </Card>
            <Card className="p-4">
              <div className="text-xs text-[var(--text-muted)]">在线节点</div>
              <div className="mt-1 tabular-mono text-2xl font-semibold text-emerald-600 dark:text-emerald-400">
                {onlineCount}
              </div>
            </Card>
            <button type="button" onClick={() => setTab('clients')} className="text-left cursor-pointer">
              <Card className="p-4 hover:border-blue-300 dark:hover:border-blue-500/40 transition-colors">
                <div className="text-xs text-[var(--text-muted)]">已入网客户端</div>
                <div className="mt-1 tabular-mono text-2xl font-semibold">{registeredCount}</div>
              </Card>
            </button>
            <button type="button" onClick={() => setTab('clients')} className="text-left cursor-pointer">
              <Card className="p-4 hover:border-blue-300 dark:hover:border-blue-500/40 transition-colors">
                <div className="text-xs text-[var(--text-muted)]">待审批申请</div>
                <div className={cn('mt-1 tabular-mono text-2xl font-semibold', pendingCount > 0 && 'text-amber-600 dark:text-amber-400')}>
                  {pendingCount}
                </div>
              </Card>
            </button>
          </div>

          <Card className="overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-4 py-3 text-xs">
              <span className="font-semibold text-[var(--text-primary)]">组网节点</span>
              <span className="tabular-mono text-[var(--text-muted)]">
                {status?.version ? `Headscale ${status.version}` : ''}
                {status?.managementVersion ? ` · 管理端 v${status.managementVersion}` : ''}
              </span>
            </div>
            {nodes.length === 0 ? (
              <EmptyState title="暂无组网节点" />
            ) : (
              <>
                {/* Mobile vertical cards */}
                <div className="divide-y divide-[var(--border-subtle)] md:hidden">
                  {nodes.map((n) => {
                    const client = clientByNodeId.get(String(n.id));
                    const nodeLabel =
                      n.gatewayName || (!client?.system && client?.name) || n.givenName || n.name || '未命名节点';
                    const nodeType = client?.system
                      ? '管理端专用'
                      : client
                        ? `客户端 · ${client.username}`
                        : n.gatewayName || n.name === 'canteen-agent'
                          ? '大屏网关'
                          : '其他节点';
                    const conn = n.online && n.connection ? NODE_CONNECTION_LABELS[n.connection] : null;
                    return (
                      <div key={`m-${String(n.id)}`} className="p-4 space-y-2.5 text-xs">
                        <div className="flex items-start justify-between gap-2">
                          <div className="min-w-0">
                            <div className="text-sm font-medium text-[var(--text-primary)] break-words" title={nodeLabel}>
                              {nodeLabel}
                            </div>
                            <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--text-muted)]">
                              <span>{nodeType}</span>
                              {n.orphanToken && <Badge tone="warning">未关联</Badge>}
                              {conn && (
                                <Badge
                                  tone={
                                    conn.tone === 'good'
                                      ? 'success'
                                      : conn.tone === 'via'
                                        ? 'info'
                                        : conn.tone === 'waiting'
                                          ? 'warning'
                                          : 'neutral'
                                  }
                                >
                                  {conn.label}
                                </Badge>
                              )}
                            </div>
                          </div>
                          <Badge tone={n.online ? 'success' : 'danger'} dot className="shrink-0">
                            {n.online ? '在线' : '离线'}
                          </Badge>
                        </div>

                        {(n.ipAddresses || []).length > 0 && (
                          <div className="space-y-1 rounded-lg bg-[var(--bg-surface-subtle)]/60 p-2.5">
                            {(n.ipAddresses || []).map((ip) => (
                              <div key={ip} className="flex items-center justify-between gap-2 tabular-mono">
                                <span className="min-w-0 break-all text-[11px] text-[var(--text-primary)]" title={ip}>
                                  {ip}
                                </span>
                                <CopyButton value={ip} label={ip.includes(':') ? 'IPv6' : 'IPv4'} size="xs" />
                              </div>
                            ))}
                          </div>
                        )}

                        <details className="group text-[11px] text-[var(--text-muted)]">
                          <summary className="cursor-pointer select-none text-blue-600 dark:text-blue-400">
                            节点详情
                          </summary>
                          <div className="mt-1.5 space-y-1 rounded-lg border border-[var(--border-subtle)] p-2.5">
                            <div className="flex justify-between gap-2">
                              <span>节点 ID</span>
                              <span className="tabular-mono">{n.id}</span>
                            </div>
                            <div className="flex justify-between gap-2">
                              <span>首选中继</span>
                              <span>{n.preferredRelay || '—'}</span>
                            </div>
                            <div className="flex justify-between gap-2">
                              <span>最后在线</span>
                              <span className="tabular-mono">{n.online ? '当前在线' : formatDateTime(n.lastSeen)}</span>
                            </div>
                          </div>
                        </details>
                        {n.orphanToken && (
                          <div className="flex justify-end">
                            <Button
                              size="xs"
                              variant="danger-ghost"
                              loading={deletingNodeId === String(n.id)}
                              disabled={deletingNodeId !== null && deletingNodeId !== String(n.id)}
                              onClick={() => void cleanupOrphan(n)}
                            >
                              清理节点
                            </Button>
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>

                {/* Desktop table */}
                <div className="hidden md:block overflow-x-auto">
                  <table className="w-full min-w-[780px] text-left text-xs">
                    <thead>
                      <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                        <th className="px-4 py-2.5 font-medium">节点名称</th>
                        <th className="px-4 py-2.5 font-medium">类型</th>
                        <th className="px-4 py-2.5 font-medium">组网地址</th>
                        <th className="px-4 py-2.5 font-medium">首选中继</th>
                        <th className="px-4 py-2.5 font-medium">连接方式</th>
                        <th className="px-4 py-2.5 font-medium">状态</th>
                        <th className="px-4 py-2.5 font-medium">最后在线</th>
                        {hasOrphans && <th className="px-4 py-2.5 font-medium text-right">操作</th>}
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--border-subtle)]">
                      {nodes.map((n) => {
                        const client = clientByNodeId.get(String(n.id));
                        const nodeLabel =
                          n.gatewayName || (!client?.system && client?.name) || n.givenName || n.name || '未命名节点';
                        const nodeType = client?.system
                          ? '管理端专用'
                          : client
                            ? `客户端 · ${client.username}`
                            : n.gatewayName || n.name === 'canteen-agent'
                              ? '大屏网关'
                              : '其他节点';
                        const conn = n.online && n.connection ? NODE_CONNECTION_LABELS[n.connection] : null;
                        return (
                          <tr key={String(n.id)} className="hover:bg-[var(--bg-hover)]/40">
                            <td className="px-4 py-2.5">
                              <div className="flex flex-wrap items-center gap-1.5 font-medium text-[var(--text-primary)]" title={nodeLabel}>
                                {nodeLabel}
                                {n.orphanToken && <Badge tone="warning">未关联</Badge>}
                              </div>
                              <div className="tabular-mono text-[10px] text-[var(--text-muted)]">ID {n.id}</div>
                            </td>
                            <td className="px-4 py-2.5 text-[var(--text-secondary)]">{nodeType}</td>
                            <td className="px-4 py-2.5">
                              <div className="flex flex-col gap-1">
                                {(n.ipAddresses || []).map((ip) => (
                                  <span key={ip} className="inline-flex items-center gap-1 tabular-mono">
                                    <span className="break-all" title={ip}>{ip}</span>
                                    <CopyButton value={ip} label={ip.includes(':') ? 'IPv6' : 'IPv4'} size="xs" />
                                  </span>
                                ))}
                              </div>
                            </td>
                            <td className="px-4 py-2.5 text-[var(--text-secondary)]">{n.preferredRelay || '—'}</td>
                            <td className="px-4 py-2.5">
                              {conn ? (
                                <Badge
                                  tone={
                                    conn.tone === 'good'
                                      ? 'success'
                                      : conn.tone === 'via'
                                        ? 'info'
                                        : conn.tone === 'waiting'
                                          ? 'warning'
                                          : 'neutral'
                                  }
                                >
                                  {conn.label}
                                </Badge>
                              ) : (
                                <span className="text-[var(--text-muted)]">—</span>
                              )}
                            </td>
                            <td className="px-4 py-2.5">
                              <Badge tone={n.online ? 'success' : 'danger'} dot>
                                {n.online ? '在线' : '离线'}
                              </Badge>
                            </td>
                            <td className="px-4 py-2.5 tabular-mono text-[var(--text-muted)]">
                              {n.online ? '当前在线' : formatDateTime(n.lastSeen)}
                            </td>
                            {hasOrphans && (
                              <td className="px-4 py-2.5 text-right">
                                {n.orphanToken && (
                                  <Button
                                    size="xs"
                                    variant="danger-ghost"
                                    loading={deletingNodeId === String(n.id)}
                                    disabled={deletingNodeId !== null && deletingNodeId !== String(n.id)}
                                    onClick={() => void cleanupOrphan(n)}
                                  >
                                    清理节点
                                  </Button>
                                )}
                              </td>
                            )}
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
      )}

      {tab === 'clients' && (
        <ClientsSubTab
          onOpenSharesForClient={(clientId) => {
            setShareClientFilter(clientId);
            setTab('shares');
          }}
          onOpenCreateShare={onOpenDeviceShare}
          onChanged={() => void load()}
        />
      )}
      {tab === 'grants' && <GrantsSubTab />}
      {tab === 'shares' && <SharesSubTab initialClientFilter={shareClientFilter} />}
      {tab === 'derp' && <DerpSubTab />}
    </div>
  );
}
