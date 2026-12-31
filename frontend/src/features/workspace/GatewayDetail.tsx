import * as React from 'react';
import {
  Activity,
  ChevronDown,
  ChevronLeft,
  Cpu,
  Edit3,
  Eye,
  FolderOpen,
  Globe,
  HardDrive,
  KeyRound,
  MoreHorizontal,
  Network,
  Pin,
  PinOff,
  Plus,
  Radar,
  Settings,
  Share2,
  Terminal,
  Tv,
} from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { useOrg } from '@/context/OrgContext';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { formatBytes, formatUptime } from '@/lib/time';
import { resolveMeshDestination } from '@/lib/mesh';
import { launchWebSession, navigateRemotePage, preopenRemoteWindow } from '@/lib/remote-window';
import type { Device, Gateway, GatewayTerminalInfo, ScanTask } from '@/types/api';
import { Badge, Card, EmptyState, Spinner } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { CopyButton } from '@/components/ui/CopyButton';
import { DropdownMenu, type MenuItem } from '@/components/ui/DropdownMenu';
import { cn } from '@/lib/cn';

const SCAN_STATUS_LABELS: Record<string, string> = {
  queued: '排队中…',
  running: '扫描中…',
  completed: '扫描完成',
  failed: '扫描失败',
};

