import * as React from 'react';
import { Laptop, Trash2 } from 'lucide-react';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { CLIENT_STATE_LABELS } from '@/lib/labels';
import { formatDateTime } from '@/lib/time';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import type { HeadscaleClient } from '@/types/api';
import { Dialog } from '@/components/ui/Dialog';
import { Button } from '@/components/ui/Button';
import { Badge } from '@/components/ui/Primitives';
import { CopyButton } from '@/components/ui/CopyButton';
import { Field, Input } from '@/components/ui/FormControls';
import { cn } from '@/lib/cn';

const PLATFORMS = ['Windows', 'macOS', 'Android', 'iOS', 'Linux', 'sing-box'] as const;

export function MyClientsDialog({
  open,
  joinAuthId,
  onClose,
}: {
  open: boolean;
  joinAuthId?: string | null;
  onClose: () => void;
}) {
  const { refreshMeshClients } = useOrg();
  const toast = useToast();
  const confirm = useConfirm();

  const [clients, setClients] = React.useState<HeadscaleClient[]>([]);
  const [headscaleUrl, setHeadscaleUrl] = React.useState('');
  const [platform, setPlatform] = React.useState<(typeof PLATFORMS)[number]>('Windows');
  const [joinName, setJoinName] = React.useState('');
  const [submitting, setSubmitting] = React.useState(false);

  const load = React.useCallback(async () => {
    try {
      const res = await apiJSON<{ clients?: HeadscaleClient[]; headscaleUrl?: string }>(
        '/api/v1/me/headscale/clients',
      );
      setClients(res?.clients || []);
      setHeadscaleUrl(res?.headscaleUrl || '');
    } catch {
      setClients([]);
    }
  }, []);

  React.useEffect(() => {
    if (open) {
      setJoinName('');
      void load();
    }
  }, [open, load]);

  const handleJoin = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!joinAuthId || !joinName.trim()) return;
    setSubmitting(true);
    try {
      await apiJSON('/api/v1/me/headscale/clients', {
        method: 'POST',
        json: { action: 'apply', name: joinName.trim(), authId: joinAuthId },
      });
      toast.success('已提交入网申请，等待管理员审批');
      await load();
      await refreshMeshClients();
      onClose();
    } catch (err) {
      toast.error(getErrorMessage(err, '提交入网申请失败'));
    } finally {
      setSubmitting(false);
    }
  };

  const handleCancel = async (c: HeadscaleClient) => {
    const ok = await confirm({
      title: '取消入网申请',
      message: `确定取消客户端「${c.name || c.id}」的入网申请？`,
      confirmLabel: '确认取消',
      danger: true,
    });
    if (!ok) return;
    try {
      await apiJSON('/api/v1/me/headscale/clients', {
        method: 'POST',
        json: { action: 'cancel', id: c.id },
      });
      toast.success('已取消申请');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '取消失败'));
    }
  };

  const setupCommand =
    platform === 'Windows'
      ? `tailscale login --login-server ${headscaleUrl}`
      : platform === 'Linux'
        ? `sudo tailscale up --accept-routes --login-server ${headscaleUrl}`
        : headscaleUrl;

  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="lg"
      title={
        <span className="flex items-center gap-2">
          <Laptop className="h-5 w-5 text-blue-500" />
          <span>{joinAuthId ? '申请加入组网' : '我的组网客户端'}</span>
        </span>
      }
      footer={
        joinAuthId ? (
          <>
            <Button variant="secondary" disabled={submitting} onClick={onClose}>
              取消
            </Button>
            <Button variant="primary" loading={submitting} type="submit" form="joinMeshForm">
              提交入网申请
            </Button>
          </>
        ) : (
          <Button variant="secondary" onClick={onClose}>
            关闭
          </Button>
        )
      }
    >
      {joinAuthId ? (
        <form id="joinMeshForm" onSubmit={handleJoin} className="space-y-4">
          <p className="text-xs leading-relaxed text-[var(--text-secondary)]">
            请为当前设备设置一个易于识别的名称，提交后由平台管理员在“平台设置 → 组网管理 → 客户端管理”中审批。
          </p>
          <Field label="客户端名称" required>
            <Input
              value={joinName}
              onChange={(e) => setJoinName(e.target.value)}
              maxLength={100}
              placeholder="如：我的工作笔记本"
              required
              autoFocus
            />
          </Field>
        </form>
      ) : (
        <div className="space-y-5">
          {headscaleUrl && (
            <div className="space-y-2.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 p-4">
              <div className="text-xs font-semibold text-[var(--text-primary)]">接入命令与服务器地址</div>
              <div className="flex flex-wrap gap-1">
                {PLATFORMS.map((p) => (
                  <button
                    key={p}
                    type="button"
                    onClick={() => setPlatform(p)}
                    className={cn(
                      'rounded-md px-2.5 py-1 text-[11px] font-medium cursor-pointer transition-colors',
                      platform === p
                        ? 'bg-blue-600 text-white'
                        : 'bg-[var(--bg-surface)] text-[var(--text-secondary)] border border-[var(--border-subtle)]',
                    )}
                  >
                    {p}
                  </button>
                ))}
              </div>
              <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2">
                <code className="tabular-mono text-xs text-[var(--text-primary)] break-all">{setupCommand}</code>
                <CopyButton value={setupCommand} label="命令" size="xs" showText />
              </div>
            </div>
          )}

          <div className="space-y-2">
            <div className="text-xs font-semibold text-[var(--text-primary)]">我的申请与设备</div>
            {clients.length === 0 ? (
              <div className="rounded-xl border border-[var(--border-subtle)] py-8 text-center text-xs text-[var(--text-muted)]">
                暂无已登记或申请中的客户端
              </div>
            ) : (
              <div className="rounded-xl border border-[var(--border-subtle)] overflow-hidden">
                {/* Mobile cards */}
                <div className="divide-y divide-[var(--border-subtle)] md:hidden">
                  {clients.map((c) => (
                    <div key={`m-${c.id || c.name}`} className="flex items-start justify-between gap-2.5 p-3.5 text-xs">
                      <div className="min-w-0 space-y-1">
                        <div className="font-medium text-[var(--text-primary)] break-words">{c.name || c.id || '—'}</div>
                        <div className="flex flex-wrap items-center gap-2">
                          <Badge tone={c.state === 'registered' ? 'success' : c.state === 'pending' ? 'warning' : 'neutral'}>
                            {CLIENT_STATE_LABELS[c.state] || c.state}
                          </Badge>
                          <span className="tabular-mono text-[11px] text-[var(--text-muted)]">
                            {formatDateTime(c.createdAt)}
                          </span>
                        </div>
                      </div>
                      {c.state === 'pending' && (
                        <Button size="xs" variant="danger-ghost" className="shrink-0" onClick={() => void handleCancel(c)}>
                          <Trash2 className="h-3 w-3" />
                          取消
                        </Button>
                      )}
                    </div>
                  ))}
                </div>

                {/* Desktop table */}
                <div className="hidden md:block overflow-x-auto">
                  <table className="w-full min-w-[460px] text-left text-xs">
                    <thead>
                      <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                        <th className="px-3.5 py-2.5 font-medium">客户端</th>
                        <th className="px-3.5 py-2.5 font-medium">状态</th>
                        <th className="px-3.5 py-2.5 font-medium">申请时间</th>
                        <th className="px-3.5 py-2.5 font-medium text-right whitespace-nowrap">操作</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--border-subtle)]">
                      {clients.map((c) => (
                        <tr key={c.id || c.name}>
                          <td className="px-3.5 py-2.5 font-medium">{c.name || c.id || '—'}</td>
                          <td className="px-3.5 py-2.5">
                            <Badge tone={c.state === 'registered' ? 'success' : c.state === 'pending' ? 'warning' : 'neutral'}>
                              {CLIENT_STATE_LABELS[c.state] || c.state}
                            </Badge>
                          </td>
                          <td className="px-3.5 py-2.5 tabular-mono text-[var(--text-muted)]">
                            {formatDateTime(c.createdAt)}
                          </td>
                          <td className="px-3.5 py-2.5 text-right whitespace-nowrap">
                            {c.state === 'pending' && (
                              <Button size="xs" variant="danger-ghost" onClick={() => void handleCancel(c)}>
                                <Trash2 className="h-3 w-3" />
                                取消申请
                              </Button>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </Dialog>
  );
}
