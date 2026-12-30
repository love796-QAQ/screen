import * as React from 'react';
import { FolderTree, KeyRound, Shield, Trash2, Users } from 'lucide-react';
import { Tabs, type TabItem } from '@/components/ui/Tabs';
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
  const { activeOrgId } = useOrg();
  const [tab, setTab] = React.useState<SettingsTab>(() =>
    initialTab && SETTINGS_TABS.includes(initialTab as SettingsTab) ? (initialTab as SettingsTab) : 'organization',
  );

  React.useEffect(() => {
    if (initialTab && SETTINGS_TABS.includes(initialTab as SettingsTab)) {
      setTab(initialTab as SettingsTab);
    }
  }, [initialTab]);

  React.useEffect(() => {
    writeHashRoute('settings', { tab, org: activeOrgId || undefined }, true);
  }, [tab, activeOrgId]);

  return (
    <div className="mx-auto max-w-[1440px] space-y-5">
      <Tabs items={TAB_ITEMS} value={tab} onChange={setTab} />
      {tab === 'organization' && <DepartmentsTab />}
      {tab === 'members' && <MembersTab />}
      {tab === 'roles' && <RolesTab />}
      {tab === 'identities' && <SshIdentitiesTab />}
      {tab === 'trash' && <OrgTrashTab />}
    </div>
  );
}
