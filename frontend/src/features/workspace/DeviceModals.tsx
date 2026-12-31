import * as React from 'react';
import { Activity, AlertCircle, CheckCircle2, Globe, KeyRound, Network, ShieldCheck, Terminal, Wifi, XCircle } from 'lucide-react';
import { apiJSON, getErrorMessage, unwrapList } from '@/lib/api';
import { DISCOVERY_EVENT_LABELS } from '@/lib/labels';
import { formatMeshWebURL, resolveMeshDestination } from '@/lib/mesh';
import { launchWebSession, navigateRemotePage, preopenRemoteWindow } from '@/lib/remote-window';
import { formatDateTime } from '@/lib/time';
import type { Device, Gateway, GatewayTerminalInfo, HeadscaleClient, HeadscaleNode, SSHIdentity, SSHSettings } from '@/types/api';
import { Dialog } from '@/components/ui/Dialog';
import { Button } from '@/components/ui/Button';
import { Badge } from '@/components/ui/Primitives';
import { Checkbox, Field, Input, Select, Textarea } from '@/components/ui/FormControls';
import { CopyButton } from '@/components/ui/CopyButton';
import { useToast } from '@/context/ToastContext';
import { useHostTrustController } from '@/components/ui/HostTrustDialog';
import { cn } from '@/lib/cn';

const DEFAULT_SCAN_PORTS = '80,443,22,8080,8443,8000,8888,554,3389';

