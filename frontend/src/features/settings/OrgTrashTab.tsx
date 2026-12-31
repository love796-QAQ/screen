import * as React from 'react';
import { RotateCcw, Trash2 } from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { buildOrgTrashActionRequest, canActOnOrgTrashItem } from '@/lib/org-helpers';
import { formatDateTime } from '@/lib/time';
import type { TrashItem } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Checkbox } from '@/components/ui/FormControls';

function itemKey(item: TrashItem): string {
  return `${item.kind || 'department'}:${item.id || item.gatewayId || ''}`;
}

export function OrgTrashTab() {
  const { isPlatformAdmin } = useAuth();
  const { activeOrgId, refreshAll, canGrant } = useOrg();
  const canManage = canGrant('organization.manage');
  const canActItem = React.useCallback(
    (item: TrashItem) => canActOnOrgTrashItem(item, canManage, isPlatformAdmin),
    [canManage, isPlatformAdmin],
  );
  const toast = useToast();
  const confirm = useConfirm();

  const [items, setItems] = React.useState<TrashItem[]>([]);
  const [selected, setSelected] = React.useState<Set<string>>(new Set());
  const [loading, setLoading] = React.useState(false);
  const scope = React.useRef<AbortController | null>(null);

  const load = React.useCallback(async (signal: AbortSignal) => {
    if (!activeOrgId || signal.aborted) return;
    setLoading(true);
    setSelected(new Set());
    try {
      const [dRes, gRes] = await Promise.allSettled([
        apiJSON<TrashItem[] | { items?: TrashItem[] }>(
          `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/trash?kind=department`,
          { signal },
        ),
        apiJSON<TrashItem[] | { items?: TrashItem[] }>(
          `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/trash?kind=gateway`,
          { signal },
        ),
      ]);
      if (signal.aborted) return;
      const combined: TrashItem[] = [];
      if (dRes.status === 'fulfilled') {
        combined.push(...unwrapList(dRes.value).map((x) => ({ ...x, kind: x.kind || 'department' })));
      }
      if (gRes.status === 'fulfilled') {
        combined.push(...unwrapList(gRes.value).map((x) => ({ ...x, kind: x.kind || 'gateway' })));
      }
      setItems(combined);
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, [activeOrgId]);

  React.useLayoutEffect(() => {
    const controller = new AbortController();
    scope.current = controller;
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const act = async (list: TrashItem[], op: 'restore' | 'purge') => {
    const targets = list.filter(canActItem);
    const signal = scope.current?.signal;
    if (!activeOrgId || !signal || signal.aborted || targets.length === 0) return;
    const ok = await confirm({
      title: op === 'restore' ? '恢复回收站项目' : '彻底删除项目',
      message:
        op === 'restore'
          ? `确定恢复所选 ${targets.length} 项记录？`
          : `彻底删除后无法恢复，确定删除所选 ${targets.length} 项记录？`,
      confirmLabel: op === 'restore' ? '确认恢复' : '彻底删除',
      danger: op === 'purge',
    });
    if (!ok) return;
    let success = 0;
    for (const item of targets) {
      // The confirmation dialog can outlive this organization or tab.
      if (signal.aborted) return;
      const id = item.id || item.gatewayId || '';
      try {
        const req = buildOrgTrashActionRequest(activeOrgId, item, op);
        await apiJSON(req.url, { method: req.method });
        success++;
      } catch (err) {
        toast.error(`${item.name || id}: ${getErrorMessage(err)}`);
      }
    }
    if (success > 0 && !signal.aborted) {
      toast.success(`已${op === 'restore' ? '恢复' : '彻底删除'} ${success} 项`);
      await load(signal);
      await refreshAll();
    }
  };

  const actionableItems = React.useMemo(() => items.filter(canActItem), [items, canActItem]);
  const selectedItems = actionableItems.filter((i) => selected.has(itemKey(i)));
  const allSelected = actionableItems.length > 0 && selectedItems.length === actionableItems.length;

  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-5 py-3.5">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">组织回收站</h3>
          <p className="text-xs text-[var(--text-muted)]">已删除的部门与网关，支持恢复或彻底清除</p>
        </div>
        {selectedItems.length > 0 && (
          <div className="flex items-center gap-2">
            <Button size="xs" variant="secondary" onClick={() => void act(selectedItems, 'restore')}>
              <RotateCcw className="h-3 w-3" />
              恢复所选 ({selectedItems.length})
            </Button>
            <Button size="xs" variant="danger" onClick={() => void act(selectedItems, 'purge')}>
              <Trash2 className="h-3 w-3" />
              彻底删除 ({selectedItems.length})
            </Button>
          </div>
        )}
      </div>

      {items.length === 0 ? (
        <EmptyState
          icon={<Trash2 className="h-5 w-5" />}
          title={loading ? '正在加载回收站…' : '回收站为空'}
        />
      ) : (
        <>
          {/* Mobile cards */}
          <div className="md:hidden">
            {actionableItems.length > 0 && (
              <div className="flex items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 px-4 py-2.5 text-xs">
                <Checkbox
                  checked={allSelected}
                  onChange={(c) => setSelected(c ? new Set(actionableItems.map(itemKey)) : new Set())}
                  label={`全选 (${actionableItems.length})`}
                />
                {selectedItems.length > 0 && (
                  <span className="tabular-mono text-[var(--text-muted)]">已选 {selectedItems.length} 项</span>
                )}
              </div>
            )}
            <div className="divide-y divide-[var(--border-subtle)]">
              {items.map((item) => {
                const k = itemKey(item);
                const allowed = canActItem(item);
                return (
                  <div key={`m-${k}`} className="flex items-start gap-3 p-4 text-xs">
                    {allowed && (
                      <div className="pt-0.5">
                        <Checkbox
                          checked={selected.has(k)}
                          onChange={(c) =>
                            setSelected((prev) => {
                              const next = new Set(prev);
                              if (c) next.add(k);
                              else next.delete(k);
                              return next;
                            })
                          }
                        />
                      </div>
                    )}
                    <div className="min-w-0 flex-1 space-y-1.5">
                      <div className="flex items-start justify-between gap-2">
                        <span className="text-sm font-medium text-[var(--text-primary)] break-words">
                          {item.name || item.id || item.gatewayId}
                        </span>
                        <Badge tone={item.kind === 'gateway' ? 'info' : 'neutral'} className="shrink-0">
                          {item.kind === 'gateway' ? '网关' : '部门'}
                        </Badge>
                      </div>
                      <div className="tabular-mono text-[11px] text-[var(--text-muted)]">
                        删除于 {formatDateTime(item.deletedAt)}
                      </div>
                      {allowed ? (
                        <div className="flex justify-end gap-1.5 pt-0.5">
                          <Button size="xs" variant="secondary" onClick={() => void act([item], 'restore')}>
                            恢复
                          </Button>
                          <Button size="xs" variant="danger-ghost" onClick={() => void act([item], 'purge')}>
                            彻底删除
                          </Button>
                        </div>
                      ) : (
                        item.kind === 'gateway' && (
                          <div className="pt-0.5 text-right text-[11px] text-[var(--text-muted)]">
                            仅平台管理员可恢复或清除网关
                          </div>
                        )
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>

          {/* Desktop table */}
          <div className="hidden md:block overflow-x-auto">
            <table className="w-full min-w-[560px] text-left text-xs">
              <thead>
                <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                  <th className="w-10 px-4 py-3">
                    {actionableItems.length > 0 && (
                      <Checkbox
                        checked={allSelected}
                        onChange={(c) => setSelected(c ? new Set(actionableItems.map(itemKey)) : new Set())}
                      />
                    )}
                  </th>
                  <th className="px-4 py-3 font-medium">名称</th>
                  <th className="px-4 py-3 font-medium">类型</th>
                  <th className="px-4 py-3 font-medium">删除时间</th>
                  <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-subtle)]">
                {items.map((item) => {
                  const k = itemKey(item);
                  const allowed = canActItem(item);
                  return (
                    <tr key={k} className="hover:bg-[var(--bg-hover)]/40">
                      <td className="px-4 py-3">
                        {allowed && (
                          <Checkbox
                            checked={selected.has(k)}
                            onChange={(c) =>
                              setSelected((prev) => {
                                const next = new Set(prev);
                                if (c) next.add(k);
                                else next.delete(k);
                                return next;
                              })
                            }
                          />
                        )}
                      </td>
                      <td className="px-4 py-3 font-medium text-[var(--text-primary)]">{item.name || item.id || item.gatewayId}</td>
                      <td className="px-4 py-3">
                        <Badge tone={item.kind === 'gateway' ? 'info' : 'neutral'}>
                          {item.kind === 'gateway' ? '网关' : '部门'}
                        </Badge>
                      </td>
                      <td className="px-4 py-3 tabular-mono text-[var(--text-muted)]">{formatDateTime(item.deletedAt)}</td>
                      <td className="px-4 py-3 text-right whitespace-nowrap">
                        {allowed ? (
                          <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                            <Button size="xs" variant="ghost" onClick={() => void act([item], 'restore')}>
                              恢复
                            </Button>
                            <Button size="xs" variant="danger-ghost" onClick={() => void act([item], 'purge')}>
                              彻底删除
                            </Button>
                          </div>
                        ) : (
                          item.kind === 'gateway' && (
                            <span className="text-[11px] text-[var(--text-muted)]">仅平台管理员可操作</span>
                          )
                        )}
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
  );
}
