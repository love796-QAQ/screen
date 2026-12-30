import * as React from 'react';
import { Eye, EyeOff, Share2, Trash2 } from 'lucide-react';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { formatDateTime } from '@/lib/time';
import { copyToClipboard } from '@/lib/copy';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import type { DeviceShareCreateResponse, DeviceShareItem } from '@/types/api';
import { Dialog } from '@/components/ui/Dialog';
import { Button } from '@/components/ui/Button';
import { Badge } from '@/components/ui/Primitives';
import { CopyButton } from '@/components/ui/CopyButton';
import { Checkbox, Field, Input, Select } from '@/components/ui/FormControls';

const SSH_USER_RE = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$/;

export function DeviceShareDialog({
  open,
  gateway,
  offline = false,
  client,
  subnet = '',
  onClose,
}: {
  open: boolean;
  gateway?: string;
  offline?: boolean;
  client?: string;
  subnet?: string;
  onClose: () => void;
}) {
  const toast = useToast();
  const confirm = useConfirm();

  const isClientMode = Boolean(client);
  const [webAllowed, setWebAllowed] = React.useState(true);
  const [sshAllowed, setSshAllowed] = React.useState(true);
  const [items, setItems] = React.useState<DeviceShareItem[]>([]);

  const [kind, setKind] = React.useState<'gateway' | 'lan'>(isClientMode ? 'lan' : 'gateway');
  const [targetIp, setTargetIp] = React.useState('');
  const [enableWeb, setEnableWeb] = React.useState(true);
  const [scheme, setScheme] = React.useState<'http' | 'https'>('http');
  const [webPort, setWebPort] = React.useState('80');
  const [enableSsh, setEnableSsh] = React.useState(false);
  const [sshPort, setSshPort] = React.useState('22');
  const [sshUser, setSshUser] = React.useState('');
  const [minutes, setMinutes] = React.useState('60');
  const [note, setNote] = React.useState('');
  const [saving, setSaving] = React.useState(false);

  const [created, setCreated] = React.useState<{
    info: DeviceShareCreateResponse;
    sshPort: number;
    sshUser: string;
  } | null>(null);
  const [showPwd, setShowPwd] = React.useState(false);

  const load = React.useCallback(async () => {
    const query = isClientMode
      ? `client=${encodeURIComponent(client!)}`
      : `gateway=${encodeURIComponent(gateway || '')}`;
    try {
      const res = await apiJSON<{ web?: boolean; ssh?: boolean; items?: DeviceShareItem[] }>(
        `/api/v1/device-shares?${query}`,
      );
      setWebAllowed(res?.web !== false);
      setSshAllowed(res?.ssh !== false);
      setItems(res?.items || []);
    } catch {
      setItems([]);
    }
  }, [isClientMode, client, gateway]);

  React.useEffect(() => {
    if (!open) return;
    setCreated(null);
    setShowPwd(false);
    setKind(isClientMode ? 'lan' : 'gateway');
    if (isClientMode && subnet.endsWith('/32')) {
      setTargetIp(subnet.slice(0, -3));
    } else {
      setTargetIp('');
    }
    setEnableWeb(true);
    setScheme('http');
    setWebPort('80');
    setEnableSsh(false);
    setSshPort('22');
    setSshUser('');
    setMinutes('60');
    setNote('');
    void load();
  }, [open, isClientMode, subnet, load]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!enableWeb && !enableSsh) return;
    if (enableSsh && sshUser.trim() && !SSH_USER_RE.test(sshUser.trim())) {
      toast.warning('SSH 用户名格式不合法');
      return;
    }
    if (minutes === '0') {
      const ok = await confirm({
        title: '创建长期分享',
        message: '长期分享不会自动过期，请务必妥善保管分享信息并及时撤销不再使用的链接。',
        confirmLabel: '确认创建',
      });
      if (!ok) return;
    }
    setSaving(true);
    try {
      const isGwLocal = !isClientMode && kind === 'gateway';
      const body: Record<string, unknown> = {
        Gateway: gateway || '',
        Target: isGwLocal ? 'gateway' : targetIp.trim(),
        WebPort: enableWeb ? (isGwLocal ? 80 : Number(webPort) || 80) : 0,
        WebTLS: enableWeb && !isGwLocal && scheme === 'https',
        SSHPort: enableSsh ? (isGwLocal ? 22 : Number(sshPort) || 22) : 0,
        Minutes: Number(minutes),
        Note: note.trim(),
      };
      if (isClientMode) {
        body.Client = client;
        if (subnet) body.Subnet = subnet;
      }
      // Note: PascalCase payload preserved for Go backend contract
      const info = await apiJSON<DeviceShareCreateResponse>('/api/v1/device-shares', {
        method: 'POST',
        json: body,
      });
      setCreated({
        info,
        sshPort: Number(body.SSHPort) || 22,
        sshUser: sshUser.trim(),
      });
      toast.success('分享已创建（凭据仅显示一次）');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '创建设备分享失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleRevoke = async (item: DeviceShareItem) => {
    const id = item.id || item.ID || '';
    const ok = await confirm({
      title: '撤销分享',
      message: '撤销后访问链接和 SSH 跳板立即失效，确定继续？',
      confirmLabel: '确认撤销',
      danger: true,
    });
    if (!ok) return;
    try {
      await apiJSON(`/api/v1/device-shares?id=${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success('已撤销');
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '撤销失败'));
    }
  };

  const sshCommand = created?.info.jump
    ? `ssh -J ${created.info.id}@${created.info.jump} -o HostKeyAlias=share-${created.info.id} -p ${created.sshPort} ${created.sshUser || 'user'}@${created.info.target}`
    : '';

  const copySummary = async () => {
    if (!created) return;
    const lines = [
      `分享 ID: ${created.info.id}`,
      `有效期: ${created.info.expires ? formatDateTime(created.info.expires) : '长期'}`,
      created.info.url ? `Web 地址: ${created.info.url}` : '',
      sshCommand ? `SSH 命令: ${sshCommand}` : '',
      created.info.password ? `跳板密码: ${created.info.password}` : '',
      created.info.fingerprint ? `跳板指纹: ${created.info.fingerprint}` : '',
    ].filter(Boolean);
    const ok = await copyToClipboard(lines.join('\n'));
    if (ok) toast.success('已复制完整分享信息');
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="lg"
      title={
        <span className="flex items-center gap-2">
          <Share2 className="h-5 w-5 text-blue-500" />
          <span>设备分享</span>
        </span>
      }
      footer={
        created ? (
          <>
            <Button variant="secondary" onClick={() => setCreated(null)}>
              继续创建
            </Button>
            <Button variant="primary" onClick={() => void copySummary()}>
              复制分享信息
            </Button>
          </>
        ) : (
          <>
            <Button variant="secondary" onClick={onClose}>
              关闭
            </Button>
            <Button
              variant="primary"
              loading={saving}
              disabled={offline || !(enableWeb || enableSsh)}
              type="submit"
              form="createShareForm"
            >
              生成分享
            </Button>
          </>
        )
      }
    >
      {created ? (
        <div className="space-y-4 text-xs">
          <div className="rounded-xl border border-emerald-200 bg-emerald-50/70 p-3.5 text-emerald-900 dark:border-emerald-500/30 dark:bg-emerald-950/30 dark:text-emerald-200">
            分享已创建成功，以下敏感凭据<strong>仅在本次显示</strong>，关闭后无法再次查看密码。
          </div>

          {created.info.url && (
            <div className="space-y-1">
              <div className="font-medium text-[var(--text-secondary)]">Web 分享链接</div>
              <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3 py-2">
                <a
                  href={created.info.url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="tabular-mono text-blue-600 underline break-all dark:text-blue-400"
                >
                  {created.info.url}
                </a>
                <CopyButton value={created.info.url} label="链接" size="xs" />
              </div>
            </div>
          )}

          {sshCommand && (
            <div className="space-y-3">
              <div className="space-y-1">
                <div className="font-medium text-[var(--text-secondary)]">SSH 跳板命令</div>
                <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3 py-2">
                  <code className="tabular-mono break-all">{sshCommand}</code>
                  <CopyButton value={sshCommand} label="命令" size="xs" />
                </div>
              </div>
              {created.info.password && (
                <div className="space-y-1">
                  <div className="font-medium text-[var(--text-secondary)]">跳板密码</div>
                  <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3 py-2">
                    <code className="tabular-mono">{showPwd ? created.info.password : '••••••••••••'}</code>
                    <div className="flex items-center gap-1">
                      <button
                        type="button"
                        onClick={() => setShowPwd((v) => !v)}
                        className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] cursor-pointer"
                        aria-label={showPwd ? '隐藏密码' : '显示密码'}
                      >
                        {showPwd ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                      </button>
                      <CopyButton value={created.info.password} label="密码" size="xs" />
                    </div>
                  </div>
                </div>
              )}
              <details className="rounded-lg border border-[var(--border-subtle)] p-3">
                <summary className="cursor-pointer font-medium text-[var(--text-secondary)]">手动配置参数</summary>
                <div className="mt-2 space-y-1 tabular-mono text-[11px] text-[var(--text-muted)]">
                  <div>跳板机：{created.info.jump}</div>
                  <div>跳板账号：{created.info.id}</div>
                  <div>目标设备：{created.info.target}:{created.sshPort}</div>
                  {created.sshUser && <div>设备用户名：{created.sshUser}</div>}
                  {created.info.fingerprint && <div className="break-all">跳板指纹：{created.info.fingerprint}</div>}
                </div>
              </details>
            </div>
          )}
        </div>
      ) : (
        <div className="space-y-5">
          {offline && (
            <div className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-950/30 dark:text-amber-200">
              当前网关离线，暂不能创建新分享，仍可查看或撤销历史分享。
            </div>
          )}

          <form id="createShareForm" onSubmit={handleSubmit} className="space-y-4">
            {!isClientMode && (
              <Field label="分享目标">
                <Select value={kind} onChange={(e) => setKind(e.target.value as 'gateway' | 'lan')}>
                  <option value="gateway">网关本机（Web 只读）</option>
                  <option value="lan">内网设备</option>
                </Select>
              </Field>
            )}

            {((!isClientMode && kind === 'lan') || (isClientMode && Boolean(subnet))) && (
              <Field label="目标设备 IP" required>
                <Input
                  value={targetIp}
                  readOnly={isClientMode && subnet.endsWith('/32')}
                  onChange={(e) => setTargetIp(e.target.value)}
                  className="tabular-mono"
                  placeholder="192.168.1.110"
                  required
                />
              </Field>
            )}

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="rounded-xl border border-[var(--border-subtle)] p-3 space-y-2.5">
                <Checkbox
                  checked={enableWeb}
                  disabled={!webAllowed}
                  onChange={setEnableWeb}
                  label="分享 Web 服务"
                />
                {enableWeb && kind === 'lan' && (
                  <div className="grid grid-cols-2 gap-2 pl-6">
                    <Select
                      value={scheme}
                      onChange={(e) => {
                        const s = e.target.value as 'http' | 'https';
                        setScheme(s);
                        setWebPort(s === 'https' ? '443' : '80');
                      }}
                      className="h-8 text-xs py-0"
                    >
                      <option value="http">HTTP</option>
                      <option value="https">HTTPS</option>
                    </Select>
                    <Input
                      type="number"
                      min={1}
                      max={65535}
                      value={webPort}
                      onChange={(e) => setWebPort(e.target.value)}
                      className="h-8 text-xs tabular-mono"
                    />
                  </div>
                )}
              </div>

              <div className="rounded-xl border border-[var(--border-subtle)] p-3 space-y-2.5">
                <Checkbox
                  checked={enableSsh}
                  disabled={!sshAllowed}
                  onChange={setEnableSsh}
                  label="分享 SSH 跳板"
                />
                {enableSsh && (
                  <div className="space-y-2 pl-6">
                    <Input
                      type="number"
                      min={1}
                      max={65535}
                      disabled={!isClientMode && kind === 'gateway'}
                      value={sshPort}
                      onChange={(e) => setSshPort(e.target.value)}
                      className="h-8 text-xs tabular-mono"
                      placeholder="SSH 端口"
                    />
                    <Input
                      value={sshUser}
                      maxLength={64}
                      onChange={(e) => setSshUser(e.target.value)}
                      className="h-8 text-xs tabular-mono"
                      placeholder="目标用户名（可选）"
                    />
                  </div>
                )}
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <Field label="有效期">
                <Select value={minutes} onChange={(e) => setMinutes(e.target.value)}>
                  <option value="15">15 分钟</option>
                  <option value="60">1 小时</option>
                  <option value="1440">1 天</option>
                  <option value="10080">7 天</option>
                  <option value="0">{isClientMode ? '长期' : '长期（网关或固定设备）'}</option>
                </Select>
              </Field>
              <Field label="备注（可选）">
                <Input value={note} maxLength={200} onChange={(e) => setNote(e.target.value)} placeholder="如：厂家排查问题" />
              </Field>
            </div>
          </form>

          {items.length > 0 && (
            <div className="space-y-2 border-t border-[var(--border-subtle)] pt-4">
              <div className="text-xs font-semibold text-[var(--text-secondary)]">当前有效分享 ({items.length})</div>
              <div className="divide-y divide-[var(--border-subtle)] rounded-xl border border-[var(--border-subtle)] text-xs">
                {items.map((s) => {
                  const id = s.id || s.ID || '';
                  const exp = s.expires || s.Expires;
                  return (
                    <div key={id} className="flex items-center justify-between gap-2 px-3 py-2">
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="tabular-mono font-medium">
                            {s.target || s.Target || '本机'}
                          </span>
                          {(s.webPort || s.WebPort) ? <Badge tone="info">Web</Badge> : null}
                          {(s.sshPort || s.SSHPort) ? <Badge tone="purple">SSH</Badge> : null}
                        </div>
                        <div className="text-[11px] text-[var(--text-muted)]">
                          有效期：{exp ? formatDateTime(exp) : '长期'}
                        </div>
                      </div>
                      <Button size="xs" variant="danger-ghost" onClick={() => void handleRevoke(s)}>
                        <Trash2 className="h-3 w-3" />
                        撤销
                      </Button>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      )}
    </Dialog>
  );
}
