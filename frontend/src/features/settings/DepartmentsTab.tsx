import * as React from 'react';
import { Building2, ChevronRight, Edit3, FolderTree, Plus, Trash2 } from 'lucide-react';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { AuthError } from '@/lib/auth';
import { buildDirectoryPatch } from '@/lib/org-helpers';
import { STATE_LABELS } from '@/lib/labels';
import type { Department, OrgMember, OrgRole } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Field, Input, Select } from '@/components/ui/FormControls';
import { cn } from '@/lib/cn';

function buildDeptTree(departments: Department[], parentId: string | null = null, depth = 0): Array<{ dept: Department; depth: number }> {
  const out: Array<{ dept: Department; depth: number }> = [];
  const children = departments.filter((d) => (d.parentId || null) === parentId);
  for (const child of children) {
    out.push({ dept: child, depth });
    out.push(...buildDeptTree(departments, child.id, depth + 1));
  }
  return out;
}

function countDescendants(deptId: string, departments: Department[]): number {
  const seen = new Set<string>([deptId]);
  let changed = true;
  while (changed) {
    changed = false;
    for (const d of departments) {
      if (d.parentId && seen.has(d.parentId) && !seen.has(d.id)) {
        seen.add(d.id);
        changed = true;
      }
    }
  }
  return seen.size - 1;
}

