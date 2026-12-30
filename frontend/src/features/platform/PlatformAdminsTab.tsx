import * as React from 'react';
import { KeyRound, Plus, ShieldCheck, Trash2 } from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import type { PlatformAdmin } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Field, Input, Switch } from '@/components/ui/FormControls';

export function PlatformAdminsTab() {
  const { identity } = useAuth();
  const toast = useToast();
  const confirm = useConfirm();

  const [admins, setAdmins] = React.useState<PlatformAdmin[]>([]);
  const [loading, setLoading] = React.useState(false);

  const [createOpen, setCreateOpen] = React.useState(false);
  const [username, setUsername] = React.useState('');
  const [displayName, setDisplayName] = React.useState('');
  const [password, setPassword] = React.useState('');
  const [saving, setSaving] = React.useState(false);

  const [pwdTarget, setPwdTarget] = React.useState<PlatformAdmin | null>(null);
  const [resetPwd, setResetPwd] = React.useState('');

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiJSON<PlatformAdmin[] | { items?: PlatformAdmin[] }>('/api/v1/platform-administrators');
      setAdmins(unwrapList(res));
    } catch (err) {
      toast.error(getErrorMessage(err, '加载平台管理员失败'));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!username.trim() || !password) return;
    setSaving(true);
    try {
      await apiJSON('/api/v1/platform-administrators', {
        method: 'POST',
        json: {
          username: username.trim(),
          displayName: displayName.trim() || username.trim(),
          password,
        },
      });
      toast.success('平台管理员已创建');
      setCreateOpen(false);
      setUsername('');
      setDisplayName('');
      setPassword('');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '创建管理员失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleToggle = async (admin: PlatformAdmin, enabled: boolean) => {
    const id = admin.id || admin.userId || '';
    try {
      await apiJSON(`/api/v1/platform-administrators/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        json: { disabled: !enabled },
      });
      toast.success(enabled ? '已启用管理员' : '已禁用管理员');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '更新状态失败'));
    }
  };

  const handleResetPwd = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!pwdTarget || !resetPwd) return;
    const id = pwdTarget.id || pwdTarget.userId || '';
    setSaving(true);
    try {
      await apiJSON(`/api/v1/platform-administrators/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        json: { password: resetPwd },
      });
      toast.success('管理员密码已重置');
      setPwdTarget(null);
      setResetPwd('');
    } catch (err) {
      toast.error(getErrorMessage(err, '重置密码失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (admin: PlatformAdmin) => {
    const id = admin.id || admin.userId || '';
    const ok = await confirm({
      title: '删除平台管理员',
      message: `确定删除管理员账号「${admin.username}」？`,
      confirmLabel: '确认删除',
      danger: true,
    });
    if (!ok) return;
    try {
      await apiJSON(`/api/v1/platform-administrators/${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success('已删除管理员');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '删除失败'));
    }
  };

  return (
    <Card className="overflow-hidden">
      <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-5 py-3.5">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">平台管理员</h3>
          <p className="text-xs text-[var(--text-muted)]">拥有全局组织、网关、组网、版本与安全设置权限</p>
        </div>
        <Button size="sm" variant="primary" onClick={() => setCreateOpen(true)}>
          <Plus className="h-3.5 w-3.5" />
          新建管理员
        </Button>
      </div>

      {admins.length === 0 ? (
        <EmptyState icon={<ShieldCheck className="h-5 w-5" />} title={loading ? '正在加载…' : '暂无记录'} />
      ) : (
        <>
          {/* Mobile cards */}
          <div className="divide-y divide-[var(--border-subtle)] md:hidden">
            {admins.map((a) => {
              const isSelf = a.username === identity?.username;
              const locked = Boolean(a.isProtected) || isSelf;
              const disabled = Boolean(a.disabled) || a.state === 'disabled';
              return (
                <div key={`m-${a.id || a.userId || a.username}`} className="p-4 space-y-2.5 text-xs">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="tabular-mono text-sm font-medium text-[var(--text-primary)] break-all">
                          {a.username}
                        </span>
                        {isSelf && <Badge tone="info">当前账号</Badge>}
                        {a.isProtected && <Badge tone="purple">受保护</Badge>}
                      </div>
                      {a.displayName && a.displayName !== a.username && (
                        <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">{a.displayName}</div>
                      )}
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      <Badge tone={disabled ? 'danger' : 'success'}>{disabled ? '已禁用' : '正常'}</Badge>
                      <Switch
                        checked={!disabled}
                        disabled={locked}
                        label={`切换 ${a.username} 启用状态`}
                        onChange={(next) => void handleToggle(a, next)}
                      />
                    </div>
                  </div>
                  <div className="flex items-center justify-end gap-1.5">
                    <Button
                      size="xs"
                      variant="secondary"
                      onClick={() => {
                        setResetPwd('');
                        setPwdTarget(a);
                      }}
                    >
                      <KeyRound className="h-3.5 w-3.5" />
                      重置密码
                    </Button>
                    {!locked && (
                      <Button size="xs" variant="danger-ghost" onClick={() => void handleDelete(a)}>
                        <Trash2 className="h-3.5 w-3.5" />
                        删除
                      </Button>
                    )}
                  </div>
                </div>
              );
            })}
          </div>

          {/* Desktop table */}
          <div className="hidden md:block overflow-x-auto">
            <table className="w-full min-w-[540px] text-left text-xs">
              <thead>
                <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                  <th className="px-4 py-3 font-medium">账号</th>
                  <th className="px-4 py-3 font-medium">角色</th>
                  <th className="px-4 py-3 font-medium">状态</th>
                  <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-subtle)]">
                {admins.map((a) => {
                  const isSelf = a.username === identity?.username;
                  const locked = Boolean(a.isProtected) || isSelf;
                  const disabled = Boolean(a.disabled) || a.state === 'disabled';
                  return (
                    <tr key={a.id || a.userId || a.username} className="hover:bg-[var(--bg-hover)]/40">
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-2">
                          <span className="tabular-mono font-medium text-[var(--text-primary)]">{a.username}</span>
                          {isSelf && <Badge tone="info">当前账号</Badge>}
                          {a.isProtected && <Badge tone="purple">受保护</Badge>}
                        </div>
                        {a.displayName && a.displayName !== a.username && (
                          <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">{a.displayName}</div>
                        )}
                      </td>
                      <td className="px-4 py-3">管理员</td>
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-2">
                          <Switch
                            checked={!disabled}
                            disabled={locked}
                            label={`切换 ${a.username} 启用状态`}
                            onChange={(next) => void handleToggle(a, next)}
                          />
                          <Badge tone={disabled ? 'danger' : 'success'}>{disabled ? '已禁用' : '正常'}</Badge>
                        </div>
                      </td>
                      <td className="px-4 py-3 text-right whitespace-nowrap">
                        <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                          <Button
                            size="xs"
                            variant="ghost"
                            onClick={() => {
                              setResetPwd('');
                              setPwdTarget(a);
                            }}
                          >
                            <KeyRound className="h-3.5 w-3.5" />
                            重置密码
                          </Button>
                          {!locked && (
                            <Button size="xs" variant="danger-ghost" onClick={() => void handleDelete(a)}>
                              <Trash2 className="h-3.5 w-3.5" />
                              删除
                            </Button>
                          )}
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

      <Dialog
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        dismissible={!saving}
        size="sm"
        title="新建平台管理员"
        footer={
          <>
            <Button variant="secondary" disabled={saving} onClick={() => setCreateOpen(false)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="createAdminForm">
              创建
            </Button>
          </>
        }
      >
        <form id="createAdminForm" onSubmit={handleCreate} className="space-y-4">
          <Field label="账号" required>
            <Input value={username} onChange={(e) => setUsername(e.target.value)} className="tabular-mono" required />
          </Field>
          <Field label="显示名称">
            <Input value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
          </Field>
          <Field label="初始密码" required>
            <Input type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
          </Field>
        </form>
      </Dialog>

      <Dialog
        open={Boolean(pwdTarget)}
        onClose={() => setPwdTarget(null)}
        size="sm"
        title={`重置密码：${pwdTarget?.username || ''}`}
        footer={
          <>
            <Button variant="secondary" onClick={() => setPwdTarget(null)}>
              取消
            </Button>
            <Button variant="primary" loading={saving} type="submit" form="resetAdminPwdForm">
              确认重置
            </Button>
          </>
        }
      >
        <form id="resetAdminPwdForm" onSubmit={handleResetPwd} className="space-y-3">
          <Field label="新密码" required>
            <Input type="password" autoComplete="new-password" value={resetPwd} onChange={(e) => setResetPwd(e.target.value)} required autoFocus />
          </Field>
        </form>
      </Dialog>
    </Card>
  );
}
