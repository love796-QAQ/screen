import * as React from 'react';
import { Edit3, KeyRound, Plus, Trash2, Users } from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { departmentOptionLabel, isDepartmentAssignable } from '@/lib/org-helpers';
import { ROLE_LABELS, STATE_LABELS } from '@/lib/labels';
import type { OrgMember, OrgRole } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Checkbox, Field, Input, Select } from '@/components/ui/FormControls';

function getMemberUsername(m: OrgMember): string {
  return m.username || m.user?.username || m.userId;
}

function getMemberRoleIds(m: OrgMember, roles: OrgRole[]): string[] {
  if (Array.isArray(m.roleIds)) return m.roleIds;
  if (Array.isArray(m.roles)) {
    return m.roles
      .map((r) => (typeof r === 'string' ? roles.find((x) => x.id === r || x.systemKey === r || x.name === r)?.id || r : r.id))
      .filter(Boolean);
  }
  return [];
}

function getMemberRoleNames(m: OrgMember, roles: OrgRole[]): string[] {
  const ids = getMemberRoleIds(m, roles);
  return ids.map((id) => {
    const found = roles.find((r) => r.id === id);
    if (!found) return ROLE_LABELS[id] || id;
    return (found.systemKey && ROLE_LABELS[found.systemKey]) || found.name;
  });
}

