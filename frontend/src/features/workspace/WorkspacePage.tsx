import * as React from 'react';
import { Filter, RotateCcw, Search, Server } from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { useOrg } from '@/context/OrgContext';
import { writeHashRoute } from '@/lib/router';
import type { Department, Device, Gateway } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Input, RichSelect, Select } from '@/components/ui/FormControls';
import { cn } from '@/lib/cn';
import { GatewayDetail } from './GatewayDetail';
import {
  AddFixedDeviceDialog,
  DeviceDetailDialog,
  DeviceNameDialog,
  DiagnosticDialog,
  ScanDialog,
  ServiceSSHSettingsDialog,
  TemporaryAccessDialog,
} from './DeviceModals';

function collectDescendantDeptIds(rootId: string, departments: Department[]): Set<string> {
  const result = new Set<string>([rootId]);
  let changed = true;
  while (changed) {
    changed = false;
    for (const d of departments) {
      if (d.parentId && result.has(d.parentId) && !result.has(d.id)) {
        result.add(d.id);
        changed = true;
      }
    }
  }
  return result;
}

export function WorkspacePage({
  initialParams,
  onOpenDeviceShare,
}: {
  initialParams: URLSearchParams;
  onOpenDeviceShare: (gatewayId: string, offline: boolean) => void;
}) {
  const { isPlatformAdmin } = useAuth();
  const { activeOrgId, departments, gateways, devices, meshClients, orgSwitchNonce, refreshGatewaysAndDevices } = useOrg();

  const [deptFilter, setDeptFilter] = React.useState(initialParams.get('department') || '');
  const [statusFilter, setStatusFilter] = React.useState(initialParams.get('status') || '');
  const [queryInput, setQueryInput] = React.useState(initialParams.get('q') || '');
  const [query, setQuery] = React.useState(initialParams.get('q') || '');
  const [selectedGwId, setSelectedGwId] = React.useState(initialParams.get('gateway') || '');
  const [mobileShowList, setMobileShowList] = React.useState(initialParams.get('list') === '1');
  const [mobileFiltersOpen, setMobileFiltersOpen] = React.useState(false);
  const listScrollYRef = React.useRef(0);

  // Sync when navigated via overview shortcuts
  React.useEffect(() => {
    setDeptFilter(initialParams.get('department') || '');
    setStatusFilter(initialParams.get('status') || '');
    const q = initialParams.get('q') || '';
    setQueryInput(q);
    setQuery(q);
    setSelectedGwId(initialParams.get('gateway') || '');
    setMobileShowList(initialParams.get('list') === '1');
  }, [initialParams]);

  // Reset filters on org switch
  React.useEffect(() => {
    if (orgSwitchNonce > 0) {
      setDeptFilter('');
      setStatusFilter('');
      setQueryInput('');
      setQuery('');
      setSelectedGwId('');
    }
  }, [orgSwitchNonce]);

  // Debounce search
  React.useEffect(() => {
    const t = window.setTimeout(() => setQuery(queryInput), 140);
    return () => window.clearTimeout(t);
  }, [queryInput]);

  // Persist to hash
  React.useEffect(() => {
    writeHashRoute(
      'canteen',
      {
        department: deptFilter || undefined,
        status: statusFilter || undefined,
        q: query || undefined,
        gateway: selectedGwId || undefined,
        list: mobileShowList ? '1' : undefined,
      },
      true,
    );
  }, [deptFilter, statusFilter, query, selectedGwId, mobileShowList]);

  // Modals state
  const [scanOpen, setScanOpen] = React.useState(false);
  const [scanRefreshKey, setScanRefreshKey] = React.useState(0);
  const [tempOpen, setTempOpen] = React.useState(false);
  const [diagOpen, setDiagOpen] = React.useState(false);
  const [gwSettingsOpen, setGwSettingsOpen] = React.useState(false);
  const [addFixedOpen, setAddFixedOpen] = React.useState(false);
  const [detailDeviceId, setDetailDeviceId] = React.useState<string | null>(null);
  const [settingsDevice, setSettingsDevice] = React.useState<Device | null>(null);
  const [nameDialog, setNameDialog] = React.useState<{ device: Device; mode: 'fix' | 'rename' } | null>(null);

  const deptMap = React.useMemo(() => new Map(departments.map((d) => [d.id, d])), [departments]);
  const orgDeptIds = React.useMemo(() => new Set(departments.map((d) => d.id)), [departments]);

  const filteredGateways = React.useMemo(() => {
    const allowedDepts = deptFilter ? collectDescendantDeptIds(deptFilter, departments) : null;
    const q = query.trim().toLowerCase();

    return gateways.filter((gw) => {
      if (orgDeptIds.size > 0 && gw.canteenId && !orgDeptIds.has(gw.canteenId) && gw.organizationId !== activeOrgId) {
        return false;
      }
      if (allowedDepts && (!gw.canteenId || !allowedDepts.has(gw.canteenId))) return false;
      const online = gw.status === 'online' || Boolean(gw.connected);
      if (statusFilter === 'online' && !online) return false;
      if (statusFilter === 'offline' && online) return false;
      if (q) {
        const matchGw = [gw.name, gw.gatewayId, gw.lanIp].some((v) => v && v.toLowerCase().includes(q));
        if (!matchGw) {
          const matchDev = devices.some(
            (d) =>
              d.gatewayId === gw.gatewayId &&
              [d.name, d.currentIp, d.httpTitle].some((v) => v && v.toLowerCase().includes(q)),
          );
          if (!matchDev) return false;
        }
      }
      return true;
    });
  }, [gateways, devices, departments, deptFilter, statusFilter, query, orgDeptIds, activeOrgId]);

  // Auto-select first gateway on desktop
  React.useEffect(() => {
    if (filteredGateways.length === 0) {
      if (selectedGwId) setSelectedGwId('');
      return;
    }
    const exists = filteredGateways.some((g) => g.gatewayId === selectedGwId);
    if (!exists) {
      const isWide = window.matchMedia('(min-width: 1024px)').matches;
      if (isWide || filteredGateways.length === 1) {
        setSelectedGwId(filteredGateways[0].gatewayId);
      } else {
        setSelectedGwId('');
      }
    }
  }, [filteredGateways, selectedGwId]);

  const activeGateway: Gateway | null =
    filteredGateways.find((g) => g.gatewayId === selectedGwId) || null;

  const resetFilters = () => {
    setDeptFilter('');
    setStatusFilter('');
    setQueryInput('');
    setQuery('');
  };

  const hasFilters = Boolean(deptFilter || statusFilter || queryInput);
  const showDetailOnMobile = Boolean(activeGateway) && !mobileShowList;

  return (
    <div className="mx-auto max-w-[1600px] space-y-4">
      {/* Filter Toolbar */}
      <Card className="p-3 sm:p-3.5">
        <div className="flex items-center gap-2">
          <div className="relative flex-1 min-w-0">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
            <Input
              type="search"
              value={queryInput}
              onChange={(e) => setQueryInput(e.target.value)}
              placeholder="搜索网关名称、ID、IP 或设备名…"
              className="h-9 pl-8 text-xs"
            />
          </div>
          <Button
            variant={mobileFiltersOpen || deptFilter || statusFilter ? 'secondary' : 'ghost'}
            size="sm"
            className="sm:hidden shrink-0"
            onClick={() => setMobileFiltersOpen((v) => !v)}
          >
            <Filter className="h-3.5 w-3.5" />
            筛选
          </Button>
          <div className="hidden sm:flex items-center gap-2 shrink-0">
            <RichSelect
              ariaLabel="按部门筛选"
              value={deptFilter}
              onValueChange={setDeptFilter}
              options={[
                { value: '', label: '全部部门' },
                ...departments.map((d) => ({ value: d.id, label: d.name })),
              ]}
              triggerClassName="w-auto min-w-[136px] max-w-[260px] h-9 text-xs whitespace-nowrap"
            />
            <Select
              aria-label="按状态筛选"
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value)}
              wrapperClassName="w-28"
              className="h-9 text-xs"
            >
              <option value="">全部状态</option>
              <option value="online">在线</option>
              <option value="offline">离线</option>
            </Select>
            {hasFilters && (
              <Button variant="ghost" size="sm" onClick={resetFilters}>
                <RotateCcw className="h-3.5 w-3.5" />
                重置
              </Button>
            )}
          </div>
        </div>

        {mobileFiltersOpen && (
          <div className="mt-3 grid grid-cols-2 gap-2 border-t border-[var(--border-subtle)] pt-3 sm:hidden">
            <RichSelect
              ariaLabel="按部门筛选"
              value={deptFilter}
              onValueChange={setDeptFilter}
              options={[
                { value: '', label: '全部部门' },
                ...departments.map((d) => ({ value: d.id, label: d.name })),
              ]}
              triggerClassName="h-9 text-xs"
            />
            <Select value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)} className="h-9 text-xs">
              <option value="">全部状态</option>
              <option value="online">在线</option>
              <option value="offline">离线</option>
            </Select>
            {hasFilters && (
              <Button variant="ghost" size="xs" className="col-span-2" onClick={resetFilters}>
                <RotateCcw className="h-3 w-3" />
                重置筛选
              </Button>
            )}
          </div>
        )}
      </Card>

      {/* Split-Pane Layout */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-[300px_1fr] xl:grid-cols-[320px_1fr] items-start">
        {/* Left Gateway List */}
        <Card className={cn('overflow-hidden lg:sticky lg:top-20', showDetailOnMobile && 'hidden lg:block')}>
          <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-2.5 text-xs">
            <span className="font-semibold text-[var(--text-primary)]">网关列表</span>
            <span className="tabular-mono text-[var(--text-muted)]">
              {filteredGateways.filter((g) => g.status === 'online' || g.connected).length} / {filteredGateways.length} 在线
            </span>
          </div>
          {filteredGateways.length === 0 ? (
            <EmptyState
              icon={<Server className="h-5 w-5" />}
              title="无匹配网关"
              description={hasFilters ? '请调整搜索词或筛选条件。' : '当前组织下尚未绑定网关。'}
            />
          ) : (
            <div className="max-h-[calc(100dvh-230px)] divide-y divide-[var(--border-subtle)] overflow-y-auto">
              {filteredGateways.map((gw) => {
                const online = gw.status === 'online' || Boolean(gw.connected);
                const selected = gw.gatewayId === selectedGwId;
                const dept = gw.canteenId ? deptMap.get(gw.canteenId) : null;
                const devCount = devices.filter((d) => d.gatewayId === gw.gatewayId && d.isFixed).length;
                return (
                  <button
                    key={gw.gatewayId}
                    type="button"
                    onClick={() => {
                      listScrollYRef.current = window.scrollY;
                      setSelectedGwId(gw.gatewayId);
                      setMobileShowList(false);
                    }}
                    className={cn(
                      'flex w-full flex-col gap-1.5 px-4 py-3 text-left transition-colors cursor-pointer focus-ring border-l-2',
                      selected
                        ? 'border-l-blue-600 bg-[var(--accent-soft)]/70'
                        : 'border-l-transparent hover:bg-[var(--bg-hover)]/60',
                    )}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="flex items-center gap-2 min-w-0">
                        <span
                          className={cn(
                            'h-2 w-2 shrink-0 rounded-full',
                            gw.meshPending ? 'bg-amber-500' : online ? 'bg-emerald-500' : 'bg-rose-500',
                          )}
                        />
                        <span className="truncate text-sm font-medium text-[var(--text-primary)]">
                          {gw.name || gw.gatewayId}
                        </span>
                      </span>
                      <Badge tone="neutral" className="tabular-mono shrink-0 text-[10px]">
                        {devCount}
                      </Badge>
                    </div>
                    <div className="flex items-center justify-between gap-2 pl-4 text-[11px] text-[var(--text-muted)]">
                      <span className="truncate">{dept?.name || '未分配部门'}</span>
                      <span className="tabular-mono shrink-0">{gw.lanIp?.split('/')[0] || '—'}</span>
                    </div>
                  </button>
                );
              })}
            </div>
          )}
        </Card>

        {/* Right Gateway Detail */}
        <div className={cn('min-w-0', !showDetailOnMobile && 'hidden lg:block')}>
          {activeGateway ? (
            <GatewayDetail
              key={activeGateway.gatewayId}
              gateway={activeGateway}
              devices={devices}
              onBackMobile={() => {
                setMobileShowList(true);
                window.requestAnimationFrame(() => {
                  window.scrollTo(0, listScrollYRef.current);
                });
              }}
              onOpenScan={() => setScanOpen(true)}
              onOpenTempAccess={() => setTempOpen(true)}
              onOpenDiagnostic={() => setDiagOpen(true)}
              onOpenGatewaySSHSettings={() => setGwSettingsOpen(true)}
              onOpenDeviceShare={(offline) => onOpenDeviceShare(activeGateway.gatewayId, offline)}
              onOpenAddFixed={() => setAddFixedOpen(true)}
              onOpenDeviceDetail={(id) => setDetailDeviceId(id)}
              onOpenDeviceSettings={(d) => setSettingsDevice(d)}
              onOpenDeviceName={(d, mode) => setNameDialog({ device: d, mode })}
              onRefreshDevices={refreshGatewaysAndDevices}
              scanRefreshKey={scanRefreshKey}
            />
          ) : (
            <Card>
              <EmptyState
                icon={<Server className="h-5 w-5" />}
                title="请选择一台网关"
                description="从左侧列表选择网关以查看在线状态、设备清单与远程运维操作。"
                className="py-20"
              />
            </Card>
          )}
        </div>
      </div>

      {/* Modals */}
      <ScanDialog
        open={scanOpen}
        gateway={activeGateway}
        onClose={() => setScanOpen(false)}
        onStarted={() => setScanRefreshKey((k) => k + 1)}
      />
      <TemporaryAccessDialog
        open={tempOpen}
        gateway={activeGateway}
        organizationId={activeOrgId}
        meshClients={meshClients}
        gateways={gateways}
        onClose={() => setTempOpen(false)}
      />
      <DiagnosticDialog
        open={diagOpen}
        gateway={activeGateway}
        isPlatformAdmin={isPlatformAdmin}
        meshClients={meshClients}
        gateways={gateways}
        onClose={() => setDiagOpen(false)}
      />
      <ServiceSSHSettingsDialog
        open={gwSettingsOpen}
        kind="gateway"
        targetId={activeGateway?.gatewayId || null}
        targetName={activeGateway?.name || activeGateway?.gatewayId}
        organizationId={activeOrgId}
        onClose={() => setGwSettingsOpen(false)}
        onSaved={() => void refreshGatewaysAndDevices()}
      />
      <AddFixedDeviceDialog
        open={addFixedOpen}
        gateway={activeGateway}
        onClose={() => setAddFixedOpen(false)}
        onSaved={() => void refreshGatewaysAndDevices()}
      />
      <DeviceDetailDialog
        open={Boolean(detailDeviceId)}
        deviceId={detailDeviceId}
        onClose={() => setDetailDeviceId(null)}
      />
      <ServiceSSHSettingsDialog
        open={Boolean(settingsDevice)}
        kind="device"
        targetId={settingsDevice?.id || null}
        targetName={settingsDevice?.name || settingsDevice?.currentIp}
        device={settingsDevice}
        organizationId={activeOrgId}
        onClose={() => setSettingsDevice(null)}
        onSaved={() => void refreshGatewaysAndDevices()}
      />
      <DeviceNameDialog
        open={Boolean(nameDialog)}
        mode={nameDialog?.mode || 'rename'}
        device={nameDialog?.device || null}
        onClose={() => setNameDialog(null)}
        onSaved={() => void refreshGatewaysAndDevices()}
      />
    </div>
  );
}