export function GatewayDetail({
  gateway,
  devices,
  onBackMobile,
  onOpenScan,
  onOpenTempAccess,
  onOpenDiagnostic,
  onOpenGatewaySSHSettings,
  onOpenDeviceShare,
  onOpenAddFixed,
  onOpenDeviceDetail,
  onOpenDeviceSettings,
  onOpenDeviceName,
  onRefreshDevices,
  scanRefreshKey,
}: {
  gateway: Gateway;
  devices: Device[];
  onBackMobile: () => void;
  onOpenScan: () => void;
  onOpenTempAccess: () => void;
  onOpenDiagnostic: () => void;
  onOpenGatewaySSHSettings: () => void;
  onOpenDeviceShare: (offline: boolean) => void;
  onOpenAddFixed: () => void;
  onOpenDeviceDetail: (deviceId: string) => void;
  onOpenDeviceSettings: (device: Device) => void;
  onOpenDeviceName: (device: Device, mode: 'fix' | 'rename') => void;
  onRefreshDevices: () => Promise<void>;
  scanRefreshKey: number;
}) {
  const { isPlatformAdmin, isLegacyAdmin } = useAuth();
  const { departments, meshClients, gateways } = useOrg();
  const toast = useToast();
  const confirm = useConfirm();

  const [termInfo, setTermInfo] = React.useState<GatewayTerminalInfo | null>(null);
  const [scanTask, setScanTask] = React.useState<ScanTask | null>(null);
  // Version info belongs to one gateway; clear it when the selection changes
  // so the previous gateway's Agent/terminal version is never shown.
  React.useEffect(() => {
    setTermInfo(null);
  }, [gateway.gatewayId]);
  const [scanError, setScanError] = React.useState(false);
  const [busyDeviceId, setBusyDeviceId] = React.useState<string | null>(null);
  const scanTimerRef = React.useRef<number | null>(null);
  const hideScanTimerRef = React.useRef<number | null>(null);

  const online = gateway.status === 'online' || Boolean(gateway.connected);
  const dept = departments.find((d) => d.id === gateway.canteenId);
  const meshAddr = React.useMemo(
    () => resolveMeshDestination(gateway.gatewayId, '', 0, meshClients, gateways),
    [gateway.gatewayId, meshClients, gateways],
  );

  // Load version info when expanded
  const handleInfoToggle = (e: React.SyntheticEvent<HTMLDetailsElement>) => {
    if (e.currentTarget.open && online && !termInfo) {
      apiJSON<GatewayTerminalInfo>(
        `/api/v1/terminal-config/${encodeURIComponent(gateway.gatewayId)}/api/v1/terminal/info`,
        { timeoutMs: 35_000 },
      )
        .then(setTermInfo)
        .catch(() => {});
    }
  };

  // Poll active scan tasks
  React.useEffect(() => {
    let active = true;
    // Track scan state locally: the poll closure is created once per effect run
    // and would otherwise read a stale scanTask from the first render.
    let sawActiveScan = false;
    setScanTask(null);
    setScanError(false);

    const clearTimers = () => {
      if (scanTimerRef.current !== null) window.clearTimeout(scanTimerRef.current);
      if (hideScanTimerRef.current !== null) window.clearTimeout(hideScanTimerRef.current);
    };

    const poll = async () => {
      try {
        const list = await apiJSON<ScanTask[]>(
          `/api/v1/scans?gatewayId=${encodeURIComponent(gateway.gatewayId)}`,
          { timeoutMs: 12_000 },
        );
        if (!active) return;
        setScanError(false);
        const tasks = Array.isArray(list) ? list : [];
        const activeTask = tasks.find((t) => t.status === 'queued' || t.status === 'running');
        if (activeTask) {
          sawActiveScan = true;
          setScanTask(activeTask);
          scanTimerRef.current = window.setTimeout(poll, 2500);
          return;
        }
        const latest = tasks[0];
        if (latest && sawActiveScan) {
          sawActiveScan = false;
          setScanTask(latest);
          if (latest.status === 'completed') {
            void onRefreshDevices();
          }
          hideScanTimerRef.current = window.setTimeout(() => {
            if (active) setScanTask(null);
          }, 4000);
        } else if (scanRefreshKey > 0 && latest) {
          setScanTask(latest);
          if (latest.status === 'completed') void onRefreshDevices();
          hideScanTimerRef.current = window.setTimeout(() => {
            if (active) setScanTask(null);
          }, 4000);
        }
      } catch {
        if (!active) return;
        if (sawActiveScan) {
          setScanError(true);
          scanTimerRef.current = window.setTimeout(poll, 3500);
        }
      }
    };

    if (online && scanRefreshKey > 0) {
      void poll();
    } else if (online) {
      // One initial silent check for any running scan
      apiJSON<ScanTask[]>(`/api/v1/scans?gatewayId=${encodeURIComponent(gateway.gatewayId)}`, { timeoutMs: 12_000 })
        .then((list) => {
          if (!active) return;
          const running = (Array.isArray(list) ? list : []).find((t) => t.status === 'queued' || t.status === 'running');
          if (running) {
            sawActiveScan = true;
            setScanTask(running);
            scanTimerRef.current = window.setTimeout(poll, 2500);
          }
        })
        .catch(() => {});
    }

    return () => {
      active = false;
      clearTimers();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [gateway.gatewayId, online, scanRefreshKey]);

  const openGatewaySSH = async (purpose: 'ssh_terminal' | 'sftp_list') => {
    const pre = preopenRemoteWindow(purpose === 'sftp_list' ? '正在打开文件管理…' : '正在连接网关 SSH…');
    try {
      const res = await apiJSON<{ id: string }>(
        `/api/v1/gateways/${encodeURIComponent(gateway.gatewayId)}/self-ssh`,
        { method: 'POST', json: { purpose } },
      );
      navigateRemotePage(purpose === 'sftp_list' ? '/sftp.html' : '/terminal.html', res.id, pre);
    } catch (err) {
      pre?.close();
      toast.error(getErrorMessage(err, '连接网关失败'));
    }
  };

  const openDeviceWeb = async (device: Device) => {
    const pre = preopenRemoteWindow('正在连接设备 Web…');
    setBusyDeviceId(device.id);
    try {
      const res = await apiJSON<{ id: string }>('/api/v1/sessions', {
        method: 'POST',
        json: { deviceId: device.id, type: 'web', purpose: 'web_request' },
      });
      await launchWebSession(res.id, pre);
    } catch (err) {
      pre?.close();
      toast.error(getErrorMessage(err, '打开 Web 服务失败'));
    } finally {
      setBusyDeviceId(null);
    }
  };

  const openDeviceSSH = async (device: Device, purpose: 'ssh_terminal' | 'sftp_list') => {
    const pre = preopenRemoteWindow(purpose === 'sftp_list' ? '正在打开文件管理…' : '正在连接 SSH 终端…');
    setBusyDeviceId(device.id);
    try {
      const res = await apiJSON<{ id: string }>('/api/v1/sessions', {
        method: 'POST',
        json: { deviceId: device.id, type: 'ssh', purpose },
      });
      navigateRemotePage(purpose === 'sftp_list' ? '/sftp.html' : '/terminal.html', res.id, pre);
    } catch (err) {
      pre?.close();
      toast.error(getErrorMessage(err, '创建远程会话失败'));
    } finally {
      setBusyDeviceId(null);
    }
  };

  const handleUnfix = async (device: Device) => {
    const ok = await confirm({
      title: '移出固定设备',
      message: `确定将「${device.name || device.currentIp}」移出固定设备列表？移出后仍可通过扫描再次发现。`,
      confirmLabel: '确认移出',
      danger: true,
    });
    if (!ok) return;
    try {
      await apiJSON(`/api/v1/devices/${encodeURIComponent(device.id)}/unfix`, { method: 'POST', json: {} });
      toast.success('已移出固定设备');
      await onRefreshDevices();
    } catch (err) {
      toast.error(getErrorMessage(err, '操作失败'));
    }
  };

  const gwDevices = devices.filter((d) => d.gatewayId === gateway.gatewayId);
  const fixedDevices = gwDevices.filter((d) => d.isFixed);
  const scannedDevices = gwDevices.filter((d) => !d.isFixed);
  const scanningActive = Boolean(scanTask && (scanTask.status === 'queued' || scanTask.status === 'running'));

  const gatewayMoreItems: MenuItem[] = [
    ...(online
      ? [
          {
            key: 'sftp',
            label: '文件管理 (SFTP)',
            icon: <FolderOpen className="h-4 w-4" />,
            onSelect: () => void openGatewaySSH('sftp_list'),
          },
          {
            key: 'ssh-settings',
            label: '网关 SSH 设置',
            icon: <KeyRound className="h-4 w-4" />,
            onSelect: onOpenGatewaySSHSettings,
          },
          {
            key: 'temp',
            label: '临时访问内网地址',
            icon: <Network className="h-4 w-4" />,
            onSelect: onOpenTempAccess,
          },
          {
            key: 'diag',
            label: '网络连通性诊断',
            icon: <Activity className="h-4 w-4" />,
            onSelect: onOpenDiagnostic,
          },
        ]
      : []),
    ...(isPlatformAdmin
      ? [
          {
            key: 'share',
            label: '设备分享',
            icon: <Share2 className="h-4 w-4" />,
            dividerBefore: online,
            onSelect: () => onOpenDeviceShare(!online),
          },
        ]
      : []),
  ];

  const renderDeviceActions = (device: Device, isFixed: boolean) => {
    const canWeb = device.webEnabled !== false && Boolean(device.webPort);
    const canSSH = device.sshEnabled !== false && Boolean(device.sshPort);

    if (!isFixed) {
      return (
        <div className="flex items-center justify-end gap-1.5">
          <Button size="xs" variant="ghost" onClick={() => onOpenDeviceDetail(device.id)}>
            详情
          </Button>
          {isLegacyAdmin && (
            <Button size="xs" variant="secondary" onClick={() => onOpenDeviceName(device, 'fix')}>
              <Pin className="h-3 w-3" />
              固定
            </Button>
          )}
        </div>
      );
    }

    const moreItems: MenuItem[] = [
      {
        key: 'detail',
        label: '查看详情',
        icon: <Eye className="h-4 w-4" />,
        onSelect: () => onOpenDeviceDetail(device.id),
      },
      ...(canSSH
        ? [
            {
              key: 'sftp',
              label: '文件管理 (SFTP)',
              icon: <FolderOpen className="h-4 w-4" />,
              disabled: !online,
              onSelect: () => void openDeviceSSH(device, 'sftp_list'),
            },
          ]
        : []),
      ...(isLegacyAdmin
        ? [
            {
              key: 'settings',
              label: '服务与 SSH 设置',
              icon: <Settings className="h-4 w-4" />,
              dividerBefore: true,
              onSelect: () => onOpenDeviceSettings(device),
            },
            {
              key: 'rename',
              label: '编辑名称',
              icon: <Edit3 className="h-4 w-4" />,
              onSelect: () => onOpenDeviceName(device, 'rename'),
            },
            {
              key: 'unfix',
              label: '移出固定设备',
              icon: <PinOff className="h-4 w-4" />,
              danger: true,
              dividerBefore: true,
              onSelect: () => void handleUnfix(device),
            },
          ]
        : []),
    ];

    return (
      <div className="flex items-center justify-end gap-1.5">
        {canWeb && (
          <Button
            size="xs"
            variant="secondary"
            disabled={!online || busyDeviceId === device.id}
            onClick={() => void openDeviceWeb(device)}
          >
            <Globe className="h-3 w-3" />
            Web
          </Button>
        )}
        {canSSH && (
          <Button
            size="xs"
            variant="secondary"
            disabled={!online || busyDeviceId === device.id}
            onClick={() => void openDeviceSSH(device, 'ssh_terminal')}
          >
            <Terminal className="h-3 w-3" />
            SSH
          </Button>
        )}
        <DropdownMenu
          title={device.name || device.currentIp || '设备操作'}
          items={moreItems}
          trigger={({ toggle, ref }) => (
            <Button ref={ref} size="icon" variant="ghost" className="h-7 w-7" onClick={toggle} aria-label="更多操作">
              <MoreHorizontal className="h-4 w-4" />
            </Button>
          )}
        />
      </div>
    );
  };

  return (
    <div className="space-y-4">
      {/* Mobile Back */}
      <button
        type="button"
        onClick={onBackMobile}
        className="inline-flex items-center gap-1 text-xs font-medium text-[var(--text-muted)] hover:text-[var(--text-primary)] lg:hidden"
      >
        <ChevronLeft className="h-4 w-4" />
        返回网关列表
      </button>

      {/* Gateway Header Card */}
      <Card className="p-4 sm:p-5 space-y-4">
        <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div className="min-w-0 space-y-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="text-lg font-semibold tracking-tight text-[var(--text-primary)] break-words">
                {gateway.name || gateway.gatewayId}
              </h2>
              <Badge tone={gateway.meshPending ? 'warning' : online ? 'success' : 'danger'} dot>
                {gateway.meshPending ? '组网准备中' : online ? '在线' : '离线'}
              </Badge>
            </div>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-muted)]">
              {dept && <span>{dept.name}</span>}
              {gateway.lanIp && (
                <span className="inline-flex items-center gap-1 tabular-mono" title={gateway.lanIp}>
                  {gateway.lanIp.split('/')[0]}
                  <CopyButton value={gateway.lanIp.split('/')[0]} label="LAN IP" size="xs" />
                </span>
              )}
              {meshAddr && (
                <span className="inline-flex items-center gap-1 tabular-mono text-blue-600 dark:text-blue-400" title={meshAddr}>
                  组网 {meshAddr}
                  <CopyButton value={meshAddr} label="组网地址" size="xs" />
                </span>
              )}
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2 shrink-0">
            {online ? (
              <>
                {scanTask ? (
                  <div className="inline-flex h-8 items-center gap-2 rounded-lg border border-blue-200 bg-blue-50 px-3 text-xs font-medium text-blue-700 dark:border-blue-500/30 dark:bg-blue-950/40 dark:text-blue-300">
                    {scanningActive && <Spinner className="h-3.5 w-3.5" />}
                    <span>{scanError ? '状态重试中…' : SCAN_STATUS_LABELS[scanTask.status] || scanTask.status}</span>
                  </div>
                ) : (
                  <Button size="sm" variant="primary" onClick={onOpenScan}>
                    <Radar className="h-3.5 w-3.5" />
                    扫描局域网
                  </Button>
                )}
                <Button size="sm" variant="secondary" onClick={() => void openGatewaySSH('ssh_terminal')}>
                  <Terminal className="h-3.5 w-3.5" />
                  SSH 网关
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => window.open(`/api/v1/terminal-config/${encodeURIComponent(gateway.gatewayId)}/`, '_blank', 'noopener,noreferrer')}
                >
                  <Tv className="h-3.5 w-3.5" />
                  大屏设置
                </Button>
              </>
            ) : isPlatformAdmin ? (
              <Button size="sm" variant="secondary" onClick={() => onOpenDeviceShare(true)}>
                <Share2 className="h-3.5 w-3.5" />
                设备分享
              </Button>
            ) : null}

            {gatewayMoreItems.length > 0 && online && (
              <DropdownMenu
                title={gateway.name || gateway.gatewayId}
                items={gatewayMoreItems}
                trigger={({ toggle, ref }) => (
                  <Button ref={ref} size="sm" variant="secondary" onClick={toggle}>
                    更多
                    <ChevronDown className="h-3.5 w-3.5" />
                  </Button>
                )}
              />
            )}
          </div>
        </div>

        {/* Collapsible Gateway Specs */}
        <details
          onToggle={handleInfoToggle}
          className="group rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/40"
        >
          <summary className="flex cursor-pointer items-center justify-between px-3.5 py-2 text-xs font-medium text-[var(--text-secondary)] hover:text-[var(--text-primary)] select-none">
            <span className="flex flex-wrap items-center gap-x-4 gap-y-1 tabular-mono">
              {online ? (
                <>
                  {gateway.cpuPercent != null && (
                    <span className="inline-flex items-center gap-1">
                      <Cpu className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                      CPU {gateway.cpuPercent.toFixed(1)}%
                    </span>
                  )}
                  {gateway.memoryTotalBytes != null && gateway.memoryUsedBytes != null && (
                    <span className="inline-flex items-center gap-1">
                      <HardDrive className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                      内存 {formatBytes(gateway.memoryUsedBytes)} / {formatBytes(gateway.memoryTotalBytes)}
                    </span>
                  )}
                  {gateway.uptimeSeconds != null && <span>运行 {formatUptime(gateway.uptimeSeconds)}</span>}
                  {gateway.cpuPercent == null && gateway.memoryTotalBytes == null && <span>网关详情与版本信息</span>}
                </>
              ) : (
                <span className="text-[var(--text-muted)]">网关离线 · 仅展示基础信息</span>
              )}
            </span>
            <ChevronDown className="h-3.5 w-3.5 text-[var(--text-muted)] transition-transform group-open:rotate-180" />
          </summary>
          <div className="grid grid-cols-1 gap-3 border-t border-[var(--border-subtle)] p-3.5 text-xs sm:grid-cols-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--text-muted)]">网关 ID</span>
              <span className="inline-flex items-center gap-1 tabular-mono text-[var(--text-primary)] break-all">
                {gateway.gatewayId}
                <CopyButton value={gateway.gatewayId} label="网关 ID" size="xs" />
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--text-muted)]">Agent 版本</span>
              <span className="tabular-mono">{termInfo?.agentVersion || gateway.agentVersion || '—'}</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--text-muted)]">大屏系统版本</span>
              <span className="tabular-mono">{termInfo?.terminalVersion || termInfo?.version || gateway.appVersion || '—'}</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--text-muted)]">允许网段</span>
              <span className="tabular-mono text-right break-all">
                {gateway.allowedNetworks?.length ? gateway.allowedNetworks.join(', ') : '—'}
              </span>
            </div>
          </div>
        </details>
      </Card>

      {/* Fixed Devices */}
      <Card className="overflow-hidden">
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3 sm:px-5">
          <div className="flex items-center gap-2">
            <h3 className="text-sm font-semibold text-[var(--text-primary)]">固定设备</h3>
            <Badge tone="neutral">{fixedDevices.length}</Badge>
          </div>
          {isLegacyAdmin && (
            <Button size="xs" variant="secondary" onClick={onOpenAddFixed}>
              <Plus className="h-3.5 w-3.5" />
              添加固定设备
            </Button>
          )}
        </div>
        {fixedDevices.length === 0 ? (
          <EmptyState
            title="暂无固定设备"
            description="点击「添加固定设备」手动登记，或通过局域网扫描将常用设备固定。"
          />
        ) : (
          <div className="divide-y divide-[var(--border-subtle)]">
            {fixedDevices.map((d) => {
              const dOnline = d.status !== 'offline';
              const dMesh = resolveMeshDestination(gateway.gatewayId, d.currentIp || '', 0, meshClients, gateways);
              return (
                <div
                  key={d.id}
                  className="flex flex-col gap-3 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:px-5 hover:bg-[var(--bg-hover)]/35 transition-colors"
                >
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-medium text-[var(--text-primary)] break-words">
                        {d.name || d.currentIp || d.id}
                      </span>
                      <Badge tone={dOnline ? 'success' : 'danger'} dot>
                        {dOnline ? '在线' : '离线'}
                      </Badge>
                    </div>
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-muted)] tabular-mono">
                      {d.currentIp && (
                        <span className="inline-flex items-center gap-1">
                          {d.currentIp}
                          <CopyButton value={d.currentIp} label="IP" size="xs" />
                        </span>
                      )}
                      {d.webEnabled !== false && d.webPort && (
                        <span>Web {(d.webProtocol || 'http').toUpperCase()}:{d.webPort}</span>
                      )}
                      {d.sshEnabled !== false && d.sshPort && <span>SSH:{d.sshPort}</span>}
                      {dMesh && (
                        <span className="inline-flex items-center gap-1 text-blue-600 dark:text-blue-400">
                          4via6 {dMesh}
                          <CopyButton value={dMesh} label="4via6" size="xs" />
                        </span>
                      )}
                    </div>
                  </div>
                  <div className="shrink-0">{renderDeviceActions(d, true)}</div>
                </div>
              );
            })}
          </div>
        )}
      </Card>

      {/* Scanned / Discovered Devices */}
      <Card className="overflow-hidden">
        <details className="group" open={scannedDevices.length > 0 && fixedDevices.length === 0}>
          <summary className="flex cursor-pointer items-center justify-between px-4 py-3 sm:px-5 select-none hover:bg-[var(--bg-hover)]/40">
            <div className="flex items-center gap-2">
              <h3 className="text-sm font-semibold text-[var(--text-primary)]">扫描发现的设备</h3>
              <Badge tone="neutral">{scannedDevices.length}</Badge>
            </div>
            <ChevronDown className="h-4 w-4 text-[var(--text-muted)] transition-transform group-open:rotate-180" />
          </summary>
          <div className="border-t border-[var(--border-subtle)]">
            {scannedDevices.length === 0 ? (
              <div className="px-5 py-8 text-center text-xs text-[var(--text-muted)]">
                暂无未固定的扫描设备，发起局域网扫描后将自动列在此处。
              </div>
            ) : (
              <div className="divide-y divide-[var(--border-subtle)]">
                {scannedDevices.map((d) => {
                  const dOnline = d.status !== 'offline';
                  return (
                    <div
                      key={d.id}
                      className="flex flex-col gap-2.5 px-4 py-3 sm:flex-row sm:items-center sm:justify-between sm:px-5 hover:bg-[var(--bg-hover)]/35 transition-colors"
                    >
                      <div className="min-w-0 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-sm font-medium text-[var(--text-primary)] break-words">
                            {d.name || d.httpTitle || d.currentIp || d.id}
                          </span>
                          <Badge tone={dOnline ? 'info' : 'neutral'} dot>
                            {dOnline ? '在线' : '离线'}
                          </Badge>
                        </div>
                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-muted)] tabular-mono">
                          {d.currentIp && <span>{d.currentIp}</span>}
                          {d.webPort && <span>Web:{d.webPort}</span>}
                          {d.sshPort && <span>SSH:{d.sshPort}</span>}
                        </div>
                      </div>
                      <div className="shrink-0">{renderDeviceActions(d, false)}</div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </details>
      </Card>
    </div>
  );
}
