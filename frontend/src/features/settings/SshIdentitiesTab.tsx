import * as React from 'react';
import { Edit3, KeyRound, Plus, Trash2 } from 'lucide-react';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { STATE_LABELS } from '@/lib/labels';
import type { SSHIdentity } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Field, Input, Select, Textarea } from '@/components/ui/FormControls';

export function SshIdentitiesTab() {
  const { activeOrgId, canGrant } = useOrg();
  const canManage = canGrant('ssh.identity.manage');
  const toast = useToast();
  const confirm = useConfirm();

  const [items, setItems] = React.useState<SSHIdentity[]>([]);
  const [loading, setLoading] = React.useState(false);

  const [modal, setModal] = React.useState<{ mode: 'create' | 'edit'; item?: SSHIdentity } | null>(null);
  const [name, setName] = React.useState('');
  const [username, setUsername] = React.useState('root');
  const [authType, setAuthType] = React.useState<'password' | 'private_key'>('password');
  const [password, setPassword] = React.useState('');
  const [privateKey, setPrivateKey] = React.useState('');
  const [saving, setSaving] = React.useState(false);

  const load = React.useCallback(async () => {
    if (!activeOrgId) return;
    setLoading(true);
    try {
      const url = `/api/v1/ssh-identities?organizationId=${encodeURIComponent(activeOrgId)}`;
      const data = await apiJSON<SSHIdentity[] | { items?: SSHIdentity[] }>(url);
      setItems(unwrapList(data));
    } catch (err) {
      toast.error(getErrorMessage(err, '加载 SSH 身份库失败'));
    } finally {
      setLoading(false);
    }
  }, [activeOrgId, toast]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const openCreate = () => {
    if (!canManage) return;
    setName('');
    setUsername('root');
    setAuthType('password');
    setPassword('');
    setPrivateKey('');
    setModal({ mode: 'create' });
  };

  const openEdit = (item: SSHIdentity) => {
    if (!canManage) return;
    setName(item.name);
    setUsername(item.username);
    setAuthType(item.authType);
    setPassword('');
    setPrivateKey('');
    setModal({ mode: 'edit', item });
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim() || !username.trim()) return;
    setSaving(true);
    try {
      const body: Record<string, unknown> = {
        organizationId: activeOrgId || undefined,
        name: name.trim(),
        username: username.trim(),
        authType,
        ...(authType === 'password' && password ? { password } : {}),
        ...(authType === 'private_key' && privateKey ? { privateKey } : {}),
      };
      if (modal?.mode === 'create') {
        await apiJSON('/api/v1/ssh-identities', { method: 'POST', json: body });
        toast.success('已新建 SSH 身份');
      } else if (modal?.item) {
        await apiJSON(`/api/v1/ssh-identities/${encodeURIComponent(modal.item.id)}`, { method: 'PUT', json: body });
        toast.success('SSH 身份已更新');
      }
      setPassword('');
      setPrivateKey('');
      setModal(null);
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '保存 SSH 身份失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (item: SSHIdentity) => {
    const ok = await confirm({
      title: '删除 SSH 身份',
      message: `确定删除 SSH 身份「${item.name}」？已被设备或网关引用的身份无法删除。`,
      confirmLabel: '确认删除',
      danger: true,
    });
    if (!ok) return;
    try {
      await apiJSON(`/api/v1/ssh-identities/${encodeURIComponent(item.id)}`, { method: 'DELETE' });
      toast.success('已删除 SSH 身份');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '删除失败'));
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">SSH 身份库</h3>
          <p className="text-xs text-[var(--text-muted)]">集中管理复用的 SSH 账号与凭据，密钥/密码保存后不再明文回显</p>
        </div>
        {canManage && (
          <Button size="sm" variant="primary" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" />
            新建身份
          </Button>
        )}
      </div>

      {items.length === 0 ? (
        <Card>
          <EmptyState
            icon={<KeyRound className="h-5 w-5" />}
            title={loading ? '正在加载身份库…' : '暂无 SSH 身份'}
            description={
              canManage
                ? '点击「新建身份」创建可复用的密码或私钥凭据。'
                : '当前账号仅具查看权限，如需新建或修改身份请联系管理员。'
            }
          />
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
          {items.map((item) => (
            <Card key={item.id} className="flex flex-col justify-between p-4 gap-4">
              <div className="space-y-2">
                <div className="flex items-start justify-between gap-2">
                  <span className="text-sm font-semibold text-[var(--text-primary)] break-words">{item.name}</span>
                  <Badge tone={item.state === 'disabled' ? 'danger' : 'success'} dot>
                    {STATE_LABELS[item.state || 'active'] || '正常'}
                  </Badge>
                </div>
                <div className="flex flex-wrap items-center gap-2 text-xs text-[var(--text-muted)]">
                  <span className="tabular-mono">用户：{item.username}</span>
                  <Badge tone="neutral">{item.authType === 'private_key' ? 'SSH 私钥' : '密码'}</Badge>
                </div>
              </div>
              {canManage && (
                <div className="flex items-center justify-end gap-1.5 border-t border-[var(--border-subtle)] pt-3">
                  <Button size="xs" variant="secondary" onClick={() => openEdit(item)}>
                    <Edit3 className="h-3 w-3" />
                    编辑
                  </Button>
                  <Button size="xs" variant="danger-ghost" onClick={() => void handleDelete(item)}>
                    <Trash2 className="h-3 w-3" />
                    删除
                  </Button>
                </div>
              )}
            </Card>
          ))}
        </div>
      )}

      <Dialog
        open={Boolean(modal)}
        onClose={() => {
          setPassword('');
          setPrivateKey('');
          setModal(null);
        }}
        dismissible={!saving}
        size="sm"
        title={modal?.mode === 'create' ? '新建 SSH 身份' : '编辑 SSH 身份'}
        footer={
          <>
            <Button
              variant="secondary"
              disabled={saving}
              onClick={() => {
                setPassword('');
                setPrivateKey('');
                setModal(null);
              }}
            >
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="sshIdentityForm">
              保存
            </Button>
          </>
        }
      >
        <form id="sshIdentityForm" onSubmit={handleSave} className="space-y-4">
          <Field label="身份名称" required>
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="如：食堂终端通用 root" required />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="用户名" required>
              <Input value={username} onChange={(e) => setUsername(e.target.value)} className="tabular-mono" required />
            </Field>
            <Field label="认证方式">
              <Select value={authType} onChange={(e) => setAuthType(e.target.value as 'password' | 'private_key')}>
                <option value="password">密码</option>
                <option value="private_key">SSH 私钥</option>
              </Select>
            </Field>
          </div>
          {authType === 'password' ? (
            <Field label={modal?.mode === 'edit' ? '密码（留空保持不变）' : '密码'} required={modal?.mode === 'create'}>
              <Input
                type="password"
                autoComplete="new-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required={modal?.mode === 'create'}
              />
            </Field>
          ) : (
            <Field label={modal?.mode === 'edit' ? '私钥（留空保持不变）' : '私钥内容'} required={modal?.mode === 'create'}>
              <Textarea
                value={privateKey}
                onChange={(e) => setPrivateKey(e.target.value)}
                className="tabular-mono text-xs"
                required={modal?.mode === 'create'}
              />
            </Field>
          )}
        </form>
      </Dialog>
    </div>
  );
}
