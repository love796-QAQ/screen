import * as React from 'react';
import { RotateCcw, Trash2 } from 'lucide-react';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { formatDateTime } from '@/lib/time';
import type { TrashItem } from '@/types/api';
import { Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Checkbox } from '@/components/ui/FormControls';

export function PlatformTrashTab() {
  const { refreshAll } = useOrg();
  const toast = useToast();
  const confirm = useConfirm();

  const [items, setItems] = React.useState<TrashItem[]>([]);
  const [selected, setSelected] = React.useState<Set<string>>(new Set());
  const [loading, setLoading] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    setSelected(new Set());
    try {
      const res = await apiJSON<TrashItem[] | { items?: TrashItem[] }>('/api/v1/trash/organizations');
      setItems(unwrapList(res));
    } catch (err) {
      toast.error(getErrorMessage(err, '加载平台回收站失败'));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const act = async (list: TrashItem[], op: 'restore' | 'purge') => {
    if (list.length === 0) return;
    const ok = await confirm({
      title: op === 'restore' ? '恢复组织' : '彻底删除组织',
      message:
        op === 'restore'
          ? `确定恢复所选 ${list.length} 个组织？`
          : `彻底删除后将无法恢复，确定清除所选 ${list.length} 个组织？`,
      confirmLabel: op === 'restore' ? '确认恢复' : '彻底删除',
      danger: op === 'purge',
    });
    if (!ok) return;
    let success = 0;
    for (const item of list) {
      const id = item.id || '';
      try {
        if (op === 'restore') {
          await apiJSON(`/api/v1/organizations/${encodeURIComponent(id)}/restore`, { method: 'POST' });
        } else {
          await apiJSON(`/api/v1/organizations/${encodeURIComponent(id)}/purge`, { method: 'DELETE' });
        }
        success++;
      } catch (err) {
        toast.error(`${item.name || id}: ${getErrorMessage(err)}`);
      }
    }
    if (success > 0) {
      toast.success(`已${op === 'restore' ? '恢复' : '彻底删除'} ${success} 个组织`);
      await load();
      await refreshAll();
    }
  };

  const selectedItems = items.filter((i) => i.id && selected.has(i.id));
  const allSelected = items.length > 0 && selectedItems.length === items.length;

  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-5 py-3.5">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">平台回收站</h3>
          <p className="text-xs text-[var(--text-muted)]">已删除的组织，支持单条或批量恢复 / 彻底删除</p>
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
        <EmptyState icon={<Trash2 className="h-5 w-5" />} title={loading ? '正在加载…' : '平台回收站为空'} />
      ) : (
        <>
          {/* Mobile cards */}
          <div className="md:hidden">
            <div className="flex items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 px-4 py-2.5 text-xs">
              <Checkbox
                checked={allSelected}
                onChange={(c) => setSelected(c ? new Set(items.map((i) => i.id || '').filter(Boolean)) : new Set())}
                label={`全选 (${items.length})`}
              />
              {selectedItems.length > 0 && (
                <span className="tabular-mono text-[var(--text-muted)]">已选 {selectedItems.length} 项</span>
              )}
            </div>
            <div className="divide-y divide-[var(--border-subtle)]">
              {items.map((item) => {
                const id = item.id || '';
                return (
                  <div key={`m-${id}`} className="flex items-start gap-3 p-4 text-xs">
                    <div className="pt-0.5">
                      <Checkbox
                        checked={selected.has(id)}
                        onChange={(c) =>
                          setSelected((prev) => {
                            const next = new Set(prev);
                            if (c) next.add(id);
                            else next.delete(id);
                            return next;
                          })
                        }
                      />
                    </div>
                    <div className="min-w-0 flex-1 space-y-1.5">
                      <div className="text-sm font-medium text-[var(--text-primary)] break-words">
                        {item.name || id}
                      </div>
                      <div className="tabular-mono text-[11px] text-[var(--text-muted)]">
                        删除于 {formatDateTime(item.deletedAt)}
                      </div>
                      <div className="flex justify-end gap-1.5 pt-0.5">
                        <Button size="xs" variant="secondary" onClick={() => void act([item], 'restore')}>
                          恢复
                        </Button>
                        <Button size="xs" variant="danger-ghost" onClick={() => void act([item], 'purge')}>
                          彻底删除
                        </Button>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>

          {/* Desktop table */}
          <div className="hidden md:block overflow-x-auto">
            <table className="w-full min-w-[520px] text-left text-xs">
              <thead>
                <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                  <th className="w-10 px-4 py-3">
                    <Checkbox
                      checked={allSelected}
                      onChange={(c) => setSelected(c ? new Set(items.map((i) => i.id || '').filter(Boolean)) : new Set())}
                    />
                  </th>
                  <th className="px-4 py-3 font-medium">组织名称</th>
                  <th className="px-4 py-3 font-medium">删除时间</th>
                  <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-subtle)]">
                {items.map((item) => {
                  const id = item.id || '';
                  return (
                    <tr key={id} className="hover:bg-[var(--bg-hover)]/40">
                      <td className="px-4 py-3">
                        <Checkbox
                          checked={selected.has(id)}
                          onChange={(c) =>
                            setSelected((prev) => {
                              const next = new Set(prev);
                              if (c) next.add(id);
                              else next.delete(id);
                              return next;
                            })
                          }
                        />
                      </td>
                      <td className="px-4 py-3 font-medium text-[var(--text-primary)]">{item.name || id}</td>
                      <td className="px-4 py-3 tabular-mono text-[var(--text-muted)]">{formatDateTime(item.deletedAt)}</td>
                      <td className="px-4 py-3 text-right whitespace-nowrap">
                        <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                          <Button size="xs" variant="ghost" onClick={() => void act([item], 'restore')}>
                            恢复
                          </Button>
                          <Button size="xs" variant="danger-ghost" onClick={() => void act([item], 'purge')}>
                            彻底删除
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
      )}
    </Card>
  );
}
