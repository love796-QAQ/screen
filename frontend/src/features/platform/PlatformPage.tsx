import * as React from 'react';
import { Building2, Network, Package, Server, Shield, ShieldCheck, Trash2 } from 'lucide-react';
import { Tabs, type TabItem } from '@/components/ui/Tabs';
import { PLATFORM_TABS, type PlatformTab, writeHashRoute } from '@/lib/router';
import { OrganizationsTab } from './OrganizationsTab';
import { PlatformAdminsTab } from './PlatformAdminsTab';
import { PlatformGatewaysTab } from './PlatformGatewaysTab';
import { VersionsTab } from './VersionsTab';
import { SecurityTab } from './SecurityTab';
import { PlatformTrashTab } from './PlatformTrashTab';
import { NetworkSettingsTab } from '@/features/headscale/NetworkSettingsTab';

const TAB_ITEMS: TabItem<PlatformTab>[] = [
  { key: 'platformOrganizations', label: '组织管理', shortLabel: '组织', icon: <Building2 className="h-4 w-4" /> },
  { key: 'platformAdmins', label: '管理员', shortLabel: '管理员', icon: <ShieldCheck className="h-4 w-4" /> },
  { key: 'platformGateways', label: '网关管理', shortLabel: '网关', icon: <Server className="h-4 w-4" /> },
  { key: 'platformVersions', label: '版本管理', shortLabel: '版本', icon: <Package className="h-4 w-4" /> },
  { key: 'platformHeadscale', label: '组网管理', shortLabel: '组网', icon: <Network className="h-4 w-4" /> },
  { key: 'platformSecurity', label: '安全设置', shortLabel: '安全', icon: <Shield className="h-4 w-4" /> },
  { key: 'platformTrash', label: '平台回收站', shortLabel: '回收站', icon: <Trash2 className="h-4 w-4" /> },
];

export function PlatformPage({
  initialTab,
  onOpenDeviceShare,
}: {
  initialTab?: string | null;
  onOpenDeviceShare: (opts: { gateway?: string; offline?: boolean; client?: string; subnet?: string }) => void;
}) {
  const [tab, setTab] = React.useState<PlatformTab>(() =>
    initialTab && PLATFORM_TABS.includes(initialTab as PlatformTab)
      ? (initialTab as PlatformTab)
      : 'platformOrganizations',
  );

  React.useEffect(() => {
    if (initialTab && PLATFORM_TABS.includes(initialTab as PlatformTab)) {
      setTab(initialTab as PlatformTab);
    }
  }, [initialTab]);

  React.useEffect(() => {
    writeHashRoute('platform', { tab }, true);
  }, [tab]);

  return (
    <div className="mx-auto max-w-[1440px] space-y-5">
      <Tabs items={TAB_ITEMS} value={tab} onChange={setTab} />
      {tab === 'platformOrganizations' && <OrganizationsTab />}
      {tab === 'platformAdmins' && <PlatformAdminsTab />}
      {tab === 'platformGateways' && <PlatformGatewaysTab />}
      {tab === 'platformVersions' && <VersionsTab />}
      {tab === 'platformHeadscale' && <NetworkSettingsTab onOpenDeviceShare={onOpenDeviceShare} />}
      {tab === 'platformSecurity' && <SecurityTab />}
      {tab === 'platformTrash' && <PlatformTrashTab />}
    </div>
  );
}