/* -------------------- 1. Scan Dialog -------------------- */
export function ScanDialog({
  open,
  gateway,
  onClose,
  onStarted,
}: {
  open: boolean;
  gateway: Gateway | null;
  onClose: () => void;
  onStarted: () => void;
}) {
  const toast = useToast();
  const [portsInput, setPortsInput] = React.useState(DEFAULT_SCAN_PORTS);
  const [error, setError] = React.useState('');
  const [submitting, setSubmitting] = React.useState(false);

  React.useEffect(() => {
    if (open) {
      setPortsInput(DEFAULT_SCAN_PORTS);
      setError('');
    }
  }, [open]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!gateway) return;
    const raw = portsInput
      .split(/[,\s，]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    const ports: number[] = [];
    for (const token of raw) {
      if (!/^\d+$/.test(token)) {
        setError(`无效端口：${token}`);
        return;
      }
      const n = Number(token);
      if (n < 1 || n > 65535) {
        setError(`端口超出范围 (1-65535)：${n}`);
        return;
      }
      if (!ports.includes(n)) ports.push(n);
    }
    if (ports.length < 1 || ports.length > 32) {
      setError('请填写 1 至 32 个有效端口号');
      return;
    }
    setSubmitting(true);
    setError('');
    try {
      await apiJSON(`/api/v1/scans?gatewayId=${encodeURIComponent(gateway.gatewayId)}`, {
        method: 'POST',
        json: { ports },
      });
      toast.success('已提交局域网扫描任务');
      onStarted();
      onClose();
    } catch (err) {
      setError(getErrorMessage(err, '启动扫描失败'));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      dismissible={!submitting}
      size="sm"
      title="局域网设备扫描"
      description={gateway ? `目标网关：${gateway.name || gateway.gatewayId}` : undefined}
      footer={
        <>
          <Button variant="secondary" disabled={submitting} onClick={onClose}>
            取消
          </Button>
          <Button variant="primary" loading={submitting} type="submit" form="scanForm">
            开始扫描
          </Button>
        </>
      }
    >
      <form id="scanForm" onSubmit={handleSubmit} className="space-y-3">
        {error && (
          <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300">
            {error}
          </div>
        )}
        <Field label="扫描端口（1–32 个，逗号分隔）" required hint="默认覆盖常用 Web、SSH、RTSP 与远程桌面端口。">
          <Input
            value={portsInput}
            onChange={(e) => setPortsInput(e.target.value)}
            className="tabular-mono"
            placeholder={DEFAULT_SCAN_PORTS}
          />
        </Field>
      </form>
    </Dialog>
  );
}

/* -------------------- 2. Device Detail Dialog -------------------- */
export function DeviceDetailDialog({
  open,
  deviceId,
  onClose,
}: {
  open: boolean;
  deviceId: string | null;
  onClose: () => void;
}) {
  const [device, setDevice] = React.useState<Device | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState('');

  React.useEffect(() => {
    if (!open || !deviceId) return;
    let active = true;
    setLoading(true);
    setError('');
    setDevice(null);
    apiJSON<Device>(`/api/v1/devices/${encodeURIComponent(deviceId)}`)
      .then((res) => {
        if (active) setDevice(res);
      })
      .catch((err) => {
        if (active) setError(getErrorMessage(err, '读取设备详情失败'));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [open, deviceId]);

  const rows: Array<{ label: string; value?: string | number | null; mono?: boolean }> = device
    ? [
        { label: '设备名称', value: device.name },
        { label: '设备类型', value: device.type },
        { label: '在线状态', value: device.status === 'offline' ? '离线' : device.status === 'online' ? '在线' : device.status },
        { label: '所属网关', value: device.gatewayId, mono: true },
        { label: 'IP 地址', value: device.currentIp, mono: true },
        { label: 'MAC 地址', value: device.mac, mono: true },
        { label: 'Web 服务', value: device.webPort ? `${(device.webProtocol || 'http').toUpperCase()}:${device.webPort}` : undefined, mono: true },
        { label: 'SSH 端口', value: device.sshPort ? String(device.sshPort) : undefined, mono: true },
        { label: 'HTTP 标题', value: device.httpTitle },
        { label: 'HTTP Server', value: device.httpServer, mono: true },
        { label: '重定向位置', value: device.redirectLocation, mono: true },
        { label: 'SSH Banner', value: device.sshBanner, mono: true },
        { label: 'HTTPS 证书主题', value: device.httpsCertSubject, mono: true },
        { label: '最近发现时间', value: device.lastSeenAt ? formatDateTime(device.lastSeenAt) : undefined, mono: true },
      ].filter((r) => r.value !== undefined && r.value !== null && String(r.value).trim() !== '' && String(r.value).trim() !== '-')
    : [];

  return (
    <Dialog open={open} onClose={onClose} size="md" title={device?.name || '设备详情'}>
      {loading ? (
        <div className="py-10 text-center text-xs text-[var(--text-muted)]">正在读取设备信息…</div>
      ) : error ? (
        <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300">
          {error}
        </div>
      ) : device ? (
        <div className="space-y-4">
          <div className="divide-y divide-[var(--border-subtle)] rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/40">
            {rows.map((r) => (
              <div key={r.label} className="flex items-start justify-between gap-4 px-3.5 py-2.5 text-xs">
                <span className="shrink-0 text-[var(--text-muted)]">{r.label}</span>
                <span className={cn('min-w-0 text-right text-[var(--text-primary)] break-all', r.mono && 'tabular-mono')}>
                  {r.value}
                </span>
              </div>
            ))}
          </div>

          {device.discoveredServices && device.discoveredServices.length > 0 && (
            <div className="space-y-2">
              <h4 className="text-xs font-semibold text-[var(--text-secondary)]">已发现服务</h4>
              <div className="flex flex-wrap gap-1.5">
                {device.discoveredServices.map((s, i) => (
                  <Badge key={i} tone={s.status === 'offline' ? 'neutral' : 'info'} className="tabular-mono">
                    {(s.protocol || s.kind || 'tcp').toUpperCase()}:{s.port}
                  </Badge>
                ))}
              </div>
            </div>
          )}

          {device.discoveryEvents && device.discoveryEvents.length > 0 && (
            <div className="space-y-2">
              <h4 className="text-xs font-semibold text-[var(--text-secondary)]">变更记录</h4>
              <div className="divide-y divide-[var(--border-subtle)] rounded-xl border border-[var(--border-subtle)] text-xs">
                {device.discoveryEvents.slice(0, 12).map((ev, i) => (
                  <div key={i} className="flex items-center justify-between gap-3 px-3 py-2">
                    <div className="min-w-0">
                      <span className="font-medium text-[var(--text-primary)]">
                        {DISCOVERY_EVENT_LABELS[ev.type] || ev.type}
                      </span>
                      {(ev.oldValue || ev.newValue) && (
                        <span className="ml-2 tabular-mono text-[11px] text-[var(--text-muted)] break-all">
                          {ev.oldValue ? `${ev.oldValue} → ` : ''}
                          {ev.newValue || ''}
                        </span>
                      )}
                    </div>
                    <span className="tabular-mono shrink-0 text-[11px] text-[var(--text-muted)]">
                      {formatDateTime(ev.occurredAt)}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      ) : null}
    </Dialog>
  );
}

/* -------------------- 3. Add Fixed Device Dialog -------------------- */
export function AddFixedDeviceDialog({
  open,
  gateway,
  onClose,
  onSaved,
}: {
  open: boolean;
  gateway: Gateway | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const toast = useToast();
  const [name, setName] = React.useState('');
  const [ip, setIp] = React.useState('');
  const [webEnabled, setWebEnabled] = React.useState(true);
  const [webProtocol, setWebProtocol] = React.useState<'http' | 'https'>('http');
  const [webPort, setWebPort] = React.useState('80');
  const [sshEnabled, setSshEnabled] = React.useState(false);
  const [sshPort, setSshPort] = React.useState('22');
  const [sshUsername, setSshUsername] = React.useState('root');
  const [sshAuthType, setSshAuthType] = React.useState<'password' | 'private_key'>('password');
  const [sshPassword, setSshPassword] = React.useState('');
  const [sshPrivateKey, setSshPrivateKey] = React.useState('');
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState('');

  React.useEffect(() => {
    if (open) {
      setName('');
      setIp('');
      setWebEnabled(true);
      setWebProtocol('http');
      setWebPort('80');
      setSshEnabled(false);
      setSshPort('22');
      setSshUsername('root');
      setSshAuthType('password');
      setError('');
    }
    // Always clear secrets on open & close
    setSshPassword('');
    setSshPrivateKey('');
  }, [open]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!gateway) return;
    if (!name.trim() || !ip.trim()) {
      setError('请填写设备名称与 IP 地址');
      return;
    }
    if (sshEnabled) {
      const hasCredential =
        sshAuthType === 'password' ? Boolean(sshPassword) : Boolean(sshPrivateKey.trim());
      if (!sshUsername.trim() || !hasCredential) {
        setError('启用 SSH 时请填写用户名以及密码或私钥');
        return;
      }
    }
    setSaving(true);
    setError('');
    try {
      const payload: Record<string, unknown> = {
        gatewayId: gateway.gatewayId,
        name: name.trim(),
        ip: ip.trim(),
        webEnabled,
        sshEnabled,
      };
      if (webEnabled) {
        payload.webProtocol = webProtocol;
        payload.webPort = Number(webPort) || (webProtocol === 'https' ? 443 : 80);
      }
      if (sshEnabled) {
        payload.sshPort = Number(sshPort) || 22;
        if (sshUsername.trim()) payload.sshUsername = sshUsername.trim();
        payload.sshAuthType = sshAuthType;
        if (sshAuthType === 'password' && sshPassword) payload.sshPassword = sshPassword;
        if (sshAuthType === 'private_key' && sshPrivateKey) payload.sshPrivateKey = sshPrivateKey;
      }
      await apiJSON('/api/v1/devices', { method: 'POST', json: payload });
      toast.success('已添加固定设备');
      onSaved();
      onClose();
    } catch (err) {
      setError(getErrorMessage(err, '添加固定设备失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      dismissible={!saving}
      size="md"
      title="添加固定设备"
      description={gateway ? `所属网关：${gateway.name || gateway.gatewayId}` : undefined}
      footer={
        <>
          <Button variant="secondary" disabled={saving} onClick={onClose}>
            取消
          </Button>
          <Button variant="primary" loading={saving} type="submit" form="addFixedForm">
            保存设备
          </Button>
        </>
      }
    >
      <form id="addFixedForm" onSubmit={handleSubmit} className="space-y-4">
        {error && (
          <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300">
            {error}
          </div>
        )}
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="设备名称" required>
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="如：北区一层信息屏" required />
          </Field>
          <Field label="IP 地址" required>
            <Input value={ip} onChange={(e) => setIp(e.target.value)} placeholder="192.168.1.110" className="tabular-mono" required />
          </Field>
        </div>

        <div className="rounded-xl border border-[var(--border-subtle)] p-3.5 space-y-3">
          <Checkbox checked={webEnabled} onChange={setWebEnabled} label="启用 Web 访问" />
          {webEnabled && (
            <div className="grid grid-cols-2 gap-3 pl-6">
              <Field label="协议">
                <Select
                  value={webProtocol}
                  onChange={(e) => {
                    const p = e.target.value as 'http' | 'https';
                    setWebProtocol(p);
                    if (webPort === '80' || webPort === '443') setWebPort(p === 'https' ? '443' : '80');
                  }}
                >
                  <option value="http">HTTP</option>
                  <option value="https">HTTPS</option>
                </Select>
              </Field>
              <Field label="端口">
                <Input type="number" min={1} max={65535} value={webPort} onChange={(e) => setWebPort(e.target.value)} className="tabular-mono" />
              </Field>
            </div>
          )}
        </div>

        <div className="rounded-xl border border-[var(--border-subtle)] p-3.5 space-y-3">
          <Checkbox checked={sshEnabled} onChange={setSshEnabled} label="启用 SSH 与文件管理" />
          {sshEnabled && (
            <div className="space-y-3 pl-6">
              <div className="grid grid-cols-2 gap-3">
                <Field label="SSH 端口">
                  <Input type="number" min={1} max={65535} value={sshPort} onChange={(e) => setSshPort(e.target.value)} className="tabular-mono" />
                </Field>
                <Field label="用户名">
                  <Input value={sshUsername} onChange={(e) => setSshUsername(e.target.value)} className="tabular-mono" />
                </Field>
              </div>
              <Field label="认证方式">
                <Select value={sshAuthType} onChange={(e) => setSshAuthType(e.target.value as 'password' | 'private_key')}>
                  <option value="password">密码</option>
                  <option value="private_key">SSH 私钥</option>
                </Select>
              </Field>
              {sshAuthType === 'password' ? (
                <Field label="密码">
                  <Input type="password" autoComplete="new-password" value={sshPassword} onChange={(e) => setSshPassword(e.target.value)} />
                </Field>
              ) : (
                <Field label="私钥内容">
                  <Textarea value={sshPrivateKey} onChange={(e) => setSshPrivateKey(e.target.value)} className="tabular-mono text-xs" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" />
                </Field>
              )}
            </div>
          )}
        </div>
      </form>
    </Dialog>
  );
}

/* -------------------- 4. Fix / Rename Device Dialog -------------------- */
export function DeviceNameDialog({
  open,
  mode,
  device,
  onClose,
  onSaved,
}: {
  open: boolean;
  mode: 'fix' | 'rename';
  device: Device | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const toast = useToast();
  const [name, setName] = React.useState('');
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState('');

  React.useEffect(() => {
    if (open && device) {
      if (mode === 'fix') {
        setName(device.name || (device.webPort && device.httpTitle ? device.httpTitle : device.currentIp || ''));
      } else {
        setName(device.name || '');
      }
      setError('');
    }
  }, [open, mode, device]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!device || !name.trim()) {
      setError('请输入设备名称');
      return;
    }
    setSaving(true);
    setError('');
    try {
      if (mode === 'fix') {
        await apiJSON(`/api/v1/devices/${encodeURIComponent(device.id)}/fix`, {
          method: 'POST',
          json: { name: name.trim() },
        });
        toast.success('已加入固定设备');
      } else {
        await apiJSON(`/api/v1/devices/${encodeURIComponent(device.id)}/name`, {
          method: 'PUT',
          json: { name: name.trim() },
        });
        toast.success('设备名称已更新');
      }
      onSaved();
      onClose();
    } catch (err) {
      setError(getErrorMessage(err, '保存失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      dismissible={!saving}
      size="sm"
      title={mode === 'fix' ? '加入固定设备' : '编辑设备名称'}
      description={device?.currentIp ? `目标地址：${device.currentIp}` : undefined}
      footer={
        <>
          <Button variant="secondary" disabled={saving} onClick={onClose}>
            取消
          </Button>
          <Button variant="primary" loading={saving} type="submit" form="deviceNameForm">
            {mode === 'fix' ? '确认固定' : '保存'}
          </Button>
        </>
      }
    >
      <form id="deviceNameForm" onSubmit={handleSubmit} className="space-y-3">
        {error && (
          <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300">
            {error}
          </div>
        )}
        <Field label="设备名称" required>
          <Input value={name} onChange={(e) => setName(e.target.value)} required autoFocus />
        </Field>
      </form>
    </Dialog>
  );
}

/* -------------------- 5. Service & SSH Settings Dialog (Device or Gateway) -------------------- */
export function ServiceSSHSettingsDialog({
  open,
  kind,
  targetId,
  targetName,
  device,
  organizationId,
  onClose,
  onSaved,
}: {
  open: boolean;
  kind: 'device' | 'gateway';
  targetId: string | null;
  targetName?: string;
  device?: Device | null;
  organizationId: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const toast = useToast();
  const hostTrust = useHostTrustController();
  const [loading, setLoading] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState('');

  const [identities, setIdentities] = React.useState<SSHIdentity[]>([]);
  const [trustState, setTrustState] = React.useState<{ state?: string; fingerprint?: string } | null>(null);

  const [webEnabled, setWebEnabled] = React.useState(true);
  const [webProtocol, setWebProtocol] = React.useState<'http' | 'https'>('http');
  const [webPort, setWebPort] = React.useState('80');

  const [sshEnabled, setSshEnabled] = React.useState(true);
  const [sshPort, setSshPort] = React.useState('22');
  const [mode, setMode] = React.useState<'identity' | 'direct'>('identity');
  const [identityId, setIdentityId] = React.useState('');
  const [username, setUsername] = React.useState('root');
  const [authType, setAuthType] = React.useState<'password' | 'private_key'>('password');
  const [password, setPassword] = React.useState('');
  const [privateKey, setPrivateKey] = React.useState('');

  const basePath =
    kind === 'gateway'
      ? `/api/v1/gateways/${encodeURIComponent(targetId || '')}`
      : `/api/v1/devices/${encodeURIComponent(targetId || '')}`;
  // Only the displayed device fields matter; using the object itself as an
  // effect dependency would reload and clear the form on every org refresh.
  const deviceKey = device
    ? [device.id, device.webEnabled, device.webProtocol, device.webPort, device.sshEnabled, device.sshPort].join('|')
    : '';

  React.useEffect(() => {
    if (!open || !targetId) {
      setPassword('');
      setPrivateKey('');
      return;
    }
    let active = true;
    setLoading(true);
    setError('');
    setPassword('');
    setPrivateKey('');
    setIdentityId('');
    setMode('identity');
    setUsername('root');
    setAuthType('password');
    setTrustState(null);
    setIdentities([]);
    if (kind === 'device' && device) {
      setWebEnabled(device.webEnabled !== false);
      setWebProtocol((device.webProtocol === 'https' ? 'https' : 'http'));
      setWebPort(String(device.webPort || (device.webProtocol === 'https' ? 443 : 80)));
      setSshEnabled(device.sshEnabled !== false);
      setSshPort(String(device.sshPort || 22));
    } else {
      setSshEnabled(true);
      setSshPort('22');
    }

    const idUrl = organizationId
      ? `/api/v1/ssh-identities?organizationId=${encodeURIComponent(organizationId)}`
      : '/api/v1/ssh-identities';

    Promise.allSettled([
      apiJSON<SSHSettings>(`${basePath}/ssh-settings`),
      apiJSON<SSHIdentity[] | { items?: SSHIdentity[] }>(idUrl),
      apiJSON<{ state?: string; fingerprint?: string }>(`${basePath}/ssh-host-trust`),
    ])
      .then(([sRes, iRes, tRes]) => {
        if (!active) return;
        if (iRes.status === 'fulfilled') setIdentities(unwrapList(iRes.value));
        if (tRes.status === 'fulfilled') setTrustState(tRes.value);
        if (sRes.status === 'fulfilled' && sRes.value) {
          const s = sRes.value;
          if (s.port) setSshPort(String(s.port));
          if (s.mode === 'direct') {
            setMode('direct');
          } else if (s.identity?.id) {
            setMode('identity');
            setIdentityId(s.identity.id);
          } else {
            setMode('identity');
          }
          if (s.username) setUsername(s.username);
        }
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, targetId, kind, deviceKey, organizationId, basePath]);

  const handleCheckHostTrust = async () => {
    if (!targetId) return;
    try {
      const res = await hostTrust.settings(`${basePath}/ssh-host-trust`, trustState?.fingerprint || '');
      if (res.ok && res.trust) {
        setTrustState({ state: 'trusted', fingerprint: res.trust.fingerprint || trustState?.fingerprint });
        toast.success('主机密钥已核对并信任');
      }
    } catch (err) {
      toast.error(getErrorMessage(err, '核对主机密钥失败'));
    }
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!targetId) return;
    setSaving(true);
    setError('');
    try {
      const sshCred: Record<string, unknown> =
        mode === 'identity'
          ? { identityId }
          : {
              username: username.trim(),
              authType,
              ...(authType === 'password' && password ? { password } : {}),
              ...(authType === 'private_key' && privateKey ? { privateKey } : {}),
            };
      if (kind === 'gateway') {
        await apiJSON(`${basePath}/ssh-settings`, {
          method: 'PUT',
          json: { port: 22, ...sshCred },
        });
      } else {
        await apiJSON(`${basePath}/service-settings`, {
          method: 'PUT',
          json: {
            web: {
              enabled: webEnabled,
              protocol: webProtocol,
              port: Number(webPort) || (webProtocol === 'https' ? 443 : 80),
            },
            ssh: {
              enabled: sshEnabled,
              port: Number(sshPort) || 22,
              ...sshCred,
            },
          },
        });
      }
      toast.success('设置已保存');
      onSaved();
      onClose();
    } catch (err) {
      setError(getErrorMessage(err, '保存设置失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <Dialog
        open={open}
        onClose={onClose}
        dismissible={!saving}
        size="md"
        title={kind === 'gateway' ? '网关 SSH 设置' : '设备服务与 SSH 设置'}
        description={targetName || targetId || undefined}
        footer={
          <>
            <Button variant="secondary" disabled={saving} onClick={onClose}>
              取消
            </Button>
            <Button variant="primary" loading={saving} disabled={loading} type="submit" form="sshSettingsForm">
              保存设置
            </Button>
          </>
        }
      >
        {loading ? (
          <div className="py-8 text-center text-xs text-[var(--text-muted)]">正在读取当前配置…</div>
        ) : (
          <form id="sshSettingsForm" onSubmit={handleSubmit} className="space-y-4">
            {error && (
              <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300">
                {error}
              </div>
            )}

            {kind === 'device' && (
              <div className="rounded-xl border border-[var(--border-subtle)] p-3.5 space-y-3">
                <Checkbox checked={webEnabled} onChange={setWebEnabled} label="启用 Web 访问" />
                {webEnabled && (
                  <div className="grid grid-cols-2 gap-3 pl-6">
                    <Field label="协议">
                      <Select value={webProtocol} onChange={(e) => setWebProtocol(e.target.value as 'http' | 'https')}>
                        <option value="http">HTTP</option>
                        <option value="https">HTTPS</option>
                      </Select>
                    </Field>
                    <Field label="端口">
                      <Input type="number" min={1} max={65535} value={webPort} onChange={(e) => setWebPort(e.target.value)} className="tabular-mono" />
                    </Field>
                  </div>
                )}
              </div>
            )}

            <div className="rounded-xl border border-[var(--border-subtle)] p-3.5 space-y-3">
              {kind === 'device' && (
                <Checkbox checked={sshEnabled} onChange={setSshEnabled} label="启用 SSH 与文件管理" />
              )}
              {(kind === 'gateway' || sshEnabled) && (
                <div className={cn('space-y-3', kind === 'device' && 'pl-6')}>
                  <div className="grid grid-cols-2 gap-3">
                    <Field label={kind === 'gateway' ? 'SSH 端口（网关固定 22）' : 'SSH 端口'}>
                      <Input
                        type="number"
                        min={1}
                        max={65535}
                        value={kind === 'gateway' ? '22' : sshPort}
                        onChange={(e) => setSshPort(e.target.value)}
                        disabled={kind === 'gateway'}
                        className="tabular-mono"
                      />
                    </Field>
                    <Field label="凭据来源">
                      <Select value={mode} onChange={(e) => setMode(e.target.value as 'identity' | 'direct')}>
                        <option value="identity">引用 SSH 身份库</option>
                        <option value="direct">单独填写凭据</option>
                      </Select>
                    </Field>
                  </div>

                  {mode === 'identity' ? (
                    <Field label="选择 SSH 身份" hint={identities.length === 0 ? '当前组织暂无 SSH 身份，请先前往“组织设置 → SSH 身份库”新建。' : undefined}>
                      <Select value={identityId} onChange={(e) => setIdentityId(e.target.value)}>
                        <option value="">请选择…</option>
                        {identities.map((id) => (
                          <option key={id.id} value={id.id}>
                            {id.name} ({id.username} · {id.authType === 'private_key' ? '私钥' : '密码'})
                          </option>
                        ))}
                      </Select>
                    </Field>
                  ) : (
                    <div className="space-y-3">
                      <div className="grid grid-cols-2 gap-3">
                        <Field label="用户名">
                          <Input value={username} onChange={(e) => setUsername(e.target.value)} className="tabular-mono" />
                        </Field>
                        <Field label="认证方式">
                          <Select value={authType} onChange={(e) => setAuthType(e.target.value as 'password' | 'private_key')}>
                            <option value="password">密码</option>
                            <option value="private_key">SSH 私钥</option>
                          </Select>
                        </Field>
                      </div>
                      {authType === 'password' ? (
                        <Field label="密码（留空保持原有凭据）">
                          <Input type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
                        </Field>
                      ) : (
                        <Field label="私钥（留空保持原有凭据）">
                          <Textarea value={privateKey} onChange={(e) => setPrivateKey(e.target.value)} className="tabular-mono text-xs" />
                        </Field>
                      )}
                    </div>
                  )}

                  {/* Host Trust summary */}
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[var(--bg-surface-subtle)]/70 px-3 py-2 text-xs">
                    <div className="min-w-0 flex items-center gap-2">
                      <ShieldCheck className={cn('h-4 w-4 shrink-0', trustState?.state === 'trusted' ? 'text-emerald-500' : 'text-[var(--text-muted)]')} />
                      <div className="min-w-0">
                        <span className="font-medium text-[var(--text-primary)]">
                          主机密钥：{trustState?.state === 'trusted' ? '已信任' : '未记录 / 待核对'}
                        </span>
                        {trustState?.fingerprint && (
                          <div className="truncate tabular-mono text-[10px] text-[var(--text-muted)]">
                            {trustState.fingerprint}
                          </div>
                        )}
                      </div>
                    </div>
                    <Button size="xs" variant="secondary" onClick={() => void handleCheckHostTrust()}>
                      核对/更新主机密钥
                    </Button>
                  </div>
                </div>
              )}
            </div>
          </form>
        )}
      </Dialog>
      {hostTrust.dialog}
    </>
  );
}

/* -------------------- 6. Temporary Access Dialog -------------------- */
export function TemporaryAccessDialog({
  open,
  gateway,
  organizationId,
  meshClients,
  gateways,
  onClose,
}: {
  open: boolean;
  gateway: Gateway | null;
  organizationId: string;
  meshClients: HeadscaleClient[];
  gateways: Gateway[];
  onClose: () => void;
}) {
  const toast = useToast();
  const [host, setHost] = React.useState('');
  const [type, setType] = React.useState<'web' | 'ssh' | 'sftp'>('web');
  const [protocol, setProtocol] = React.useState<'http' | 'https'>('http');
  const [port, setPort] = React.useState('80');
  const [credMode, setCredMode] = React.useState<'identity' | 'direct'>('identity');
  const [identities, setIdentities] = React.useState<SSHIdentity[]>([]);
  const [identityId, setIdentityId] = React.useState('');
  const [username, setUsername] = React.useState('root');
  const [authType, setAuthType] = React.useState<'password' | 'private_key'>('password');
  const [password, setPassword] = React.useState('');
  const [privateKey, setPrivateKey] = React.useState('');
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState('');

  React.useEffect(() => {
    if (!open) {
      setPassword('');
      setPrivateKey('');
      return;
    }
    setError('');
    setPassword('');
    setPrivateKey('');
    const url = organizationId
      ? `/api/v1/ssh-identities?organizationId=${encodeURIComponent(organizationId)}`
      : '/api/v1/ssh-identities';
    apiJSON<SSHIdentity[] | { items?: SSHIdentity[] }>(url)
      .then((res) => setIdentities(unwrapList(res)))
      .catch(() => setIdentities([]));
  }, [open, organizationId]);

  const meshAddr = React.useMemo(() => {
    if (!gateway) return '';
    return resolveMeshDestination(gateway.gatewayId, host, 0, meshClients, gateways);
  }, [gateway, host, meshClients, gateways]);

  const meshPortAuth = React.useMemo(() => {
    if (!gateway) return '';
    const p = Number(port) || (type === 'web' ? (protocol === 'https' ? 443 : 80) : 22);
    return resolveMeshDestination(gateway.gatewayId, host, p, meshClients, gateways);
  }, [gateway, host, port, type, protocol, meshClients, gateways]);

  const switchType = (next: 'web' | 'ssh' | 'sftp') => {
    setType(next);
    if (next === 'web') setPort(protocol === 'https' ? '443' : '80');
    else setPort('22');
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!gateway || !host.trim()) {
      setError('请输入目标 IP 或主机地址');
      return;
    }
    const p = Number(port);
    if (!Number.isInteger(p) || p < 1 || p > 65535) {
      setError('请输入有效端口号 (1–65535)');
      return;
    }
    const preopened = preopenRemoteWindow(type === 'web' ? '正在打开 Web 代理…' : '正在创建会话…');
    setSubmitting(true);
    setError('');
    try {
      const purpose = type === 'web' ? 'web_request' : type === 'sftp' ? 'sftp_list' : 'ssh_terminal';
      const body: Record<string, unknown> = {
        host: host.trim(),
        port: p,
        type: type === 'sftp' ? 'ssh' : type,
        purpose,
      };
      if (type === 'web') {
        body.protocol = protocol;
      } else if (credMode === 'identity') {
        body.identityId = identityId;
      } else {
        body.username = username.trim();
        body.authType = authType;
        if (authType === 'password') body.password = password;
        else body.privateKey = privateKey;
      }
      const res = await apiJSON<{ id: string }>(
        `/api/v1/gateways/${encodeURIComponent(gateway.gatewayId)}/temporary-sessions`,
        { method: 'POST', json: body },
      );
      if (type === 'web') {
        await launchWebSession(res.id, preopened);
      } else if (type === 'sftp') {
        navigateRemotePage('/sftp.html', res.id, preopened);
      } else {
        navigateRemotePage('/terminal.html', res.id, preopened);
      }
      onClose();
    } catch (err) {
      preopened?.close();
      const msg = getErrorMessage(err, '创建临时访问失败');
      setError(msg);
      toast.error(msg);
    } finally {
      setSubmitting(false);
    }
  };

  const portNum = Number(port) || 22;
  const webPreviewUrl = meshPortAuth ? formatMeshWebURL(meshPortAuth, portNum, protocol) : '';

  return (
    <Dialog
      open={open}
      onClose={onClose}
      dismissible={!submitting}
      size="md"
      title="临时访问内网地址"
      description={gateway ? `经由网关：${gateway.name || gateway.gatewayId}` : undefined}
      footer={
        <>
          <Button variant="secondary" disabled={submitting} onClick={onClose}>
            取消
          </Button>
          <Button variant="primary" loading={submitting} type="submit" form="tempAccessForm">
            建立连接
          </Button>
        </>
      }
    >
      <form id="tempAccessForm" onSubmit={handleSubmit} className="space-y-4">
        {error && (
          <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300">
            {error}
          </div>
        )}
        <div className="grid grid-cols-3 gap-1 rounded-lg bg-[var(--bg-surface-subtle)] p-1">
          {(
            [
              { key: 'web', label: 'Web 服务', icon: <Globe className="h-3.5 w-3.5" /> },
              { key: 'ssh', label: 'SSH 终端', icon: <Terminal className="h-3.5 w-3.5" /> },
              { key: 'sftp', label: '文件管理', icon: <Network className="h-3.5 w-3.5" /> },
            ] as const
          ).map((item) => (
            <button
              key={item.key}
              type="button"
              onClick={() => switchType(item.key)}
              className={cn(
                'flex items-center justify-center gap-1.5 rounded-md py-1.5 text-xs font-medium transition-colors cursor-pointer',
                type === item.key
                  ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-xs'
                  : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]',
              )}
            >
              {item.icon}
              {item.label}
            </button>
          ))}
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-[1fr_110px]">
          <Field label="目标内网 IP" required>
            <Input
              value={host}
              onChange={(e) => setHost(e.target.value)}
              placeholder="192.168.1.110"
              className="tabular-mono"
              required
            />
          </Field>
          <Field label="端口" required>
            <Input
              type="number"
              min={1}
              max={65535}
              value={port}
              onChange={(e) => setPort(e.target.value)}
              className="tabular-mono"
              required
            />
          </Field>
        </div>

        {type === 'web' && (
          <Field label="Web 协议">
            <Select
              value={protocol}
              onChange={(e) => {
                const next = e.target.value as 'http' | 'https';
                setProtocol(next);
                if (port === '80' || port === '443') setPort(next === 'https' ? '443' : '80');
              }}
            >
              <option value="http">HTTP</option>
              <option value="https">HTTPS</option>
            </Select>
          </Field>
        )}

        {/* Live 4via6 Mesh preview */}
        {meshAddr && (
          <div className="rounded-xl border border-blue-200/80 bg-blue-50/70 p-3 text-xs space-y-1.5 dark:border-blue-500/30 dark:bg-blue-950/30">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium text-blue-800 dark:text-blue-200">组网直达地址 (4via6)</span>
              <CopyButton value={meshAddr} label="地址" size="xs" />
            </div>
            <div className="tabular-mono text-[11px] text-blue-900 dark:text-blue-100 break-all">{meshAddr}</div>
            {meshPortAuth ? (
              type === 'web' ? (
                <div className="flex flex-wrap items-center gap-2 pt-1">
                  <code className="tabular-mono text-[11px] text-blue-800 dark:text-blue-200 break-all">{webPreviewUrl}</code>
                  <CopyButton value={webPreviewUrl} label="URL" size="xs" />
                  <a
                    href={webPreviewUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="text-[11px] font-medium text-blue-600 underline dark:text-blue-400"
                  >
                    直接打开
                  </a>
                </div>
              ) : (
                <div className="flex items-center justify-between gap-2 pt-1">
                  <code className="tabular-mono text-[11px] text-blue-800 dark:text-blue-200 break-all">
                    ssh -p {portNum} user@{meshPortAuth}
                  </code>
                  <CopyButton value={`ssh -p ${portNum} user@${meshPortAuth}`} label="命令" size="xs" />
                </div>
              )
            ) : (
              <div className="text-[11px] text-[var(--text-muted)]">当前端口暂未对您的客户端放行直连授权。</div>
            )}
          </div>
        )}

        {type !== 'web' && (
          <div className="space-y-3 rounded-xl border border-[var(--border-subtle)] p-3.5">
            <Field label="SSH 凭据方式">
              <Select
                value={credMode}
                onChange={(e) => {
                  setCredMode(e.target.value as 'identity' | 'direct');
                  setPassword('');
                  setPrivateKey('');
                }}
              >
                <option value="identity">使用 SSH 身份库</option>
                <option value="direct">临时填写账号凭据</option>
              </Select>
            </Field>
            {credMode === 'identity' ? (
              <Field label="SSH 身份">
                <Select value={identityId} onChange={(e) => setIdentityId(e.target.value)}>
                  <option value="">请选择…</option>
                  {identities.map((id) => (
                    <option key={id.id} value={id.id}>
                      {id.name} ({id.username})
                    </option>
                  ))}
                </Select>
              </Field>
            ) : (
              <>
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
                  <Field label="密码" required>
                    <Input type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
                  </Field>
                ) : (
                  <Field label="私钥" required>
                    <Textarea value={privateKey} onChange={(e) => setPrivateKey(e.target.value)} className="tabular-mono text-xs" required />
                  </Field>
                )}
              </>
            )}
          </div>
        )}
      </form>
    </Dialog>
  );
}

/* -------------------- 7. Network Diagnostic Dialog -------------------- */
export function DiagnosticDialog({
  open,
  gateway,
  isPlatformAdmin,
  meshClients,
  gateways,
  onClose,
}: {
  open: boolean;
  gateway: Gateway | null;
  isPlatformAdmin: boolean;
  meshClients: HeadscaleClient[];
  gateways: Gateway[];
  onClose: () => void;
}) {
  const [host, setHost] = React.useState('');
  const [type, setType] = React.useState<'tcp' | 'icmp'>('tcp');
  const [port, setPort] = React.useState('80');
  const [running, setRunning] = React.useState(false);
  const [error, setError] = React.useState('');
  const [result, setResult] = React.useState<{ open: boolean; host: string; port?: number; durationMs?: number; error?: string } | null>(null);
  const [termInfo, setTermInfo] = React.useState<GatewayTerminalInfo | null>(null);
  const [meshOnline, setMeshOnline] = React.useState<boolean | null>(null);

  const diagGatewayId = gateway?.gatewayId || '';
  const diagGatewayLanIp = gateway?.lanIp?.split('/')[0] || '';

  // Reset user input only when the dialog opens or switches gateway. Background
  // organization refreshes replace the gateway/mesh arrays and must not wipe
  // the host, port or a completed diagnostic result.
  React.useEffect(() => {
    if (!open || !diagGatewayId) return;
    setResult(null);
    setError('');
    setTermInfo(null);
    setMeshOnline(null);
    setHost(diagGatewayLanIp);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, diagGatewayId]);

  React.useEffect(() => {
    if (!open || !gateway) return;
    let active = true;
    const online = gateway.status === 'online' || Boolean(gateway.connected);
    if (online) {
      apiJSON<GatewayTerminalInfo>(
        `/api/v1/terminal-config/${encodeURIComponent(gateway.gatewayId)}/api/v1/terminal/info`,
        { timeoutMs: 35_000 },
      )
        .then((info) => {
          if (active) setTermInfo(info);
        })
        .catch(() => {});
    }
    const meshAddr = resolveMeshDestination(gateway.gatewayId, '', 0, meshClients, gateways);
    if (meshAddr && isPlatformAdmin) {
      apiJSON<{ nodes?: HeadscaleNode[] }>('/api/v1/admin/headscale/nodes')
        .then((res) => {
          if (!active) return;
          const matched = (res.nodes || []).find((n) => n.ipAddresses?.includes(meshAddr));
          if (matched) setMeshOnline(Boolean(matched.online));
        })
        .catch(() => {});
    }
    return () => {
      active = false;
    };
  }, [open, gateway, isPlatformAdmin, meshClients, gateways]);

  const handleRun = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!gateway || !host.trim()) {
      setError('请输入目标地址');
      return;
    }
    setRunning(true);
    setError('');
    setResult(null);
    try {
      const payload: Record<string, unknown> = { host: host.trim(), type };
      if (type === 'tcp') payload.port = Number(port) || 80;
      const res = await apiJSON<{ open: boolean; host: string; port?: number; durationMs?: number; error?: string }>(
        `/api/v1/gateways/${encodeURIComponent(gateway.gatewayId)}/diagnostics`,
        { method: 'POST', json: payload },
      );
      setResult(res);
    } catch (err) {
      setError(getErrorMessage(err, '执行诊断失败'));
    } finally {
      setRunning(false);
    }
  };

  const gwOnline = gateway?.status === 'online' || Boolean(gateway?.connected);
  const meshAddr = gateway ? resolveMeshDestination(gateway.gatewayId, host, 0, meshClients, gateways) : '';

  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="md"
      title="网络连通性诊断"
      description={gateway ? `从网关 ${gateway.name || gateway.gatewayId} 发起探测` : undefined}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            关闭
          </Button>
          <Button variant="primary" loading={running} type="submit" form="diagForm">
            发起探测
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div className="grid grid-cols-2 gap-2.5 text-xs">
          <div className="flex items-center justify-between rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3 py-2">
            <span className="text-[var(--text-muted)]">网关状态</span>
            <Badge tone={gwOnline ? 'success' : 'danger'} dot>
              {gwOnline ? '在线' : '离线'}
            </Badge>
          </div>
          <div className="flex items-center justify-between rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3 py-2">
            <span className="text-[var(--text-muted)]">大屏进程</span>
            <Badge tone={termInfo?.browserProcessRunning ? 'success' : 'neutral'}>
              {termInfo ? (termInfo.browserProcessRunning ? '运行中' : '未运行') : '探测中/未知'}
            </Badge>
          </div>
          {meshOnline !== null && (
            <div className="col-span-2 flex items-center justify-between rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3 py-2">
              <span className="inline-flex items-center gap-1.5 text-[var(--text-muted)]">
                <Wifi className="h-3.5 w-3.5" /> Headscale 组网节点
              </span>
              <Badge tone={meshOnline ? 'success' : 'danger'} dot>
                {meshOnline ? '在线' : '离线'}
              </Badge>
            </div>
          )}
        </div>

        <form id="diagForm" onSubmit={handleRun} className="space-y-3">
          {error && (
            <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300">
              {error}
            </div>
          )}
          <div className="grid grid-cols-2 gap-1 rounded-lg bg-[var(--bg-surface-subtle)] p-1">
            {(['tcp', 'icmp'] as const).map((k) => (
              <button
                key={k}
                type="button"
                onClick={() => setType(k)}
                className={cn(
                  'rounded-md py-1.5 text-xs font-medium uppercase transition-colors cursor-pointer',
                  type === k
                    ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-xs'
                    : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]',
                )}
              >
                {k === 'tcp' ? 'TCP 端口探测' : 'ICMP Ping'}
              </button>
            ))}
          </div>
          <div className={cn('grid gap-3', type === 'tcp' ? 'grid-cols-[1fr_110px]' : 'grid-cols-1')}>
            <Field label="目标地址" required>
              <Input value={host} onChange={(e) => setHost(e.target.value)} className="tabular-mono" placeholder="192.168.1.110" required />
            </Field>
            {type === 'tcp' && (
              <Field label="端口" required>
                <Input type="number" min={1} max={65535} value={port} onChange={(e) => setPort(e.target.value)} className="tabular-mono" required />
              </Field>
            )}
          </div>
        </form>

        {result && (
          <div
            className={cn(
              'rounded-xl border p-3.5 text-xs space-y-2',
              result.open
                ? 'border-emerald-200 bg-emerald-50/70 dark:border-emerald-500/30 dark:bg-emerald-950/30'
                : 'border-rose-200 bg-rose-50/70 dark:border-rose-500/30 dark:bg-rose-950/30',
            )}
          >
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 font-semibold">
                {result.open ? (
                  <>
                    <CheckCircle2 className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
                    <span className="text-emerald-800 dark:text-emerald-200">目标可达</span>
                  </>
                ) : (
                  <>
                    <XCircle className="h-4 w-4 text-rose-600 dark:text-rose-400" />
                    <span className="text-rose-800 dark:text-rose-200">目标不可达</span>
                  </>
                )}
              </span>
              {result.durationMs != null && (
                <span className="tabular-mono text-[var(--text-muted)]">{result.durationMs} ms</span>
              )}
            </div>
            <div className="tabular-mono text-[11px] text-[var(--text-secondary)] break-all">
              {result.host}
              {result.port ? `:${result.port}` : ''}
            </div>
            {result.error && <div className="text-rose-700 dark:text-rose-300">{result.error}</div>}
            {meshAddr && (
              <div className="flex items-center justify-between gap-2 border-t border-current/10 pt-2">
                <span className="tabular-mono text-[11px] break-all">组网直达：{meshAddr}</span>
                <CopyButton value={meshAddr} label="组网地址" size="xs" />
              </div>
            )}
          </div>
        )}
      </div>
    </Dialog>
  );
}