export function MembersTab() {
  const { isPlatformAdmin } = useAuth();
  const { activeOrgId, departments } = useOrg();
  const toast = useToast();
  const confirm = useConfirm();

  const [members, setMembers] = React.useState<OrgMember[]>([]);
  const [roles, setRoles] = React.useState<OrgRole[]>([]);
  const [loading, setLoading] = React.useState(false);

  const [modal, setModal] = React.useState<{ mode: 'create' | 'edit'; member?: OrgMember } | null>(null);
  const [username, setUsername] = React.useState('');
  const [displayName, setDisplayName] = React.useState('');
  const [password, setPassword] = React.useState('');
  const [departmentId, setDepartmentId] = React.useState('');
  const [roleIds, setRoleIds] = React.useState<string[]>([]);
  const [state, setState] = React.useState<'active' | 'suspended'>('active');
  const [scopeMode, setScopeMode] = React.useState<'role' | 'departments'>('role');
  const [accessDeptIds, setAccessDeptIds] = React.useState<string[]>([]);
  const [origRoleIds, setOrigRoleIds] = React.useState<string[]>([]);
  const [origAccessDepts, setOrigAccessDepts] = React.useState<string[] | null>(null);
  const editingExplicitScope = modal?.mode === 'edit' && Array.isArray(origAccessDepts);
  const [saving, setSaving] = React.useState(false);

  const [pwdTarget, setPwdTarget] = React.useState<OrgMember | null>(null);
  const [resetPwd, setResetPwd] = React.useState('');

  const load = React.useCallback(async () => {
    if (!activeOrgId) return;
    setLoading(true);
    try {
      const [mData, rData] = await Promise.all([
        apiJSON<OrgMember[] | { items?: OrgMember[] }>(`/api/v1/organizations/${encodeURIComponent(activeOrgId)}/members`),
        apiJSON<OrgRole[] | { items?: OrgRole[] }>(`/api/v1/organizations/${encodeURIComponent(activeOrgId)}/roles`),
      ]);
      setMembers(unwrapList(mData));
      setRoles(unwrapList(rData));
    } catch (err) {
      toast.error(getErrorMessage(err, '加载组织成员失败'));
    } finally {
      setLoading(false);
    }
  }, [activeOrgId, toast]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const hasOrgAdminRole = roleIds.some((id) => roles.find((r) => r.id === id)?.systemKey === 'org_admin');

  const openCreate = () => {
    setUsername('');
    setDisplayName('');
    setPassword('');
    setDepartmentId(departments.find(isDepartmentAssignable)?.id || '');
    const defaultRole = roles.find((r) => r.systemKey === 'operator')?.id || roles[0]?.id || '';
    setRoleIds(defaultRole ? [defaultRole] : []);
    setState('active');
    setScopeMode('role');
    setAccessDeptIds([]);
    setModal({ mode: 'create' });
  };

  const openEdit = (m: OrgMember) => {
    const rIds = getMemberRoleIds(m, roles);
    setDepartmentId(m.departmentId || '');
    setRoleIds(rIds);
    setOrigRoleIds(rIds);
    setState(m.state === 'suspended' ? 'suspended' : 'active');
    const customDepts = m.accessDepartmentIds ?? null;
    setOrigAccessDepts(customDepts);
    if (Array.isArray(customDepts)) {
      setScopeMode('departments');
      setAccessDeptIds(customDepts);
    } else {
      setScopeMode('role');
      setAccessDeptIds([]);
    }
    setModal({ mode: 'edit', member: m });
  };

  const toggleRole = (id: string, checked: boolean) => {
    setRoleIds((prev) => (checked ? [...new Set([...prev, id])] : prev.filter((x) => x !== id)));
  };

  const toggleAccessDept = (id: string, checked: boolean) => {
    setAccessDeptIds((prev) => (checked ? [...new Set([...prev, id])] : prev.filter((x) => x !== id)));
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeOrgId) return;
    if (scopeMode === 'departments' && hasOrgAdminRole) {
      toast.warning('组织管理员默认管理整个组织，不能同时指定自定义部门范围');
      return;
    }
    if (scopeMode === 'departments' && accessDeptIds.length === 0 && !editingExplicitScope) {
      toast.warning('请至少选择一个可访问部门');
      return;
    }
    if (scopeMode === 'role' && !hasOrgAdminRole && !departmentId) {
      toast.warning('非组织管理员需要选择主属部门');
      return;
    }

    setSaving(true);
    try {
      if (modal?.mode === 'create') {
        await apiJSON(`/api/v1/organizations/${encodeURIComponent(activeOrgId)}/members/new-account`, {
          method: 'POST',
          json: {
            username: username.trim(),
            displayName: displayName.trim() || username.trim(),
            password,
            departmentId: departmentId || null,
            roleIds,
            ...(scopeMode === 'departments' ? { accessDepartmentIds: accessDeptIds } : {}),
          },
        });
        toast.success('已新建账号并加入组织');
      } else if (modal?.member) {
        const body: Record<string, unknown> = {};
        if (departmentId !== (modal.member.departmentId || '')) body.departmentId = departmentId || null;
        if (state !== (modal.member.state === 'suspended' ? 'suspended' : 'active')) body.state = state;
        const rolesChanged =
          roleIds.length !== origRoleIds.length || roleIds.some((id) => !origRoleIds.includes(id));
        if (rolesChanged) body.roleIds = roleIds;

        const nextAccess = scopeMode === 'departments' ? accessDeptIds : null;
        const accessChanged = JSON.stringify(nextAccess) !== JSON.stringify(origAccessDepts);
        if (accessChanged) body.accessDepartmentIds = nextAccess;

        if (Object.keys(body).length) {
          await apiJSON(
            `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/members/${encodeURIComponent(modal.member.userId)}`,
            { method: 'PATCH', json: body },
          );
          toast.success('成员信息已更新');
        }
      }
      setModal(null);
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '保存成员失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleResetPwd = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeOrgId || !pwdTarget || !resetPwd) return;
    setSaving(true);
    try {
      await apiJSON(
        `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/members/${encodeURIComponent(pwdTarget.userId)}/password`,
        { method: 'POST', json: { password: resetPwd } },
      );
      toast.success('密码已重置');
      setPwdTarget(null);
      setResetPwd('');
    } catch (err) {
      toast.error(getErrorMessage(err, '重置密码失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleRemove = async (m: OrgMember) => {
    const ok = await confirm({
      title: '移除组织成员',
      message: `确定将成员「${getMemberUsername(m)}」从当前组织移除？`,
      confirmLabel: '确认移除',
      danger: true,
    });
    if (!ok || !activeOrgId) return;
    try {
      await apiJSON(
        `/api/v1/organizations/${encodeURIComponent(activeOrgId)}/members/${encodeURIComponent(m.userId)}`,
        { method: 'DELETE' },
      );
      toast.success('成员已移除');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '移除成员失败'));
    }
  };

  return (
    <Card className="overflow-hidden">
      <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-5 py-3.5">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">组织成员</h3>
          <p className="text-xs text-[var(--text-muted)]">管理当前组织成员的角色与部门访问范围</p>
        </div>
        <Button size="sm" variant="primary" onClick={openCreate}>
          <Plus className="h-3.5 w-3.5" />
          新建成员
        </Button>
      </div>

      {members.length === 0 ? (
        <EmptyState
          icon={<Users className="h-5 w-5" />}
          title={loading ? '正在加载成员…' : '暂无组织成员'}
        />
      ) : (
        <>
          {/* Mobile cards */}
          <div className="divide-y divide-[var(--border-subtle)] md:hidden">
            {members.map((m) => (
              <div key={`m-${m.userId}`} className="p-4 space-y-2.5 text-xs">
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="tabular-mono text-sm font-medium text-[var(--text-primary)] break-all">
                      {getMemberUsername(m)}
                    </div>
                    <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">
                      部门：{m.departmentName || departments.find((d) => d.id === m.departmentId)?.name || '—'}
                    </div>
                  </div>
                  <Badge tone={m.state === 'suspended' ? 'danger' : 'success'} dot className="shrink-0">
                    {STATE_LABELS[m.state || 'active'] || '正常'}
                  </Badge>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {getMemberRoleNames(m, roles).map((name, i) => (
                    <Badge key={i} tone="info">
                      {name}
                    </Badge>
                  ))}
                </div>
                <div className="flex flex-wrap items-center justify-end gap-1.5 pt-0.5">
                  <Button size="xs" variant="secondary" onClick={() => openEdit(m)}>
                    <Edit3 className="h-3.5 w-3.5" />
                    编辑
                  </Button>
                  {isPlatformAdmin && (
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => {
                        setResetPwd('');
                        setPwdTarget(m);
                      }}
                    >
                      <KeyRound className="h-3.5 w-3.5" />
                      重置密码
                    </Button>
                  )}
                  <Button size="xs" variant="danger-ghost" onClick={() => void handleRemove(m)}>
                    <Trash2 className="h-3.5 w-3.5" />
                    删除
                  </Button>
                </div>
              </div>
            ))}
          </div>

          {/* Desktop table */}
          <div className="hidden md:block overflow-x-auto">
            <table className="w-full min-w-[640px] text-left text-xs">
              <thead>
                <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                  <th className="px-4 py-3 font-medium">账号</th>
                  <th className="px-4 py-3 font-medium">主属部门</th>
                  <th className="px-4 py-3 font-medium">角色</th>
                  <th className="px-4 py-3 font-medium">状态</th>
                  <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-subtle)]">
                {members.map((m) => (
                  <tr key={m.userId} className="hover:bg-[var(--bg-hover)]/40">
                    <td className="px-4 py-3 font-medium text-[var(--text-primary)]">
                      <div className="tabular-mono">{getMemberUsername(m)}</div>
                    </td>
                    <td className="px-4 py-3 text-[var(--text-secondary)]">
                      {m.departmentName || departments.find((d) => d.id === m.departmentId)?.name || '—'}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-wrap gap-1">
                        {getMemberRoleNames(m, roles).map((name, i) => (
                          <Badge key={i} tone="info">
                            {name}
                          </Badge>
                        ))}
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <Badge tone={m.state === 'suspended' ? 'danger' : 'success'} dot>
                        {STATE_LABELS[m.state || 'active'] || '正常'}
                      </Badge>
                    </td>
                    <td className="px-4 py-3 text-right whitespace-nowrap">
                      <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                        <Button size="xs" variant="ghost" onClick={() => openEdit(m)}>
                          <Edit3 className="h-3.5 w-3.5" />
                          编辑
                        </Button>
                        {isPlatformAdmin && (
                          <Button
                            size="xs"
                            variant="ghost"
                            onClick={() => {
                              setResetPwd('');
                              setPwdTarget(m);
                            }}
                          >
                            <KeyRound className="h-3.5 w-3.5" />
                            重置密码
                          </Button>
                        )}
                        <Button size="xs" variant="danger-ghost" onClick={() => void handleRemove(m)}>
                          <Trash2 className="h-3.5 w-3.5" />
                          删除
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}

      {/* Create / Edit Modal */}
      <Dialog
        open={Boolean(modal)}
        onClose={() => setModal(null)}
        dismissible={!saving}
        size="md"
        title={modal?.mode === 'create' ? '新建账号并加入组织' : `编辑成员：${modal?.member ? getMemberUsername(modal.member) : ''}`}
        footer={
          <>
            <Button variant="secondary" disabled={saving} onClick={() => setModal(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="memberForm">
              保存
            </Button>
          </>
        }
      >
        <form id="memberForm" onSubmit={handleSave} className="space-y-4">
          {modal?.mode === 'create' && (
            <>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <Field label="登录账号" required>
                  <Input value={username} onChange={(e) => setUsername(e.target.value)} required className="tabular-mono" />
                </Field>
                <Field label="显示名称">
                  <Input value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
                </Field>
              </div>
              <Field label="初始密码" required>
                <Input type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
              </Field>
            </>
          )}

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Field label="主属部门" required={!hasOrgAdminRole}>
              <Select value={departmentId} onChange={(e) => setDepartmentId(e.target.value)}>
                <option value="">不指定</option>
                {departments.map((d) => (
                  <option key={d.id} value={d.id} disabled={!isDepartmentAssignable(d)}>
                    {departmentOptionLabel(d)}
                  </option>
                ))}
              </Select>
            </Field>
            {modal?.mode === 'edit' && (
              <Field label="组织内状态">
                <Select value={state} onChange={(e) => setState(e.target.value as 'active' | 'suspended')}>
                  <option value="active">正常</option>
                  <option value="suspended">已暂停</option>
                </Select>
              </Field>
            )}
          </div>

          <Field label="分配角色">
            <div className="flex flex-wrap gap-3 rounded-xl border border-[var(--border-subtle)] p-3">
              {roles.map((r) => (
                <Checkbox
                  key={r.id}
                  checked={roleIds.includes(r.id)}
                  onChange={(c) => toggleRole(r.id, c)}
                  label={(r.systemKey && ROLE_LABELS[r.systemKey]) || r.name}
                />
              ))}
            </div>
          </Field>

          <Field label="部门访问范围">
            <Select
              value={scopeMode}
              onChange={(e) => setScopeMode(e.target.value as 'role' | 'departments')}
              disabled={hasOrgAdminRole}
            >
              <option value="role">跟随角色默认范围</option>
              <option value="departments">手动指定可访问部门</option>
            </Select>
          </Field>

          {scopeMode === 'departments' && !hasOrgAdminRole && (
            <div className="max-h-40 space-y-2 overflow-y-auto rounded-xl border border-[var(--border-subtle)] p-3">
              {editingExplicitScope && accessDeptIds.length === 0 && (
                <p className="text-xs text-[var(--text-muted)]">保存后，该成员将无法访问任何部门。</p>
              )}
              {departments.map((d) => (
                <Checkbox
                  key={d.id}
                  checked={accessDeptIds.includes(d.id)}
                  disabled={!isDepartmentAssignable(d) && !accessDeptIds.includes(d.id)}
                  onChange={(c) => toggleAccessDept(d.id, c)}
                  label={departmentOptionLabel(d)}
                />
              ))}
            </div>
          )}
        </form>
      </Dialog>

      {/* Reset Password Dialog */}
      <Dialog
        open={Boolean(pwdTarget)}
        onClose={() => setPwdTarget(null)}
        size="sm"
        title={`重置密码：${pwdTarget ? getMemberUsername(pwdTarget) : ''}`}
        footer={
          <>
            <Button variant="secondary" onClick={() => setPwdTarget(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="resetMemberPwdForm">
              确认重置
            </Button>
          </>
        }
      >
        <form id="resetMemberPwdForm" onSubmit={handleResetPwd} className="space-y-3">
          <Field label="新密码" required>
            <Input type="password" autoComplete="new-password" value={resetPwd} onChange={(e) => setResetPwd(e.target.value)} required autoFocus />
          </Field>
        </form>
      </Dialog>
    </Card>
  );
}