export function DepartmentsTab() {
  const { canGrant } = useOrg();
  const canManage = canGrant('organization.manage');
  const { activeOrgId, activeOrg, departments, refreshOrgMeta } = useOrg();
  const toast = useToast();

  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [membersCount, setMembersCount] = React.useState<number | null>(null);
  const [rolesCount, setRolesCount] = React.useState<number | null>(null);

  const [editModal, setEditModal] = React.useState<{ mode: 'create' | 'edit'; dept?: Department; parentId?: string | null } | null>(null);
  const [formName, setFormName] = React.useState('');
  const [formParent, setFormParent] = React.useState('');
  const [formState, setFormState] = React.useState<'active' | 'suspended'>('active');
  const [saving, setSaving] = React.useState(false);

  const [deleteTarget, setDeleteTarget] = React.useState<Department | null>(null);
  const [confirmName, setConfirmName] = React.useState('');

  React.useEffect(() => {
    setSelectedId(null);
    if (!activeOrgId) return;
    Promise.allSettled([
      apiJSON<OrgMember[] | { items?: OrgMember[] }>(`/api/v1/organizations/${encodeURIComponent(activeOrgId)}/members`),
      apiJSON<OrgRole[] | { items?: OrgRole[] }>(`/api/v1/organizations/${encodeURIComponent(activeOrgId)}/roles`),
    ]).then(([mRes, rRes]) => {
      if (mRes.status === 'fulfilled') setMembersCount(unwrapList(mRes.value).length);
      if (rRes.status === 'fulfilled') setRolesCount(unwrapList(rRes.value).length);
    });
  }, [activeOrgId]);

  const ordered = React.useMemo(() => {
    const tree = buildDeptTree(departments, null, 0);
    // Append any orphans whose parent isn't found
    const seen = new Set(tree.map((t) => t.dept.id));
    for (const d of departments) {
      if (!seen.has(d.id)) tree.push({ dept: d, depth: 0 });
    }
    return tree;
  }, [departments]);

  const selectedDept = departments.find((d) => d.id === selectedId) || null;
  const parentDept = selectedDept?.parentId ? departments.find((d) => d.id === selectedDept.parentId) : null;

  const openCreate = (parentId: string | null = null) => {
    setFormName('');
    setFormParent(parentId || '');
    setFormState('active');
    setEditModal({ mode: 'create', parentId });
  };

  const openEdit = (dept: Department) => {
    setFormName(dept.name);
    setFormParent(dept.parentId || '');
    setFormState(dept.state === 'suspended' ? 'suspended' : 'active');
    setEditModal({ mode: 'edit', dept });
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeOrgId || !formName.trim()) return;
    setSaving(true);
    try {
      if (editModal?.mode === 'create') {
        await apiJSON(`/api/v1/organizations/${encodeURIComponent(activeOrgId)}/departments`, {
          method: 'POST',
          json: { name: formName.trim(), parentId: formParent || null },
        });
        toast.success('部门已创建');
      } else if (editModal?.dept) {
        const json = buildDirectoryPatch(editModal.dept, formName, formState);
        if (Object.keys(json).length) {
          await apiJSON(`/api/v1/departments/${encodeURIComponent(editModal.dept.id)}`, { method: 'PATCH', json });
          toast.success('部门已更新');
        }
      }
      setEditModal(null);
      await refreshOrgMeta();
    } catch (err) {
      toast.error(getErrorMessage(err, '保存部门失败'));
      if (err instanceof AuthError && err.code === 'access_refresh_failed') {
        setEditModal(null);
        await refreshOrgMeta();
      }
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!deleteTarget || confirmName.trim() !== deleteTarget.name) return;
    setSaving(true);
    try {
      await apiJSON(`/api/v1/departments/${encodeURIComponent(deleteTarget.id)}`, { method: 'DELETE' });
      toast.success('部门已移至组织回收站');
      if (selectedId === deleteTarget.id) setSelectedId(null);
      setDeleteTarget(null);
      setConfirmName('');
      await refreshOrgMeta();
    } catch (err) {
      toast.error(getErrorMessage(err, '删除部门失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-[280px_1fr] items-start">
      {/* Left Tree */}
      <Card className="overflow-hidden">
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
          <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--text-primary)]">
            <FolderTree className="h-3.5 w-3.5 text-[var(--text-muted)]" />
            部门结构
          </span>
          {canManage && (
            <Button size="xs" variant="secondary" onClick={() => openCreate(null)}>
              <Plus className="h-3 w-3" />
              新建
            </Button>
          )}
        </div>
        <div className="p-2 space-y-0.5 max-h-[60dvh] overflow-y-auto">
          <button
            type="button"
            onClick={() => setSelectedId(null)}
            className={cn(
              'flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium transition-colors cursor-pointer',
              selectedId === null
                ? 'bg-[var(--accent-soft)] text-blue-700 dark:text-blue-400'
                : 'text-[var(--text-primary)] hover:bg-[var(--bg-hover)]',
            )}
          >
            <Building2 className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">{activeOrg?.name || '当前组织'}</span>
          </button>

          {ordered.map(({ dept, depth }) => (
            <button
              key={dept.id}
              type="button"
              onClick={() => setSelectedId(dept.id)}
              style={{ paddingLeft: `${12 + depth * 16}px` }}
              className={cn(
                'flex w-full items-center justify-between gap-2 rounded-lg pr-2.5 py-1.5 text-left text-xs transition-colors cursor-pointer',
                selectedId === dept.id
                  ? 'bg-[var(--accent-soft)] text-blue-700 dark:text-blue-400 font-medium'
                  : 'text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
              )}
            >
              <span className="flex items-center gap-1.5 min-w-0">
                <ChevronRight className="h-3 w-3 shrink-0 opacity-40" />
                <span className="truncate">{dept.name}</span>
              </span>
              {dept.state === 'suspended' && <Badge tone="warning" className="text-[10px]">已暂停</Badge>}
            </button>
          ))}
        </div>
      </Card>

      {/* Right Detail */}
      <Card className="p-5">
        {!selectedDept ? (
          <div className="space-y-5">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div>
                <div className="flex items-center gap-2">
                  <h3 className="text-base font-semibold text-[var(--text-primary)]">{activeOrg?.name || '组织概览'}</h3>
                  <Badge tone={activeOrg?.state === 'suspended' || activeOrg?.state === 'disabled' ? 'danger' : 'success'} dot>
                    {STATE_LABELS[activeOrg?.state || 'active'] || activeOrg?.state || '正常'}
                  </Badge>
                </div>
                <p className="mt-1 tabular-mono text-xs text-[var(--text-muted)]">ID: {activeOrg?.id || '—'}</p>
              </div>
              {canManage && (
                <Button size="sm" variant="primary" onClick={() => openCreate(null)}>
                  <Plus className="h-3.5 w-3.5" />
                  新建根部门
                </Button>
              )}
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              {[
                { label: '部门数量', value: departments.length },
                { label: '成员数量', value: membersCount ?? '—' },
                { label: '角色数量', value: rolesCount ?? '—' },
              ].map((stat) => (
                <div
                  key={stat.label}
                  className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 p-4"
                >
                  <div className="text-xs text-[var(--text-muted)]">{stat.label}</div>
                  <div className="mt-1 tabular-mono text-2xl font-semibold text-[var(--text-primary)]">{stat.value}</div>
                </div>
              ))}
            </div>
          </div>
        ) : (
          <div className="space-y-5">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div>
                <div className="flex items-center gap-2">
                  <h3 className="text-base font-semibold text-[var(--text-primary)] break-words">{selectedDept.name}</h3>
                  <Badge tone={selectedDept.state === 'suspended' ? 'warning' : 'success'} dot>
                    {STATE_LABELS[selectedDept.state || 'active'] || selectedDept.state || '正常'}
                  </Badge>
                </div>
                <p className="mt-1 tabular-mono text-xs text-[var(--text-muted)]">ID: {selectedDept.id}</p>
              </div>
              {canManage && (
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="xs" variant="secondary" onClick={() => openCreate(selectedDept.id)}>
                    <Plus className="h-3 w-3" />
                    添加子部门
                  </Button>
                  <Button size="xs" variant="secondary" onClick={() => openEdit(selectedDept)}>
                    <Edit3 className="h-3 w-3" />
                    编辑
                  </Button>
                  <Button
                    size="xs"
                    variant="danger-ghost"
                    onClick={() => {
                      setConfirmName('');
                      setDeleteTarget(selectedDept);
                    }}
                  >
                    <Trash2 className="h-3 w-3" />
                    删除
                  </Button>
                </div>
              )}
            </div>

            <div className="divide-y divide-[var(--border-subtle)] rounded-xl border border-[var(--border-subtle)] text-xs">
              <div className="flex items-center justify-between px-4 py-3">
                <span className="text-[var(--text-muted)]">上级部门</span>
                <span className="font-medium text-[var(--text-primary)]">{parentDept?.name || '无（根部门）'}</span>
              </div>
              <div className="flex items-center justify-between px-4 py-3">
                <span className="text-[var(--text-muted)]">下级部门数</span>
                <span className="tabular-mono font-medium text-[var(--text-primary)]">
                  {countDescendants(selectedDept.id, departments)}
                </span>
              </div>
              <div className="flex items-center justify-between px-4 py-3">
                <span className="text-[var(--text-muted)]">当前状态</span>
                <span>{STATE_LABELS[selectedDept.state || 'active'] || '正常'}</span>
              </div>
            </div>
          </div>
        )}
      </Card>

      {/* Create/Edit Modal */}
      <Dialog
        open={Boolean(editModal)}
        onClose={() => setEditModal(null)}
        dismissible={!saving}
        size="sm"
        title={editModal?.mode === 'create' ? '新建部门' : '编辑部门'}
        footer={
          <>
            <Button variant="secondary" disabled={saving} onClick={() => setEditModal(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="deptForm">
              保存
            </Button>
          </>
        }
      >
        <form id="deptForm" onSubmit={handleSave} className="space-y-4">
          <Field label="部门名称" required>
            <Input value={formName} onChange={(e) => setFormName(e.target.value)} required autoFocus />
          </Field>
          {editModal?.mode === 'create' ? (
            <Field label="上级部门">
              <Select value={formParent} onChange={(e) => setFormParent(e.target.value)}>
                <option value="">无（设为根部门）</option>
                {departments.map((d) => (
                  <option key={d.id} value={d.id}>
                    {d.name}
                  </option>
                ))}
              </Select>
            </Field>
          ) : (
            <Field label="部门状态">
              <Select value={formState} onChange={(e) => setFormState(e.target.value as 'active' | 'suspended')}>
                <option value="active">正常</option>
                <option value="suspended">已暂停</option>
              </Select>
            </Field>
          )}
        </form>
      </Dialog>

      {/* Delete Confirm Modal */}
      <Dialog
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        size="sm"
        title="删除部门"
        description="部门将移入组织回收站。请输入完整部门名称以确认删除。"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleteTarget(null)}>
              取消
            </Button>
            <Button
              variant="danger"
              loading={saving}
              disabled={confirmName.trim() !== deleteTarget?.name}
              type="submit"
              form="deleteDeptForm"
            >
              确认删除
            </Button>
          </>
        }
      >
        <form id="deleteDeptForm" onSubmit={handleDelete} className="space-y-3">
          <p className="text-xs text-[var(--text-secondary)]">
            请输入 <strong className="text-[var(--text-primary)]">{deleteTarget?.name}</strong> 确认操作：
          </p>
          <Input value={confirmName} onChange={(e) => setConfirmName(e.target.value)} placeholder="输入部门名称" autoFocus />
        </form>
      </Dialog>
    </div>
  );
}
