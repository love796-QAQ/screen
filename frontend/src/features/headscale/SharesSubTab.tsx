import * as React from 'react';
import { Clock, Search, Trash2 } from 'lucide-react';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { formatDateTime } from '@/lib/time';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import type { DeviceShareEvent, DeviceShareItem } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Field, Input, Select } from '@/components/ui/FormControls';
import { cn } from '@/lib/cn';

export function SharesSubTab({ initialClientFilter }: { initialClientFilter?: string }) {
  const toast = useToast();
  const confirm = useConfirm();

  const [subTab, setSubTab] = React.useState<'active' | 'events'>('active');
  const [items, setItems] = React.useState<DeviceShareItem[]>([]);
  const [events, setEvents] = React.useState<DeviceShareEvent[]>([]);
  const [loading, setLoading] = React.useState(false);

  const [search, setSearch] = React.useState('');
  const [sourceFilter, setSourceFilter] = React.useState(initialClientFilter ? `client:${initialClientFilter}` : '');
  const [serviceFilter, setServiceFilter] = React.useState('');
  const [actionFilter, setActionFilter] = React.useState('');

  const [editTarget, setEditTarget] = React.useState<DeviceShareItem | null>(null);
  const [minutes, setMinutes] = React.useState('60');
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (initialClientFilter) {
      setSourceFilter(`client:${initialClientFilter}`);
      setSubTab('active');
    }
  }, [initialClientFilter]);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiJSON<{ items?: DeviceShareItem[]; events?: DeviceShareEvent[] }>(
        '/api/v1/device-shares?all=1',
      );
      setItems(res?.items || []);
      setEvents(res?.events || []);
    } catch (err) {
      toast.error(getErrorMessage(err, '加载设备分享失败'));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const sources = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const s of items) {
      if (s.client) map.set(`client:${s.client}`, `客户端 · ${s.name || s.client}`);
      else if (s.gateway) map.set(`gateway:${s.gateway}`, `网关 · ${s.name || s.gateway}`);
    }
    return [...map.entries()];
  }, [items]);

  const eventActions = React.useMemo(
    () => [...new Set(events.map((e) => e.action).filter((x): x is string => Boolean(x)))],
    [events],
  );

  const filteredItems = React.useMemo(() => {
    const q = search.trim().toLowerCase();
    return items.filter((s) => {
      if (sourceFilter) {
        const key = s.client ? `client:${s.client}` : `gateway:${s.gateway}`;
        if (key !== sourceFilter) return false;
      }
      if (serviceFilter === 'web' && !s.webPort && !s.WebPort) return false;
      if (serviceFilter === 'ssh' && !s.sshPort && !s.SSHPort) return false;
      if (q) {
        const hay = [s.name, s.target, s.id, s.client, s.gateway].filter(Boolean).join(' ').toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [items, search, sourceFilter, serviceFilter]);

  const filteredEvents = React.useMemo(() => {
    const q = search.trim().toLowerCase();
    return events.filter((e) => {
      if (actionFilter && e.action !== actionFilter) return false;
      if (q) {
        const hay = [e.name, e.action, e.id].filter(Boolean).join(' ').toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [events, search, actionFilter]);

  const handleSaveDuration = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!editTarget) return;
    const id = editTarget.id || editTarget.ID || '';
    setSaving(true);
    try {
      const res = await apiJSON<{ verified?: boolean }>('/api/v1/device-shares', {
        method: 'PATCH',
        json: { id, minutes: Number(minutes) },
      });
      toast.success(res?.verified === false ? '有效期已保存，策略同步待确认。' : '有效期已更新');
      setEditTarget(null);
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '更新有效期失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleRevoke = async (item: DeviceShareItem) => {
    const id = item.id || item.ID || '';
    const ok = await confirm({
      title: '撤销设备分享',
      message: `确定撤销分享「${item.name || id}」？撤销后链接和 SSH 跳板凭据将立即失效。`,
      confirmLabel: '确认撤销',
      danger: true,
    });
    if (!ok) return;
    try {
      await apiJSON(`/api/v1/device-shares?id=${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success('已撤销分享');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '撤销失败'));
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setSubTab('active')}
            className={cn(
              'rounded-lg px-3 py-1.5 text-xs font-medium cursor-pointer',
              subTab === 'active'
                ? 'bg-blue-600 text-white'
                : 'border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)]',
            )}
          >
            有效分享 ({items.length})
          </button>
          <button
            type="button"
            onClick={() => setSubTab('events')}
            className={cn(
              'rounded-lg px-3 py-1.5 text-xs font-medium cursor-pointer',
              subTab === 'events'
                ? 'bg-blue-600 text-white'
                : 'border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)]',
            )}
          >
            使用记录 ({events.length})
          </button>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative w-48">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
            <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="搜索…" className="h-8 pl-8 text-xs" />
          </div>
          {subTab === 'active' ? (
            <>
              <Select value={sourceFilter} onChange={(e) => setSourceFilter(e.target.value)} wrapperClassName="w-40" className="h-8 text-xs py-0">
                <option value="">全部来源</option>
                {sources.map(([k, l]) => (
                  <option key={k} value={k}>
                    {l}
                  </option>
                ))}
              </Select>
              <Select value={serviceFilter} onChange={(e) => setServiceFilter(e.target.value)} wrapperClassName="w-28" className="h-8 text-xs py-0">
                <option value="">全部服务</option>
                <option value="web">Web</option>
                <option value="ssh">SSH</option>
              </Select>
            </>
          ) : (
            <Select value={actionFilter} onChange={(e) => setActionFilter(e.target.value)} wrapperClassName="w-36" className="h-8 text-xs py-0">
              <option value="">全部操作</option>
              {eventActions.map((a) => (
                <option key={a} value={a}>
                  {a}
                </option>
              ))}
            </Select>
          )}
        </div>
      </div>

      <Card className="overflow-hidden">
        {subTab === 'active' ? (
          filteredItems.length === 0 ? (
            <EmptyState title={loading ? '正在加载…' : '暂无有效分享'} />
          ) : (
            <>
              {/* Mobile cards */}
              <div className="divide-y divide-[var(--border-subtle)] md:hidden">
                {filteredItems.map((s) => {
                  const id = s.id || s.ID || '';
                  const wp = s.webPort || s.WebPort;
                  const sp = s.sshPort || s.SSHPort;
                  const exp = s.expires || s.Expires;
                  return (
                    <div key={`ms-${id}`} className="p-4 space-y-2.5 text-xs">
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <div className="text-sm font-medium text-[var(--text-primary)] break-words">{s.name || id}</div>
                          <div className="mt-0.5 tabular-mono text-[11px] text-[var(--text-muted)] break-all">
                            {s.target === 'gateway' ? '网关本机' : s.target || s.Target || '客户端本机'}
                          </div>
                        </div>
                        <div className="flex shrink-0 gap-1">
                          {wp ? <Badge tone="info" className="tabular-mono">Web {wp}</Badge> : null}
                          {sp ? <Badge tone="purple" className="tabular-mono">SSH {sp}</Badge> : null}
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-muted)]">
                        <span>有效期：<span className="tabular-mono">{exp ? formatDateTime(exp) : '长期'}</span></span>
                        <span className="tabular-mono">活跃连接 {s.activeConnections ?? s.ActiveConnections ?? 0}</span>
                      </div>
                      <details className="text-[11px] text-[var(--text-muted)]">
                        <summary className="cursor-pointer select-none text-blue-600 dark:text-blue-400">更多信息</summary>
                        <div className="mt-1.5 space-y-1 rounded-lg bg-[var(--bg-surface-subtle)]/60 p-2.5">
                          <div>来源类型：{s.client ? '客户端' : '网关'}</div>
                          {(s.creator || s.Creator) && <div>创建者：{s.creator || s.Creator}</div>}
                          {(s.note || s.Note) && <div>备注：{s.note || s.Note}</div>}
                          <div>最后使用：{s.lastUsed ? formatDateTime(s.lastUsed) : '尚未使用'}</div>
                        </div>
                      </details>
                      <div className="flex items-center justify-end gap-1.5 pt-0.5">
                        <Button
                          size="xs"
                          variant="secondary"
                          onClick={() => {
                            setEditTarget(s);
                            setMinutes(exp ? '60' : '0');
                          }}
                        >
                          <Clock className="h-3 w-3" />
                          改期
                        </Button>
                        <Button size="xs" variant="danger-ghost" onClick={() => void handleRevoke(s)}>
                          <Trash2 className="h-3 w-3" />
                          撤销
                        </Button>
                      </div>
                    </div>
                  );
                })}
              </div>

              {/* Desktop table */}
              <div className="hidden md:block overflow-x-auto">
                <table className="w-full min-w-[740px] text-left text-xs">
                  <thead>
                    <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                      <th className="px-4 py-3 font-medium">来源</th>
                      <th className="px-4 py-3 font-medium">目标与服务</th>
                      <th className="px-4 py-3 font-medium">最后使用</th>
                      <th className="px-4 py-3 font-medium">有效期</th>
                      <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-subtle)]">
                    {filteredItems.map((s) => {
                      const id = s.id || s.ID || '';
                      const wp = s.webPort || s.WebPort;
                      const sp = s.sshPort || s.SSHPort;
                      const exp = s.expires || s.Expires;
                      return (
                        <tr key={id} className="hover:bg-[var(--bg-hover)]/40">
                          <td className="px-4 py-3">
                            <div className="font-medium text-[var(--text-primary)]">{s.name || id}</div>
                            <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">
                              {s.client ? '客户端' : '网关'}
                              {(s.creator || s.Creator) && ` · ${s.creator || s.Creator}`}
                            </div>
                            {(s.note || s.Note) && <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">{s.note || s.Note}</div>}
                          </td>
                          <td className="px-4 py-3">
                            <div className="tabular-mono">
                              {s.target === 'gateway' ? '网关本机' : s.target || s.Target || '客户端本机'}
                            </div>
                            <div className="mt-1 flex gap-1">
                              {wp ? <Badge tone="info" className="tabular-mono">Web {wp}</Badge> : null}
                              {sp ? <Badge tone="purple" className="tabular-mono">SSH {sp}</Badge> : null}
                            </div>
                          </td>
                          <td className="px-4 py-3 text-[var(--text-muted)]">
                            <div>{s.lastUsed ? formatDateTime(s.lastUsed) : '尚未使用'}</div>
                            <div className="mt-0.5 tabular-mono text-[11px]">活跃连接 {s.activeConnections ?? s.ActiveConnections ?? 0}</div>
                          </td>
                          <td className="px-4 py-3 tabular-mono text-[var(--text-muted)]">
                            {exp ? formatDateTime(exp) : '长期'}
                          </td>
                          <td className="px-4 py-3 text-right whitespace-nowrap">
                            <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                              <Button
                                size="xs"
                                variant="ghost"
                                onClick={() => {
                                  setEditTarget(s);
                                  setMinutes(exp ? '60' : '0');
                                }}
                              >
                                <Clock className="h-3 w-3" />
                                改期
                              </Button>
                              <Button size="xs" variant="danger-ghost" onClick={() => void handleRevoke(s)}>
                                <Trash2 className="h-3 w-3" />
                                撤销
                              </Button>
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
        ) : filteredEvents.length === 0 ? (
          <EmptyState title="暂无使用记录" />
        ) : (
          <>
            <div className="divide-y divide-[var(--border-subtle)] md:hidden">
              {filteredEvents.map((e, i) => (
                <div key={`me-${i}`} className="flex items-start justify-between gap-3 p-4 text-xs">
                  <div className="min-w-0 space-y-0.5">
                    <div className="font-medium text-[var(--text-primary)] break-words">{e.name || e.id || '—'}</div>
                    <div className="text-[11px] text-[var(--text-muted)]">{e.action || '—'}</div>
                  </div>
                  <span className="tabular-mono shrink-0 text-[11px] text-[var(--text-muted)]">{formatDateTime(e.at)}</span>
                </div>
              ))}
            </div>
            <div className="hidden md:block overflow-x-auto">
              <table className="w-full min-w-[480px] text-left text-xs">
                <thead>
                  <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                    <th className="px-4 py-3 font-medium">设备</th>
                    <th className="px-4 py-3 font-medium">操作</th>
                    <th className="px-4 py-3 font-medium">时间</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-subtle)]">
                  {filteredEvents.map((e, i) => (
                    <tr key={i} className="hover:bg-[var(--bg-hover)]/40">
                      <td className="px-4 py-2.5 font-medium">{e.name || e.id || '—'}</td>
                      <td className="px-4 py-2.5">{e.action || '—'}</td>
                      <td className="px-4 py-2.5 tabular-mono text-[var(--text-muted)]">{formatDateTime(e.at)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}
      </Card>

      <Dialog
        open={Boolean(editTarget)}
        onClose={() => setEditTarget(null)}
        size="sm"
        title="修改分享有效期"
        footer={
          <>
            <Button variant="secondary" onClick={() => setEditTarget(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="editShareDurationForm">
              保存
            </Button>
          </>
        }
      >
        <form id="editShareDurationForm" onSubmit={handleSaveDuration}>
          <Field label="新的有效期（从现在起计算）">
            <Select value={minutes} onChange={(e) => setMinutes(e.target.value)}>
              <option value="15">15 分钟</option>
              <option value="60">1 小时</option>
              <option value="1440">1 天</option>
              <option value="10080">7 天</option>
              <option value="0">长期</option>
            </Select>
          </Field>
        </form>
      </Dialog>
    </div>
  );
}
