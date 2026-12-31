import * as React from 'react';
import { Building2, Edit3, Plus, Trash2 } from 'lucide-react';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { AuthError } from '@/lib/auth';
import { buildDirectoryPatch } from '@/lib/org-helpers';
import { STATE_LABELS } from '@/lib/labels';
import type { Organization } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Field, Input, Select } from '@/components/ui/FormControls';

export function OrganizationsTab() {
  const { allOrganizations: organizations, refreshOrgMeta } = useOrg();
  const toast = useToast();

  const [modal, setModal] = React.useState<{ mode: 'create' | 'edit'; org?: Organization } | null>(null);
  const [name, setName] = React.useState('');
  const [state, setState] = React.useState<'active' | 'suspended'>('active');
  const [saving, setSaving] = React.useState(false);

  const [deleteTarget, setDeleteTarget] = React.useState<Organization | null>(null);
  const [confirmName, setConfirmName] = React.useState('');

  const openCreate = () => {
    setName('');
    setState('active');
    setModal({ mode: 'create' });
  };

  const openEdit = (org: Organization) => {
    setName(org.name);
    setState(org.state === 'suspended' ? 'suspended' : 'active');
    setModal({ mode: 'edit', org });
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    setSaving(true);
    try {
      if (modal?.mode === 'create') {
        await apiJSON('/api/v1/organizations', { method: 'POST', json: { name: name.trim() } });
        toast.success('组织已创建');
      } else if (modal?.org) {
        const json = buildDirectoryPatch(modal.org, name, state);
        if (Object.keys(json).length) {
          await apiJSON(`/api/v1/organizations/${encodeURIComponent(modal.org.id)}`, { method: 'PATCH', json });
          toast.success('组织已更新');
        }
      }
      setModal(null);
      await refreshOrgMeta();
    } catch (err) {
      toast.error(getErrorMessage(err, '保存组织失败'));
      if (err instanceof AuthError && err.code === 'access_refresh_failed') {
        setModal(null);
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
      await apiJSON(`/api/v1/organizations/${encodeURIComponent(deleteTarget.id)}`, { method: 'DELETE' });
      toast.success('组织已移入平台回收站');
      setDeleteTarget(null);
      setConfirmName('');
      await refreshOrgMeta();
    } catch (err) {
      toast.error(getErrorMessage(err, '删除组织失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">组织管理</h3>
          <p className="text-xs text-[var(--text-muted)]">管理平台下的全部租户组织、状态与资源分布</p>
        </div>
        <Button size="sm" variant="primary" onClick={openCreate}>
          <Plus className="h-3.5 w-3.5" />
          新建组织
        </Button>
      </div>

      {organizations.length === 0 ? (
        <Card>
          <EmptyState icon={<Building2 className="h-5 w-5" />} title="暂无组织" />
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
          {organizations.map((org) => (
            <Card key={org.id} className="flex flex-col justify-between p-4 gap-4">
              <div className="space-y-2">
                <div className="flex items-start justify-between gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <Building2 className="h-4 w-4 text-blue-500 shrink-0" />
                    <span className="text-sm font-semibold text-[var(--text-primary)] break-words">{org.name}</span>
                  </div>
                  <Badge tone={org.state === 'suspended' ? 'danger' : 'success'} dot>
                    {STATE_LABELS[org.state || 'active'] || '正常'}
                  </Badge>
                </div>
                <div className="tabular-mono text-[11px] text-[var(--text-muted)]">ID: {org.id}</div>
                <div className="flex flex-wrap gap-3 pt-1 text-xs text-[var(--text-secondary)] tabular-mono">
                  <span>部门 {org.departmentCount ?? '—'}</span>
                  <span>成员 {org.memberCount ?? '—'}</span>
                  <span>网关 {org.gatewayCount ?? '—'}</span>
                </div>
              </div>
              <div className="flex items-center justify-end gap-1.5 border-t border-[var(--border-subtle)] pt-3">
                <Button size="xs" variant="secondary" onClick={() => openEdit(org)}>
                  <Edit3 className="h-3 w-3" />
                  编辑
                </Button>
                <Button
                  size="xs"
                  variant="danger-ghost"
                  onClick={() => {
                    setConfirmName('');
                    setDeleteTarget(org);
                  }}
                >
                  <Trash2 className="h-3 w-3" />
                  删除
                </Button>
              </div>
            </Card>
          ))}
        </div>
      )}

      <Dialog
        open={Boolean(modal)}
        onClose={() => setModal(null)}
        dismissible={!saving}
        size="sm"
        title={modal?.mode === 'create' ? '新建组织' : '编辑组织'}
        footer={
          <>
            <Button variant="secondary" disabled={saving} onClick={() => setModal(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="orgForm">
              保存
            </Button>
          </>
        }
      >
        <form id="orgForm" onSubmit={handleSave} className="space-y-4">
          <Field label="组织名称" required>
            <Input value={name} onChange={(e) => setName(e.target.value)} required autoFocus />
          </Field>
          {modal?.mode === 'edit' && (
            <Field label="状态">
              <Select value={state} onChange={(e) => setState(e.target.value as 'active' | 'suspended')}>
                <option value="active">正常</option>
                <option value="suspended">已暂停</option>
              </Select>
            </Field>
          )}
        </form>
      </Dialog>

      <Dialog
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        size="sm"
        title="删除组织"
        description="组织将移入平台回收站。请输入完整组织名称确认。"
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
              form="deleteOrgForm"
            >
              确认删除
            </Button>
          </>
        }
      >
        <form id="deleteOrgForm" onSubmit={handleDelete} className="space-y-3">
          <p className="text-xs text-[var(--text-secondary)]">
            请输入 <strong className="text-[var(--text-primary)]">{deleteTarget?.name}</strong> 确认删除：
          </p>
          <Input value={confirmName} onChange={(e) => setConfirmName(e.target.value)} autoFocus />
        </form>
      </Dialog>
    </div>
  );
}
