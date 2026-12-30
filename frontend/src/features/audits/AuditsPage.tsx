import * as React from 'react';
import { useQuery } from '@tanstack/react-query';
import { ChevronLeft, ChevronRight, RefreshCw, ScrollText, Search } from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { useOrg } from '@/context/OrgContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { actionLabel, auditResultLabel } from '@/lib/labels';
import { formatDateTime } from '@/lib/time';
import type { AuditRecord } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Input } from '@/components/ui/FormControls';
import { Button } from '@/components/ui/Button';

const PAGE_SIZE = 10;

function formatTarget(host?: string, port?: number): string {
  if (!host) return '—';
  const h = host.includes(':') ? `[${host}]` : host;
  return port ? `${h}:${port}` : h;
}

function shortenSession(id?: string): string {
  if (!id) return '—';
  if (id.length <= 20) return id;
  return `${id.slice(0, 8)}…${id.slice(-4)}`;
}

export function AuditsPage() {
  const { identity } = useAuth();
  const { activeOrgId, orgSwitchNonce } = useOrg();
  const userKey = identity?.id || identity?.userId || identity?.username || '';
  const [search, setSearch] = React.useState('');
  const [page, setPage] = React.useState(1);

  const auditsQuery = useQuery({
    queryKey: ['org', userKey, activeOrgId, 'audits'],
    enabled: Boolean(userKey),
    queryFn: async ({ signal }) => {
      const url = activeOrgId
        ? `/api/v1/audits?organizationId=${encodeURIComponent(activeOrgId)}`
        : '/api/v1/audits';
      const data = await apiJSON<AuditRecord[] | { items?: AuditRecord[] }>(url, { signal });
      return unwrapList(data);
    },
  });

  const rows = auditsQuery.data ?? [];
  const loading = auditsQuery.isFetching;
  const error = auditsQuery.isError ? getErrorMessage(auditsQuery.error, '加载审计日志失败') : '';
  const load = React.useCallback(async () => {
    setPage(1);
    await auditsQuery.refetch();
  }, [auditsQuery]);

  React.useEffect(() => {
    setPage(1);
  }, [activeOrgId, orgSwitchNonce]);

  const filtered = React.useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return rows;
    return rows.filter((r) =>
      [
        r.username,
        r.userId,
        r.canteenName,
        r.gatewayId,
        r.sessionId,
        r.targetHost,
        r.type,
        actionLabel(r.action || r.type),
        auditResultLabel(r.outcome),
        auditResultLabel(r.result),
      ]
        .filter(Boolean)
        .some((v) => String(v).toLowerCase().includes(q)),
    );
  }, [rows, search]);

  const totalPages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
  const safePage = Math.min(page, totalPages);
  const paged = filtered.slice((safePage - 1) * PAGE_SIZE, safePage * PAGE_SIZE);

  return (
    <div className="mx-auto max-w-[1440px] space-y-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h2 className="text-lg font-semibold tracking-tight text-[var(--text-primary)]">操作审计</h2>
          <p className="text-xs text-[var(--text-muted)]">追踪当前组织下的扫描、会话连接、文件操作及配置变更</p>
        </div>
        <div className="flex items-center gap-2">
          <div className="relative flex-1 sm:w-72">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
            <Input
              type="search"
              value={search}
              onChange={(e) => {
                setSearch(e.target.value);
                setPage(1);
              }}
              placeholder="筛选操作人、动作、目标、网关或结果…"
              className="pl-8 h-9 text-xs"
            />
          </div>
          <Button variant="secondary" size="sm" onClick={() => void load()} loading={loading}>
            <RefreshCw className="h-3.5 w-3.5" />
            刷新
          </Button>
        </div>
      </div>

      <Card className="overflow-hidden">
        {error ? (
          <EmptyState icon={<ScrollText className="h-5 w-5" />} title="加载失败" description={error} />
        ) : paged.length === 0 ? (
          <EmptyState
            icon={<ScrollText className="h-5 w-5" />}
            title={loading ? '正在加载审计日志…' : '暂无匹配的审计记录'}
            description={search ? '请尝试调整筛选关键词。' : '产生运维操作后将在此记录。'}
          />
        ) : (
          <div className="overflow-x-auto">
            <table className="compact-list w-full min-w-[780px] text-left text-xs">
              <thead>
                <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                  <th className="px-4 py-3 font-medium">操作人 / 部门</th>
                  <th className="px-4 py-3 font-medium">操作 / 目标</th>
                  <th className="px-4 py-3 font-medium">网关 / 会话</th>
                  <th className="px-4 py-3 font-medium">开始 / 结束时间</th>
                  <th className="px-4 py-3 font-medium">结果</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-subtle)]">
                {paged.map((r, i) => {
                  const outcome = r.outcome || '';
                  const result = r.result || '';
                  const tone =
                    outcome === 'failed' || outcome === 'denied'
                      ? 'danger'
                      : outcome === 'success' || outcome === 'completed'
                        ? 'success'
                        : 'neutral';
                  return (
                    <tr key={`${r.sessionId || ''}-${i}`} className="hover:bg-[var(--bg-hover)]/40 transition-colors">
                      <td className="px-4 py-3 align-top">
                        <div className="font-medium text-[var(--text-primary)]" title={r.userId || ''}>
                          {r.username || '—'}
                        </div>
                        <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">{r.canteenName || '—'}</div>
                      </td>
                      <td data-label="操作 / 目标" className="px-4 py-3 align-top">
                        <div className="font-medium text-[var(--text-primary)]">{actionLabel(r.action || r.type)}</div>
                        <div className="mt-0.5 tabular-mono text-[11px] text-[var(--text-muted)] break-all">
                          {formatTarget(r.targetHost, r.targetPort)}
                        </div>
                      </td>
                      <td data-label="网关 / 会话" className="px-4 py-3 align-top">
                        <div className="tabular-mono text-[var(--text-primary)]">{r.gatewayId || '—'}</div>
                        <div className="mt-0.5 tabular-mono text-[11px] text-[var(--text-muted)]" title={r.sessionId || ''}>
                          {shortenSession(r.sessionId)}
                        </div>
                      </td>
                      <td data-label="开始 / 结束时间" className="px-4 py-3 align-top tabular-mono text-[11px] text-[var(--text-secondary)]">
                        <div>{formatDateTime(r.startedAt || r.createdAt)}</div>
                        {r.endedAt && <div className="mt-0.5 text-[var(--text-muted)]">{formatDateTime(r.endedAt)}</div>}
                      </td>
                      <td data-label="结果" className="px-4 py-3 align-top">
                        <div className="flex flex-col items-start gap-1">
                          <Badge tone={tone}>{auditResultLabel(outcome || result)}</Badge>
                          {result && result !== outcome && (
                            <span className="text-[11px] text-[var(--text-muted)]">{auditResultLabel(result)}</span>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}

        {filtered.length > 0 && (
          <div className="flex items-center justify-between border-t border-[var(--border-subtle)] px-4 py-3 text-xs text-[var(--text-muted)]">
            <span className="tabular-mono">
              共 {filtered.length} 条 · 第 {safePage} / {totalPages} 页
            </span>
            <div className="flex items-center gap-1.5">
              <Button
                variant="secondary"
                size="xs"
                disabled={safePage <= 1}
                onClick={() => setPage((p) => Math.max(1, p - 1))}
              >
                <ChevronLeft className="h-3.5 w-3.5" />
                上一页
              </Button>
              <Button
                variant="secondary"
                size="xs"
                disabled={safePage >= totalPages}
                onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
              >
                下一页
                <ChevronRight className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>
        )}
      </Card>
    </div>
  );
}
