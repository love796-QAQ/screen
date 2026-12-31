import * as React from 'react';
import { FolderTree, KeyRound, Shield, Trash2, Users } from 'lucide-react';
import { Tabs, type TabItem } from '@/components/ui/Tabs';
import { Card, Spinner } from '@/components/ui/Primitives';
import { useOrg } from '@/context/OrgContext';
import { SETTINGS_TABS, type SettingsTab, writeHashRoute } from '@/lib/router';
import { DepartmentsTab } from './DepartmentsTab';
import { MembersTab } from './MembersTab';
import { RolesTab } from './RolesTab';
import { SshIdentitiesTab } from './SshIdentitiesTab';
import { OrgTrashTab } from './OrgTrashTab';

const TAB_ITEMS: TabItem<SettingsTab>[] = [
  { key: 'organization', label: '部门管理', shortLabel: '部门', icon: <FolderTree className="h-4 w-4" /> },
  { key: 'members', label: '组织成员', shortLabel: '成员', icon: <Users className="h-4 w-4" /> },
  { key: 'roles', label: '角色与权限', shortLabel: '角色', icon: <Shield className="h-4 w-4" /> },
  { key: 'identities', label: 'SSH 身份库', shortLabel: 'SSH身份', icon: <KeyRound className="h-4 w-4" /> },
  { key: 'trash', label: '组织回收站', shortLabel: '回收站', icon: <Trash2 className="h-4 w-4" /> },
];

export function SettingsPage({ initialTab }: { initialTab?: string | null }) {
  const { activeOrgId, canGrant, roleLoading, initialLoading } = useOrg();
  const canManageOrg = canGrant('organization.manage');
  const canReadIdentities = canGrant('ssh.identity.read') || canGrant('ssh.identity.manage');
  const visibleTabs = React.useMemo(
    () =>
      TAB_ITEMS.filter((item) => {
        if (item.key === 'identities') return canReadIdentities;
        return canManageOrg;
      }),
    [canManageOrg, canReadIdentities],
  );
  const [tab, setTab] = React.useState<SettingsTab>(() =>
    initialTab && SETTINGS_TABS.includes(initialTab as SettingsTab) ? (initialTab as SettingsTab) : 'organization',
  );

  React.useEffect(() => {
    if (initialTab && SETTINGS_TABS.includes(initialTab as SettingsTab)) {
      setTab(initialTab as SettingsTab);
    }
  }, [initialTab]);

  const currentTab = visibleTabs.some((item) => item.key === tab) ? tab : visibleTabs[0]?.key;

  React.useEffect(() => {
    // Keep the requested org in the URL until the directory has resolved it.
    if (!activeOrgId || !currentTab) return;
    writeHashRoute('settings', { tab: currentTab, org: activeOrgId }, true);
  }, [currentTab, activeOrgId]);

  if ((!activeOrgId && initialLoading) || (!currentTab && roleLoading)) {
    return (
      <div className="mx-auto max-w-[1440px]">
        <Card>
          <div className="flex items-center justify-center gap-2 px-5 py-8 text-xs text-[var(--text-muted)]">
            <Spinner className="h-4 w-4 text-blue-600" />
            <span>正在加载权限信息…</span>
          </div>
        </Card>
      </div>
    );
  }

  if (!activeOrgId || !currentTab) {
    return (
      <div className="mx-auto max-w-[1440px]">
        <Card>
          <p className="px-5 py-8 text-center text-xs text-[var(--text-muted)]">
            {activeOrgId ? '当前角色没有组织管理权限。' : '暂无可用组织。'}
          </p>
        </Card>
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-[1440px] space-y-5">
      <Tabs items={visibleTabs} value={currentTab} onChange={setTab} />
      <React.Fragment key={activeOrgId}>
        {currentTab === 'organization' && <DepartmentsTab />}
        {currentTab === 'members' && <MembersTab />}
        {currentTab === 'roles' && <RolesTab />}
        {currentTab === 'identities' && <SshIdentitiesTab />}
        {currentTab === 'trash' && <OrgTrashTab />}
      </React.Fragment>
    </div>
  );
}
