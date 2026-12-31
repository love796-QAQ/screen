import * as React from 'react';
import { Edit3, Plus, RotateCcw, Shield, Trash2 } from 'lucide-react';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import {
  ALL_PERMISSION_ACTIONS,
  PERMISSION_GROUPS,
  ROLE_LABELS,
  ROLE_PRESETS,
  SCOPE_CHOICES,
  SCOPE_LABELS,
} from '@/lib/labels';
import type { OrgRole, RolePermission } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Checkbox, Field, Input, Select } from '@/components/ui/FormControls';

const SYSTEM_ORDER: Record<string, number> = { org_admin: 0, operator: 1, readonly: 2 };

export function RolesTab() {
  const { activeOrgId } = useOrg();
  const toast = useToast();
  const confirm = useConfirm();

  const [roles, setRoles] = React.useState<OrgRole[]>([]);
  const [loading, setLoading] = React.useState(false);

  const [modal, setModal] = React.useState<{ mode: 'create' | 'edit'; role?: OrgRole } | null>(null);
  const [name, setName] = React.useState('');
  const [defaultScope, setDefaultScope] = React.useState<string>('subtree');
  const [permMap, setPermMap] = React.useState<Record<string, boolean>>({});
  const [scopeOverrides, setScopeOverrides] = React.useState<Record<string, string>>({});
  const [legacyPerms, setLegacyPerms] = React.useState<RolePermission[]>([]);
  const [saving, setSaving] = React.useState(false);

  const load = React.useCallback(async () => {
    if (!activeOrgId) return;
    setLoading(true);
    try {
      const res = await apiJSON<OrgRole[] | { items?: OrgRole[] }>(
        `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/roles`,
      );
      const list = unwrapList(res).sort((a, b) => {
        const ao = a.systemKey !== undefined ? SYSTEM_ORDER[a.systemKey] ?? 99 : 99;
        const bo = b.systemKey !== undefined ? SYSTEM_ORDER[b.systemKey] ?? 99 : 99;
        if (ao !== bo) return ao - bo;
        return a.name.localeCompare(b.name, 'zh-CN');
      });
      setRoles(list);
    } catch (err) {
      toast.error(getErrorMessage(err, '加载角色失败'));
    } finally {
      setLoading(false);
    }
  }, [activeOrgId, toast]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const applyPreset = (preset: 'operator' | 'readonly') => {
    const set = new Set(ROLE_PRESETS[preset]);
    const next: Record<string, boolean> = {};
    for (const action of ALL_PERMISSION_ACTIONS) next[action] = set.has(action);
    setPermMap(next);
    setScopeOverrides({});
  };

  const openCreate = () => {
    setName('');
    setDefaultScope('subtree');
    applyPreset('operator');
    setLegacyPerms([]);
    setModal({ mode: 'create' });
  };

  const openEdit = (role: OrgRole) => {
    setName(role.name);
    const baseScope = role.defaultScope && SCOPE_CHOICES.includes(role.defaultScope as (typeof SCOPE_CHOICES)[number])
      ? role.defaultScope
      : 'subtree';
    setDefaultScope(baseScope);
    const nextPerm: Record<string, boolean> = {};
    const nextOverrides: Record<string, string> = {};
    const unknown: RolePermission[] = [];
    for (const p of role.permissions || []) {
      const knownAction = ALL_PERMISSION_ACTIONS.includes(p.action);
      const knownScope = (SCOPE_CHOICES as readonly string[]).includes(p.scope);
      if (!knownAction || !knownScope) {
        unknown.push(p);
        continue;
      }
      nextPerm[p.action] = true;
      if (p.scope !== baseScope) {
        nextOverrides[p.action] = p.scope;
      }
    }
    setPermMap(nextPerm);
    setScopeOverrides(nextOverrides);
    setLegacyPerms(unknown);
    setModal({ mode: 'edit', role });
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeOrgId || !name.trim()) return;
    const permissions: RolePermission[] = [...legacyPerms];
    const overrideKeys: string[] = [];
    for (const action of ALL_PERMISSION_ACTIONS) {
      if (!permMap[action]) continue;
      const scope = scopeOverrides[action] || defaultScope;
      if (scope !== defaultScope) overrideKeys.push(action);
      permissions.push({ action, scope });
    }
    setSaving(true);
    try {
      const payload = {
        name: name.trim(),
        defaultScope,
        scopeOverrides: overrideKeys,
        permissions,
      };
      if (modal?.mode === 'create') {
        await apiJSON(`/api/v1/organizations/${encodeURIComponent(activeOrgId)}/roles`, {
          method: 'POST',
          json: payload,
        });
        toast.success('角色已创建');
      } else if (modal?.role) {
        await apiJSON(
          `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/roles/${encodeURIComponent(modal.role.id)}`,
          { method: 'PATCH', json: payload },
        );
        toast.success('角色权限已更新');
      }
      setModal(null);
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '保存角色失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (role: OrgRole) => {
    const ok = await confirm({
      title: '删除角色',
      message: `确定删除自定义角色「${role.name}」？`,
      confirmLabel: '确认删除',
      danger: true,
    });
    if (!ok || !activeOrgId) return;
    try {
      await apiJSON(
        `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/roles/${encodeURIComponent(role.id)}`,
        { method: 'DELETE' },
      );
      toast.success('角色已删除');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '删除角色失败'));
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">角色与权限矩阵</h3>
          <p className="text-xs text-[var(--text-muted)]">支持内置角色预设及 28 项细粒度动作权限与部门范围控制</p>
        </div>
        <Button size="sm" variant="primary" onClick={openCreate}>
          <Plus className="h-3.5 w-3.5" />
          新建角色
        </Button>
      </div>

      {roles.length === 0 ? (
        <Card>
          <EmptyState icon={<Shield className="h-5 w-5" />} title={loading ? '正在加载角色…' : '暂无角色'} />
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
          {roles.map((r) => {
            const isOrgAdmin = r.systemKey === 'org_admin';
            const displayName = (r.systemKey && ROLE_LABELS[r.systemKey]) || r.name;
            return (
              <Card key={r.id} className="flex flex-col justify-between p-4 gap-4">
                <div className="space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <Shield className="h-4 w-4 text-blue-500 shrink-0" />
                      <span className="truncate text-sm font-semibold text-[var(--text-primary)]">{displayName}</span>
                    </div>
                    {r.systemKey && <Badge tone="info">内置</Badge>}
                  </div>
                  <p className="text-xs text-[var(--text-muted)]">
                    {isOrgAdmin
                      ? '拥有整个组织的全部管理权限（内置不可修改）'
                      : `已配置 ${r.permissions?.length || 0} 项权限 · 默认范围：${SCOPE_LABELS[r.defaultScope || 'subtree'] || '本部门及下级部门'}`}
                  </p>
                </div>

                {!isOrgAdmin && (
                  <div className="flex items-center justify-end gap-1.5 border-t border-[var(--border-subtle)] pt-3">
                    <Button size="xs" variant="secondary" onClick={() => openEdit(r)}>
                      <Edit3 className="h-3 w-3" />
                      配置权限
                    </Button>
                    {!r.systemKey && (
                      <Button size="xs" variant="danger-ghost" onClick={() => void handleDelete(r)}>
                        <Trash2 className="h-3 w-3" />
                        删除
                      </Button>
                    )}
                  </div>
                )}
              </Card>
            );
          })}
        </div>
      )}

      {/* Role Matrix Editor Dialog */}
      <Dialog
        open={Boolean(modal)}
        onClose={() => setModal(null)}
        dismissible={!saving}
        size="xl"
        title={modal?.mode === 'create' ? '新建角色' : `配置角色权限：${modal?.role?.name || ''}`}
        footer={
          <>
            <Button variant="secondary" disabled={saving} onClick={() => setModal(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="roleForm">
              保存权限
            </Button>
          </>
        }
      >
        <form id="roleForm" onSubmit={handleSave} className="space-y-5">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Field label="角色名称" required>
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                disabled={Boolean(modal?.role?.systemKey)}
                required
              />
            </Field>
            <Field label="默认部门范围">
              <Select value={defaultScope} onChange={(e) => setDefaultScope(e.target.value)}>
                {SCOPE_CHOICES.map((s) => (
                  <option key={s} value={s}>
                    {SCOPE_LABELS[s]}
                  </option>
                ))}
              </Select>
            </Field>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-[var(--text-muted)]">快速套用预设：</span>
            <Button size="xs" variant="secondary" onClick={() => applyPreset('operator')}>
              <RotateCcw className="h-3 w-3" />
              运维人员预设
            </Button>
            <Button size="xs" variant="secondary" onClick={() => applyPreset('readonly')}>
              <RotateCcw className="h-3 w-3" />
              只读人员预设
            </Button>
            {modal?.role?.systemKey === 'operator' || modal?.role?.systemKey === 'readonly' ? (
              <Button
                size="xs"
                variant="ghost"
                onClick={() => applyPreset(modal.role!.systemKey as 'operator' | 'readonly')}
              >
                恢复默认权限
              </Button>
            ) : null}
          </div>

          <div className="space-y-3">
            {PERMISSION_GROUPS.map((group) => {
              const keys = group.actions.map((a) => a.key);
              const checkedCount = keys.filter((k) => permMap[k]).length;
              const allChecked = checkedCount === keys.length;
              const someChecked = checkedCount > 0 && !allChecked;

              return (
                <div key={group.id} className="rounded-xl border border-[var(--border-subtle)] overflow-hidden">
                  <div className="flex items-center justify-between bg-[var(--bg-surface-subtle)]/60 px-3.5 py-2.5">
                    <Checkbox
                      checked={allChecked}
                      indeterminate={someChecked}
                      onChange={(c) =>
                        setPermMap((prev) => {
                          const next = { ...prev };
                          for (const k of keys) next[k] = c;
                          return next;
                        })
                      }
                      label={<span className="text-xs font-semibold">{group.label}</span>}
                    />
                    <span className="tabular-mono text-[11px] text-[var(--text-muted)]">
                      {checkedCount} / {keys.length}
                    </span>
                  </div>
                  <div className="divide-y divide-[var(--border-subtle)]">
                    {group.actions.map((act) => {
                      const enabled = Boolean(permMap[act.key]);
                      return (
                        <div key={act.key} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2 text-xs">
                          <Checkbox
                            checked={enabled}
                            onChange={(c) => setPermMap((prev) => ({ ...prev, [act.key]: c }))}
                            label={
                              <span className="flex flex-wrap items-center gap-2 text-xs">
                                <span>{act.label}</span>
                                <code className="tabular-mono text-[10px] text-[var(--text-muted)]">{act.key}</code>
                              </span>
                            }
                          />
                          {enabled && (
                            <Select
                              wrapperClassName="w-36 sm:w-40"
                              className="h-7.5 rounded-lg px-2.5 text-[11px]"
                              value={scopeOverrides[act.key] || ''}
                              onChange={(e) => {
                                const val = e.target.value;
                                setScopeOverrides((prev) => {
                                  const next = { ...prev };
                                  if (!val) delete next[act.key];
                                  else next[act.key] = val;
                                  return next;
                                });
                              }}
                            >
                              <option value="">跟随默认范围</option>
                              {SCOPE_CHOICES.map((s) => (
                                <option key={s} value={s}>
                                  {SCOPE_LABELS[s]}
                                </option>
                              ))}
                            </Select>
                          )}
                        </div>
                      );
                    })}
                  </div>
                </div>
              );
            })}
          </div>
        </form>
      </Dialog>
    </div>
  );
}
