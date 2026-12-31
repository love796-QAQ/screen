import * as React from 'react';
import { AlertTriangle, Share2 } from 'lucide-react';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { CLIENT_STATE_LABELS } from '@/lib/labels';
import { formatDateTime } from '@/lib/time';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import type { ClientGrant, DeviceShareItem, EffectiveScope, HeadscaleClient, HeadscaleClientsResponse, PolicyStatus } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { cn } from '@/lib/cn';

type ClientView = 'pending' | 'registered' | 'routes' | 'history';

export function ClientsSubTab({
  onOpenSharesForClient,
  onOpenCreateShare,
  onChanged,
}: {
  onOpenSharesForClient: (clientId: string) => void;
  onOpenCreateShare: (opts: { client: string; subnet?: string }) => void;
  onChanged: () => void;
}) {
  const toast = useToast();
  const confirm = useConfirm();
  const [view, setView] = React.useState<ClientView>('pending');
  const [data, setData] = React.useState<HeadscaleClientsResponse>({ clients: [] });
  const [grants, setGrants] = React.useState<ClientGrant[]>([]);
  const [policyStatus, setPolicyStatus] = React.useState<PolicyStatus | null>(null);
  const [shares, setShares] = React.useState<DeviceShareItem[]>([]);
  const [loading, setLoading] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const [cRes, gRes, sRes] = await Promise.allSettled([
        apiJSON<HeadscaleClientsResponse>('/api/v1/admin/headscale/clients'),
        apiJSON<{ grants?: ClientGrant[]; status?: PolicyStatus }>('/api/v1/admin/headscale/client-grants'),
        apiJSON<{ items?: DeviceShareItem[] }>('/api/v1/device-shares?all=1'),
      ]);
      if (cRes.status === 'fulfilled') setData(cRes.value || { clients: [] });
      if (gRes.status === 'fulfilled') {
        setGrants(gRes.value?.grants || []);
        setPolicyStatus(gRes.value?.status || null);
      }
      if (sRes.status === 'fulfilled') {
        setShares(sRes.value?.items || []);
      }
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  const clients = React.useMemo(
    () => (data.clients || []).filter((c) => !c.system),
    [data.clients],
  );
  const pendingClients = clients.filter((c) => c.state === 'pending');
  const registeredClients = clients.filter((c) => c.state === 'registered' || c.state === 'cleanup_required');
  const historyClients = clients.filter(
    (c) => c.state !== 'pending' && c.state !== 'registered' && c.state !== 'cleanup_required',
  );
  const flattenedRoutes = React.useMemo(
    () =>
      clients.flatMap((c) =>
        (c.subnets || []).map((r) => ({ client: c, route: r })),
      ),
    [clients],
  );

  const runAction = async (
    body: Record<string, unknown>,
    title: string,
    message: string,
    confirmLabel: string,
    danger = false,
  ) => {
    const ok = await confirm({ title, message, confirmLabel, danger });
    if (!ok) return;
    try {
      const res = await apiJSON<{ policySynced?: boolean }>('/api/v1/admin/headscale/clients', {
        method: 'POST',
        json: body,
      });
      toast.success(res?.policySynced === false ? '变更已保存，策略同步待确认。' : '操作成功');
      await load();
      onChanged();
    } catch (err) {
      if (body.action === 'revoke') {
        await load();
        onChanged();
      }
      toast.error(getErrorMessage(err, '操作失败'));
    }
  };

  const scopeMatchesRoute = (scopes: EffectiveScope[], providerId: string, prefix: string): string[] => {
    const now = Date.now();
    const names = new Set<string>();
    for (const sc of scopes) {
      if (sc.clientId === providerId) continue;
      if (sc.expiresAt && Date.parse(sc.expiresAt) <= now) continue;
      const match =
        sc.scope === 'mesh' ||
        (sc.scope === 'provider' && sc.providerId === providerId) ||
        (sc.scope === 'subnet' && sc.providerId === providerId && sc.prefix === prefix);
      if (match) {
        const c = clients.find((x) => x.id === sc.clientId);
        names.add(c ? c.name || c.username : sc.clientId);
      }
    }
    return [...names];
  };

  const activeShareCount = (clientId: string) =>
    shares.filter((s) => s.client === clientId && (!s.expires || Date.parse(s.expires) > Date.now())).length;

  return (
    <div className="space-y-4">
      {(policyStatus?.lastError || policyStatus?.pendingSha256) && (
        <div className="flex items-start gap-2 rounded-xl border border-amber-200 bg-amber-50 px-3.5 py-2.5 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-950/30 dark:text-amber-200">
          <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
          <span>{policyStatus.lastError || '组网访问策略正在同步，请稍后确认生效状态。'}</span>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-1.5">
        {(
          [
            { key: 'pending', label: `待审批 (${pendingClients.length})` },
            { key: 'registered', label: `已入网 (${registeredClients.length})` },
            { key: 'routes', label: `子网路由 (${flattenedRoutes.length})` },
            { key: 'history', label: `历史记录 (${historyClients.length})` },
          ] as const
        ).map((t) => (
          <button
            key={t.key}
            type="button"
            onClick={() => setView(t.key)}
            className={cn(
              'rounded-lg px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer',
              view === t.key
                ? 'bg-blue-600 text-white'
                : 'bg-[var(--bg-surface)] border border-[var(--border-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]',
            )}
          >
            {t.label}
          </button>
        ))}
      </div>

      <Card className="overflow-hidden">
        {view === 'routes' ? (
          flattenedRoutes.length === 0 ? (
            <EmptyState title={loading ? '正在加载…' : '暂无子网路由申报'} />
          ) : (
            <>
              {/* Mobile cards: routes */}
              <div className="divide-y divide-[var(--border-subtle)] md:hidden">
                {flattenedRoutes.map(({ client: c, route: r }, i) => {
                  const effective = r.approved && r.serving && !r.reason;
                  const viewers = scopeMatchesRoute(data.effectiveScopes || [], c.id, r.prefix);
                  return (
                    <div key={`mr-${c.id}-${r.prefix}-${i}`} className="p-4 space-y-2.5 text-xs">
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <div className="text-sm font-medium text-[var(--text-primary)] break-words">
                            {c.name || c.username}
                          </div>
                          <div className="text-[11px] text-[var(--text-muted)]">{c.username}</div>
                        </div>
                        <Badge tone={effective ? 'success' : r.approved ? 'warning' : 'neutral'} className="shrink-0">
                          {effective ? '已生效' : r.approved ? '已批准 · 未生效' : r.reason ? '未批准' : '待审批'}
                        </Badge>
                      </div>
                      <div className="rounded-lg bg-[var(--bg-surface-subtle)]/60 px-3 py-2 space-y-1">
                        <div className="tabular-mono font-medium text-[var(--text-primary)]">{r.prefix}</div>
                        <div className="text-[11px] text-[var(--text-muted)]">
                          访问权限：{viewers.length > 0 ? viewers.join('、') : '暂未授权其他客户端'}
                        </div>
                        {r.reason && <div className="text-[11px] text-amber-700 dark:text-amber-300">{r.reason}</div>}
                      </div>
                      <div className="flex flex-wrap items-center justify-end gap-2 pt-0.5">
                        {effective && (
                          <Button size="xs" variant="secondary" onClick={() => onOpenCreateShare({ client: c.id, subnet: r.prefix })}>
                            <Share2 className="h-3 w-3" />
                            分享
                          </Button>
                        )}
                        {!r.approved ? (
                          <Button
                            size="xs"
                            variant="primary"
                            onClick={() =>
                              void runAction(
                                { action: 'approveRoute', id: c.id, prefix: r.prefix },
                                '批准子网路由',
                                `批准客户端「${c.name || c.username}」广播网段 ${r.prefix}？`,
                                '批准路由',
                              )
                            }
                          >
                            批准路由
                          </Button>
                        ) : (
                          <Button
                            size="xs"
                            variant="danger-ghost"
                            onClick={() =>
                              void runAction(
                                { action: 'disableRoute', id: c.id, prefix: r.prefix },
                                '停用子网路由',
                                `确定停用 ${c.name || c.username} 的路由 ${r.prefix}？`,
                                '停用',
                                true,
                              )
                            }
                          >
                            停用
                          </Button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>

              {/* Desktop table: routes */}
              <div className="hidden md:block overflow-x-auto">
                <table className="w-full min-w-[700px] text-left text-xs">
                  <thead>
                    <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                      <th className="px-4 py-3 font-medium">客户端</th>
                      <th className="px-4 py-3 font-medium">广播地址</th>
                      <th className="px-4 py-3 font-medium">路由状态</th>
                      <th className="px-4 py-3 font-medium">有访问权限的客户端</th>
                      <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-subtle)]">
                    {flattenedRoutes.map(({ client: c, route: r }, i) => {
                      const effective = r.approved && r.serving && !r.reason;
                      const viewers = scopeMatchesRoute(data.effectiveScopes || [], c.id, r.prefix);
                      return (
                        <tr key={`${c.id}-${r.prefix}-${i}`} className="hover:bg-[var(--bg-hover)]/40">
                          <td className="px-4 py-3">
                            <div className="font-medium text-[var(--text-primary)]">{c.name || c.username}</div>
                            <div className="text-[11px] text-[var(--text-muted)]">{c.username}</div>
                          </td>
                          <td className="px-4 py-3 tabular-mono font-medium">{r.prefix}</td>
                          <td className="px-4 py-3">
                            <Badge tone={effective ? 'success' : r.approved ? 'warning' : 'neutral'}>
                              {effective ? '已生效' : r.approved ? '已批准 · 未生效' : r.reason ? '未批准' : '待审批'}
                            </Badge>
                            {r.reason && <div className="mt-1 text-[11px] text-[var(--text-muted)]">{r.reason}</div>}
                          </td>
                          <td className="px-4 py-3 text-[var(--text-secondary)]">
                            {viewers.length > 0 ? viewers.join('、') : '—'}
                          </td>
                          <td className="px-4 py-3 text-right whitespace-nowrap">
                            <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                              {effective && (
                                <Button
                                  size="xs"
                                  variant="ghost"
                                  onClick={() => onOpenCreateShare({ client: c.id, subnet: r.prefix })}
                                >
                                  <Share2 className="h-3 w-3" />
                                  分享
                                </Button>
                              )}
                              {!r.approved ? (
                                <Button
                                  size="xs"
                                  variant="primary"
                                  onClick={() =>
                                    void runAction(
                                      { action: 'approveRoute', id: c.id, prefix: r.prefix },
                                      '批准子网路由',
                                      `批准客户端「${c.name || c.username}」广播网段 ${r.prefix}？`,
                                      '批准路由',
                                    )
                                  }
                                >
                                  批准路由
                                </Button>
                              ) : (
                                <Button
                                  size="xs"
                                  variant="danger-ghost"
                                  onClick={() =>
                                    void runAction(
                                      { action: 'disableRoute', id: c.id, prefix: r.prefix },
                                      '停用子网路由',
                                      `确定停用 ${c.name || c.username} 的路由 ${r.prefix}？`,
                                      '停用',
                                      true,
                                    )
                                  }
                                >
                                  停用
                                </Button>
                              )}
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </>
          )
        ) : (
          (() => {
            const list =
              view === 'pending' ? pendingClients : view === 'registered' ? registeredClients : historyClients;
            if (list.length === 0) {
              return <EmptyState title={loading ? '正在加载…' : '暂无记录'} />;
            }
            return (
              <>
                {/* Mobile cards: clients */}
                <div className="divide-y divide-[var(--border-subtle)] md:hidden">
                  {list.map((c) => {
                    const hasMesh = grants.some((g) => g.clientId === c.id && g.scope === 'mesh');
                    const hasAll = grants.some((g) => g.clientId === c.id && g.scope === 'all');
                    const servingRoutes = (c.subnets || []).filter((r) => r.approved && r.serving && !r.reason).length;
                    const shareCount = activeShareCount(c.id);
                    const stateTone =
                      c.state === 'registered'
                        ? 'success'
                        : c.state === 'pending'
                          ? 'warning'
                        : c.state === 'cleanup_required'
                          ? 'warning'
                          : c.state === 'revoked' || c.state === 'rejected'
                            ? 'danger'
                            : 'neutral';
                    return (
                      <div key={`mc-${c.id}`} className="p-4 space-y-2.5 text-xs">
                        <div className="flex items-start justify-between gap-2">
                          <div className="min-w-0">
                            <div className="text-sm font-medium text-[var(--text-primary)] break-words">
                              {c.name || '未命名客户端'}
                            </div>
                            <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">
                              {c.username} · <span className="tabular-mono">{formatDateTime(c.createdAt)}</span>
                            </div>
                          </div>
                          <Badge tone={stateTone} dot className="shrink-0">
                            {CLIENT_STATE_LABELS[c.state] || c.state}
                          </Badge>
                        </div>

                        {view === 'registered' && c.state === 'registered' && (
                          <div className="flex flex-wrap gap-1.5">
                            <Badge tone={hasMesh ? 'purple' : 'neutral'}>{hasMesh ? '完全互访' : '普通接入'}</Badge>
                            {hasAll && <Badge tone="info">全部可授权网关</Badge>}
                            {servingRoutes > 0 && <Badge tone="success">提供路由 {servingRoutes}</Badge>}
                            {shareCount > 0 && (
                              <button type="button" onClick={() => onOpenSharesForClient(c.id)} className="cursor-pointer">
                                <Badge tone="info">有效分享 {shareCount}</Badge>
                              </button>
                            )}
                          </div>
                        )}

                        <div className="flex flex-wrap items-center justify-end gap-2 pt-0.5">
                          {c.state === 'pending' && (
                            <>
                              <Button
                                size="xs"
                                variant="danger-ghost"
                                onClick={() =>
                                  void runAction(
                                    { action: 'reject', id: c.id },
                                    '驳回入网申请',
                                    `确定驳回「${c.name || c.username}」的申请？`,
                                    '驳回',
                                    true,
                                  )
                                }
                              >
                                驳回
                              </Button>
                              <Button
                                size="xs"
                                variant="primary"
                                onClick={() =>
                                  void runAction(
                                    { action: 'approve', id: c.id },
                                    '批准入网申请',
                                    `确定批准客户端「${c.name || c.username}」加入组网？`,
                                    '批准入网',
                                  )
                                }
                              >
                                批准
                              </Button>
                            </>
                          )}
                          {c.state === 'registered' && (
                            <>
                              <Button
                                size="xs"
                                variant="danger-ghost"
                                onClick={() =>
                                  void runAction(
                                    { action: 'revoke', id: c.id },
                                    '撤销入网',
                                    `确定撤销「${c.name || c.username}」的组网接入权限？`,
                                    '撤销',
                                    true,
                                  )
                                }
                              >
                                撤销
                              </Button>
                              <Button
                                size="xs"
                                variant="secondary"
                                onClick={() => onOpenCreateShare({ client: c.id })}
                              >
                                <Share2 className="h-3 w-3" />
                                分享
                              </Button>
                            </>
                          )}
                          {c.state === 'cleanup_required' && (
                            <Button
                              size="xs"
                              variant="secondary"
                              onClick={() =>
                                void runAction(
                                  { action: 'revoke', id: c.id },
                                  '清理组网节点',
                                  `确定清理「${c.name || c.username}」残留的组网节点身份？`,
                                  '清理节点',
                                  true,
                                )
                              }
                            >
                              清理节点
                            </Button>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>

                {/* Desktop table: clients */}
                <div className="hidden md:block overflow-x-auto">
                  <table className="w-full min-w-[680px] text-left text-xs">
                    <thead>
                      <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                        <th className="px-4 py-3 font-medium">客户端</th>
                        <th className="px-4 py-3 font-medium">状态</th>
                        {view === 'registered' && <th className="px-4 py-3 font-medium">访问能力</th>}
                        <th className="px-4 py-3 font-medium">申请时间</th>
                        <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--border-subtle)]">
                      {list.map((c) => {
                        const hasMesh = grants.some((g) => g.clientId === c.id && g.scope === 'mesh');
                        const hasAll = grants.some((g) => g.clientId === c.id && g.scope === 'all');
                        const servingRoutes = (c.subnets || []).filter((r) => r.approved && r.serving && !r.reason).length;
                        const shareCount = activeShareCount(c.id);
                        const stateTone =
                          c.state === 'registered'
                            ? 'success'
                            : c.state === 'pending'
                              ? 'warning'
                          : c.state === 'cleanup_required'
                            ? 'warning'
                            : c.state === 'revoked' || c.state === 'rejected'
                                ? 'danger'
                                : 'neutral';
                        return (
                          <tr key={c.id} className="hover:bg-[var(--bg-hover)]/40">
                            <td className="px-4 py-3 align-top">
                              <div className="font-medium text-[var(--text-primary)]">{c.name || '未命名客户端'}</div>
                              <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">{c.username}</div>
                            </td>
                            <td className="px-4 py-3 align-top">
                              <Badge tone={stateTone} dot>
                                {CLIENT_STATE_LABELS[c.state] || c.state}
                              </Badge>
                            </td>
                            {view === 'registered' && (
                              <td className="px-4 py-3 align-top">
                                {c.state === 'registered' ? (
                                  <div className="flex flex-wrap gap-1">
                                    <Badge tone={hasMesh ? 'purple' : 'neutral'}>{hasMesh ? '完全互访' : '普通接入'}</Badge>
                                    {hasAll && <Badge tone="info">全部可授权网关</Badge>}
                                    {servingRoutes > 0 && <Badge tone="success">提供路由 {servingRoutes}</Badge>}
                                    {shareCount > 0 && (
                                      <button
                                        type="button"
                                        onClick={() => onOpenSharesForClient(c.id)}
                                        className="cursor-pointer"
                                      >
                                        <Badge tone="info">有效分享 {shareCount}</Badge>
                                      </button>
                                    )}
                                  </div>
                                ) : (
                                  <span className="text-[var(--text-muted)]">—</span>
                                )}
                              </td>
                            )}
                            <td className="px-4 py-3 align-top tabular-mono text-[var(--text-muted)]">
                              {formatDateTime(c.createdAt)}
                            </td>
                            <td className="px-4 py-3 align-top text-right whitespace-nowrap">
                              <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                                {c.state === 'pending' && (
                                  <>
                                    <Button
                                      size="xs"
                                      variant="primary"
                                      onClick={() =>
                                        void runAction(
                                          { action: 'approve', id: c.id },
                                          '批准入网申请',
                                          `确定批准客户端「${c.name || c.username}」加入组网？`,
                                          '批准入网',
                                        )
                                      }
                                    >
                                      批准
                                    </Button>
                                    <Button
                                      size="xs"
                                      variant="danger-ghost"
                                      onClick={() =>
                                        void runAction(
                                          { action: 'reject', id: c.id },
                                          '驳回入网申请',
                                          `确定驳回「${c.name || c.username}」的申请？`,
                                          '驳回',
                                          true,
                                        )
                                      }
                                    >
                                      驳回
                                    </Button>
                                  </>
                                )}
                                {c.state === 'registered' && (
                                  <>
                                    <Button
                                      size="xs"
                                      variant="secondary"
                                      onClick={() => onOpenCreateShare({ client: c.id })}
                                    >
                                      <Share2 className="h-3 w-3" />
                                      分享
                                    </Button>
                                    <Button
                                      size="xs"
                                      variant="danger-ghost"
                                      onClick={() =>
                                        void runAction(
                                          { action: 'revoke', id: c.id },
                                          '撤销入网',
                                          `确定撤销「${c.name || c.username}」的组网接入权限？`,
                                          '撤销',
                                          true,
                                        )
                                      }
                                    >
                                      撤销
                                    </Button>
                                  </>
                                )}
                                {c.state === 'cleanup_required' && (
                                  <Button
                                    size="xs"
                                    variant="secondary"
                                    onClick={() =>
                                      void runAction(
                                        { action: 'revoke', id: c.id },
                                        '清理组网节点',
                                        `确定清理「${c.name || c.username}」残留的组网节点身份？`,
                                        '清理节点',
                                        true,
                                      )
                                    }
                                  >
                                    清理节点
                                  </Button>
                                )}
                              </div>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              </>
            );
          })()
        )}
      </Card>
    </div>
  );
}
