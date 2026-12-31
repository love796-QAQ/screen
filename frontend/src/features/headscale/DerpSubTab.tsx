import * as React from 'react';
import { Activity, Edit3, Plus, Trash2 } from 'lucide-react';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import type { DerpRegion, DerpState } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Field, Input, Switch } from '@/components/ui/FormControls';

export function DerpSubTab() {
  const toast = useToast();
  const confirm = useConfirm();
  const [state, setState] = React.useState<DerpState | null>(null);
  const [checks, setChecks] = React.useState<Map<number, boolean>>(new Map());
  const [loading, setLoading] = React.useState(false);

  const [modal, setModal] = React.useState<{ mode: 'create' | 'edit'; region?: DerpRegion } | null>(null);
  const [name, setName] = React.useState('');
  const [host, setHost] = React.useState('');
  const [derpPort, setDerpPort] = React.useState('443');
  const [stunPort, setStunPort] = React.useState('3478');
  const [saving, setSaving] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiJSON<DerpState>('/api/v1/admin/headscale/derp');
      setState(res);
    } catch (err) {
      toast.error(getErrorMessage(err, '加载中继配置失败'));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  React.useEffect(() => {
    void load();
  }, [load]);

  if (!state) {
    return (
      <Card>
        <EmptyState title={loading ? '正在加载中继信息…' : '暂无中继数据'} />
      </Card>
    );
  }

  if (!state.enabled) {
    return (
      <Card>
        <EmptyState title="尚未配置共享中继文件" description="请检查部署配置中的 DERP 中继文件设置。" />
      </Card>
    );
  }

  const active = state.active || [];
  const inactive = [...(state.inactive || [])];
  if (
    state.builtin &&
    !active.some((r) => r.id === state.builtin!.id) &&
    !inactive.some((r) => r.id === state.builtin!.id)
  ) {
    inactive.unshift(state.builtin);
  }
  const allRows = [
    ...active.map((r) => ({ region: r, enabled: true })),
    ...inactive.map((r) => ({ region: r, enabled: false })),
  ];

  const postAction = async (payload: Record<string, unknown>, isProbe = false) => {
    try {
      const res = await apiJSON<DerpState>('/api/v1/admin/headscale/derp', {
        method: 'POST',
        json: { revision: state.revision, ...payload },
      });
      setState(res);
      if (isProbe && typeof payload.id === 'number') {
        setChecks((prev) => {
          const next = new Map(prev);
          next.set(payload.id as number, true);
          return next;
        });
        toast.success('DERP 与 STUN 连通性检测通过');
      } else if (payload.action !== 'enable') {
        setChecks(new Map());
      }
      return true;
    } catch (err) {
      if (isProbe && typeof payload.id === 'number') {
        setChecks((prev) => {
          const next = new Map(prev);
          next.delete(payload.id as number);
          return next;
        });
      }
      toast.error(getErrorMessage(err, '中继操作失败'));
      return false;
    }
  };

  const toggleRegion = async (r: DerpRegion, on: boolean) => {
    if (!on) {
      const ok = await confirm({
        title: '停用中继节点',
        message: `确定停用中继「${r.name}」？`,
        confirmLabel: '停用',
        danger: true,
      });
      if (!ok) return;
      await postAction({ action: 'disable', id: r.id, confirmed: true });
    } else {
      await postAction({ action: 'enable', id: r.id });
    }
  };

  const openCreate = () => {
    setName('');
    setHost('');
    setDerpPort('443');
    setStunPort('3478');
    setModal({ mode: 'create' });
  };

  const openEdit = (r: DerpRegion) => {
    setName(r.name);
    setHost(r.host);
    setDerpPort(String(r.derpPort));
    setStunPort(String(r.stunPort));
    setModal({ mode: 'edit', region: r });
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    const h = host.trim().toLowerCase();
    if (!h.includes('.') || /[\s/:]/.test(h)) {
      toast.warning('请输入合法的域名或 IP 地址（不包含协议或路径）');
      return;
    }
    setSaving(true);
    try {
      const ok = await postAction({
        action: 'save',
        regions: [
          {
            id: modal?.mode === 'edit' && modal.region ? modal.region.id : 0,
            name: name.trim(),
            host: h,
            derpPort: Number(derpPort) || 443,
            stunPort: Number(stunPort) || 3478,
          },
        ],
      });
      if (ok) {
        toast.success('外部中继已保存');
        setModal(null);
      }
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <p className="text-xs text-[var(--text-muted)]">必须至少保留一个启用的中继节点以确保 NAT 穿透可用</p>
        <Button size="sm" variant="primary" onClick={openCreate}>
          <Plus className="h-3.5 w-3.5" />
          添加外部中继
        </Button>
      </div>

      <Card className="overflow-hidden">
        {/* Mobile cards */}
        <div className="divide-y divide-[var(--border-subtle)] md:hidden">
          {allRows.map(({ region: r, enabled }) => {
            const isBuiltin = Boolean(state.builtin && r.id === state.builtin.id);
            const checkedOk = checks.get(r.id);
            return (
              <div key={`md-${r.id}`} className="p-4 space-y-2.5 text-xs">
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="text-sm font-medium text-[var(--text-primary)]">{isBuiltin ? '内置中继' : r.name}</div>
                    <div className="text-[11px] text-[var(--text-muted)]">{isBuiltin ? 'Headscale' : '外部中继'}</div>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    <Badge tone={enabled ? 'success' : 'neutral'}>{enabled ? '已启用' : '已停用'}</Badge>
                    <Switch
                      checked={enabled}
                      disabled={enabled && active.length <= 1}
                      onChange={(next) => void toggleRegion(r, next)}
                    />
                  </div>
                </div>
                <div className="rounded-lg bg-[var(--bg-surface-subtle)]/60 p-2.5 space-y-1 tabular-mono text-[11px]">
                  <div className="break-all text-[var(--text-primary)]">{r.host}</div>
                  <div className="text-[var(--text-muted)]">DERP {r.derpPort}/TCP · STUN {r.stunPort}/UDP</div>
                  <div className={checkedOk ? 'text-emerald-600 dark:text-emerald-400 font-sans' : 'text-[var(--text-muted)] font-sans'}>
                    {checkedOk ? 'DERP 响应正常 · STUN 通过' : '尚未检测连通性'}
                  </div>
                </div>
                <div className="flex flex-wrap items-center justify-end gap-1.5">
                  <Button size="xs" variant="secondary" onClick={() => void postAction({ action: 'probe', id: r.id }, true)}>
                    <Activity className="h-3 w-3" />
                    检测
                  </Button>
                  {!isBuiltin && !enabled && (
                    <>
                      <Button size="xs" variant="ghost" onClick={() => openEdit(r)}>
                        <Edit3 className="h-3 w-3" />
                        编辑
                      </Button>
                      <Button
                        size="xs"
                        variant="danger-ghost"
                        onClick={async () => {
                          const ok = await confirm({
                            title: '删除外部中继',
                            message: `确定删除中继「${r.name}」？`,
                            confirmLabel: '删除',
                            danger: true,
                          });
                          if (ok) await postAction({ action: 'delete', id: r.id });
                        }}
                      >
                        <Trash2 className="h-3 w-3" />
                        删除
                      </Button>
                    </>
                  )}
                </div>
              </div>
            );
          })}
        </div>

        {/* Desktop table */}
        <div className="hidden md:block overflow-x-auto">
          <table className="w-full min-w-[680px] text-left text-xs">
            <thead>
              <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                <th className="px-4 py-3 font-medium">中继</th>
                <th className="px-4 py-3 font-medium">服务器</th>
                <th className="px-4 py-3 font-medium">状态</th>
                <th className="px-4 py-3 font-medium">连通性检测</th>
                <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-subtle)]">
              {allRows.map(({ region: r, enabled }) => {
                const isBuiltin = Boolean(state.builtin && r.id === state.builtin.id);
                const checkedOk = checks.get(r.id);
                return (
                  <tr key={r.id} className="hover:bg-[var(--bg-hover)]/40">
                    <td className="px-4 py-3">
                      <div className="font-medium text-[var(--text-primary)]">{isBuiltin ? '内置中继' : r.name}</div>
                      <div className="text-[11px] text-[var(--text-muted)]">{isBuiltin ? 'Headscale' : '外部中继'}</div>
                    </td>
                    <td className="px-4 py-3 tabular-mono">
                      <div>{r.host}</div>
                      <div className="text-[11px] text-[var(--text-muted)]">
                        DERP {r.derpPort}/TCP · STUN {r.stunPort}/UDP
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex items-center gap-2">
                        <Switch
                          checked={enabled}
                          disabled={enabled && active.length <= 1}
                          onChange={(next) => void toggleRegion(r, next)}
                        />
                        <Badge tone={enabled ? 'success' : 'neutral'}>{enabled ? '已启用' : '已停用'}</Badge>
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      {checkedOk ? (
                        <span className="text-emerald-600 dark:text-emerald-400">DERP 响应正常 · STUN 通过</span>
                      ) : (
                        <span className="text-[var(--text-muted)]">尚未检测</span>
                      )}
                    </td>
                    <td className="px-4 py-3 text-right whitespace-nowrap">
                      <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                        <Button size="xs" variant="secondary" onClick={() => void postAction({ action: 'probe', id: r.id }, true)}>
                          <Activity className="h-3 w-3" />
                          检测
                        </Button>
                        {!isBuiltin && !enabled && (
                          <>
                            <Button size="xs" variant="ghost" onClick={() => openEdit(r)}>
                              <Edit3 className="h-3 w-3" />
                              编辑
                            </Button>
                            <Button
                              size="xs"
                              variant="danger-ghost"
                              onClick={async () => {
                                const ok = await confirm({
                                  title: '删除外部中继',
                                  message: `确定删除中继「${r.name}」？`,
                                  confirmLabel: '删除',
                                  danger: true,
                                });
                                if (ok) await postAction({ action: 'delete', id: r.id });
                              }}
                            >
                              <Trash2 className="h-3 w-3" />
                              删除
                            </Button>
                          </>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </Card>

      <Dialog
        open={Boolean(modal)}
        onClose={() => {
          if (!saving) setModal(null);
        }}
        dismissible={!saving}
        size="sm"
        title={modal?.mode === 'edit' ? '编辑外部中继' : '添加外部中继'}
        footer={
          <>
            <Button variant="secondary" disabled={saving} onClick={() => setModal(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="derpForm">
              保存
            </Button>
          </>
        }
      >
        <form id="derpForm" onSubmit={handleSave} className="space-y-4">
          <Field label="中继名称" required>
            <Input value={name} onChange={(e) => setName(e.target.value)} maxLength={120} required />
          </Field>
          <Field label="服务器域名 / IP" required>
            <Input value={host} onChange={(e) => setHost(e.target.value)} maxLength={253} className="tabular-mono" placeholder="derp.example.com" required />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="DERP 端口 (TCP)" required>
              <Input type="number" min={1} max={65535} value={derpPort} onChange={(e) => setDerpPort(e.target.value)} className="tabular-mono" required />
            </Field>
            <Field label="STUN 端口 (UDP)" required>
              <Input type="number" min={1} max={65535} value={stunPort} onChange={(e) => setStunPort(e.target.value)} className="tabular-mono" required />
            </Field>
          </div>
        </form>
      </Dialog>
    </div>
  );
}
