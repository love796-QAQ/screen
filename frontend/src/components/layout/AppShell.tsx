import * as React from 'react';
import * as DropdownMenuPrimitive from '@radix-ui/react-dropdown-menu';
import {
  Activity,
  Building2,
  ChevronDown,
  KeyRound,
  Laptop,
  LayoutDashboard,
  LogOut,
  Monitor,
  MonitorSmartphone,
  Moon,
  RefreshCw,
  ScrollText,
  Server,
  Settings,
  ShieldCheck,
  Sun,
} from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { useOrg } from '@/context/OrgContext';
import { getAppearance, setAppearance, subscribeAppearance, type AppearanceMode } from '@/lib/appearance';
import type { TopView } from '@/lib/router';
import { cn } from '@/lib/cn';
import { RichSelect } from '@/components/ui/FormControls';

interface NavItem {
  key: TopView;
  label: string;
  shortLabel: string;
  icon: React.ReactNode;
  platformOnly?: boolean;
}

const NAV_ITEMS: NavItem[] = [
  { key: 'overview', label: '运行概览', shortLabel: '概览', icon: <LayoutDashboard className="h-4 w-4" /> },
  { key: 'canteen', label: '运维工作台', shortLabel: '工作台', icon: <Server className="h-4 w-4" /> },
  { key: 'audits', label: '操作审计', shortLabel: '审计', icon: <ScrollText className="h-4 w-4" /> },
  { key: 'settings', label: '组织设置', shortLabel: '组织', icon: <Settings className="h-4 w-4" /> },
  {
    key: 'platform',
    label: '平台设置',
    shortLabel: '平台',
    icon: <ShieldCheck className="h-4 w-4" />,
    platformOnly: true,
  },
];

export function AppShell({
  view,
  onNavigate,
  onOpenMyClients,
  onOpenChangePassword,
  children,
}: {
  view: TopView;
  onNavigate: (next: TopView) => void;
  onOpenMyClients: () => void;
  onOpenChangePassword: () => void;
  children: React.ReactNode;
}) {
  const { identity, isPlatformAdmin, logout } = useAuth();
  const { organizations, activeOrgId, activeOrg, setActiveOrgId, myRoleLabel, refreshAll, loading, canGrant, roleLoading } = useOrg();
  const [mode, setMode] = React.useState<AppearanceMode>(() => getAppearance());

  React.useEffect(() => subscribeAppearance(setMode), []);

  const canOpenSettings =
    canGrant('organization.manage') || canGrant('ssh.identity.read') || canGrant('ssh.identity.manage');
  const visibleNav = NAV_ITEMS.filter((item) => {
    if (item.platformOnly) return isPlatformAdmin;
    if (item.key === 'settings') return canOpenSettings || (roleLoading && view === 'settings');
    return true;
  });
  const currentNav = visibleNav.find((n) => n.key === view) || visibleNav[0];

  const handleAppearance = (next: AppearanceMode) => {
    setMode(next);
    setAppearance(next);
  };

  const userInitial = (identity?.username || 'U').slice(0, 1).toUpperCase();
  const accountTitle = `${identity?.username || ''}${myRoleLabel ? ` · ${myRoleLabel}` : ''}`;

  return (
    <div className="flex min-h-dvh w-full bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      {/* Desktop Sidebar (blends cleanly into canvas) */}
      <aside className="hidden lg:flex lg:w-60 lg:shrink-0 lg:flex-col lg:border-r lg:border-[var(--border-subtle)] lg:bg-[var(--bg-sidebar)] lg:sticky lg:top-0 lg:h-dvh">
        <div className="flex h-16 items-center gap-2.5 px-4">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-xl bg-[#111113] text-white shadow-sm dark:bg-[#f5f5f7] dark:text-[#09090b]">
            <Monitor className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <div className="truncate text-sm font-semibold tracking-tight">大屏运维平台</div>
            <div className="truncate text-[10px] text-[var(--text-muted)]">Remote Ops Console</div>
          </div>
        </div>

        <nav className="flex-1 overflow-y-auto px-3 py-3 space-y-1">
          <div className="px-2.5 pb-1.5 text-[10px] font-semibold uppercase tracking-wider text-[var(--text-muted)]">
            控制台
          </div>
          {visibleNav
            .filter((n) => !n.platformOnly)
            .map((item) => {
              const active = view === item.key;
              return (
                <button
                  key={item.key}
                  type="button"
                  onClick={() => onNavigate(item.key)}
                  className={cn(
                    'flex w-full items-center gap-2.5 rounded-xl px-3 py-2 text-sm font-medium transition-all duration-150 cursor-pointer focus-ring',
                    active
                      ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-[var(--shadow-card)] border border-[var(--border-subtle)]'
                      : 'border border-transparent text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
                  )}
                >
                  <span className={cn('shrink-0', active ? 'text-[var(--text-primary)]' : 'text-[var(--text-muted)]')}>
                    {item.icon}
                  </span>
                  <span className="truncate">{item.label}</span>
                </button>
              );
            })}

          {isPlatformAdmin && (
            <>
              <div className="px-2.5 pb-1.5 pt-5 text-[10px] font-semibold uppercase tracking-wider text-[var(--text-muted)]">
                系统
              </div>
              {visibleNav
                .filter((n) => n.platformOnly)
                .map((item) => {
                  const active = view === item.key;
                  return (
                    <button
                      key={item.key}
                      type="button"
                      onClick={() => onNavigate(item.key)}
                      className={cn(
                        'flex w-full items-center gap-2.5 rounded-xl px-3 py-2 text-sm font-medium transition-all duration-150 cursor-pointer focus-ring',
                        active
                          ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-[var(--shadow-card)] border border-[var(--border-subtle)]'
                          : 'border border-transparent text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
                      )}
                    >
                      <span className={cn('shrink-0', active ? 'text-[var(--text-primary)]' : 'text-[var(--text-muted)]')}>
                        {item.icon}
                      </span>
                      <span className="truncate">{item.label}</span>
                    </button>
                  );
                })}
            </>
          )}
        </nav>

        <div className="p-3">
          <button
            type="button"
            onClick={onOpenMyClients}
            className="flex w-full items-center gap-2.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2.5 text-xs font-medium text-[var(--text-secondary)] shadow-[var(--shadow-card)] transition-colors hover:text-[var(--text-primary)] cursor-pointer focus-ring"
          >
            <Laptop className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
            <span className="truncate">我的组网客户端</span>
          </button>
          <div className="mt-2.5 flex items-center justify-between px-1.5 text-[11px] text-[var(--text-muted)]">
            <span className="inline-flex items-center gap-1.5">
              <Activity className="h-3 w-3 text-emerald-500" />
              Cookie 会话安全
            </span>
          </div>
        </div>
      </aside>

      {/* Main Column */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Topbar (frosted glass bar) */}
        <header className="sticky top-0 z-30 flex h-14 sm:h-16 items-center justify-between gap-2 sm:gap-3 border-b border-[var(--border-subtle)] glass-bar px-3 sm:px-4 lg:px-6 pt-safe">
          <div className="flex min-w-0 items-center gap-2 shrink-0">
            <h1 className="whitespace-nowrap text-[15px] font-semibold tracking-[-0.02em] text-[var(--text-primary)] sm:text-base">
              {currentNav.label}
            </h1>
          </div>

          <div className="flex flex-1 min-w-0 items-center justify-end gap-1.5 sm:gap-2">
            {/* Global organization switcher (hidden on platform view) */}
            {view !== 'platform' && organizations.length > 0 && (
              <div className="flex min-w-0 items-center gap-1.5">
                <Building2 className="hidden sm:block h-4 w-4 text-[var(--text-muted)] shrink-0" aria-hidden="true" />
                {organizations.length > 1 ? (
                  <RichSelect
                    ariaLabel="切换组织"
                    value={activeOrgId}
                    onValueChange={setActiveOrgId}
                    options={organizations.map((org) => ({ value: org.id, label: org.name }))}
                    triggerClassName="h-10 w-auto max-w-full sm:max-w-[340px] px-2.5 sm:px-3 text-xs font-medium whitespace-nowrap"
                  />
                ) : (
                  <span
                    title={activeOrg?.name || organizations[0].name}
                    className="inline-flex h-10 min-w-0 max-w-full sm:max-w-[340px] items-center rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 sm:px-3 text-xs font-medium text-[var(--text-secondary)]"
                  >
                    <span className="truncate whitespace-nowrap">{activeOrg?.name || organizations[0].name}</span>
                  </span>
                )}
              </div>
            )}

            <button
              type="button"
              title="刷新数据"
              aria-label="刷新数据"
              onClick={() => void refreshAll()}
              disabled={loading}
              className="inline-flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] shadow-[0_1px_2px_rgba(0,0,0,0.03)] transition-all hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] active:scale-[0.96] disabled:opacity-50 cursor-pointer focus-ring"
            >
              <RefreshCw className={cn('h-4.5 w-4.5', loading && 'animate-spin')} />
            </button>

            {/* Account Menu (Radix DropdownMenu) */}
            <DropdownMenuPrimitive.Root>
              <DropdownMenuPrimitive.Trigger asChild>
                <button
                  type="button"
                  title={accountTitle}
                  aria-label="账号菜单"
                  className="inline-flex h-10 w-10 md:w-auto md:max-w-[220px] md:px-2.5 shrink-0 items-center justify-center gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-xs font-medium text-[var(--text-primary)] shadow-[0_1px_2px_rgba(0,0,0,0.03)] transition-all hover:bg-[var(--bg-hover)] active:scale-[0.98] cursor-pointer focus-ring"
                >
                  <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-lg bg-[#111113] text-[11px] font-semibold text-white dark:bg-[#f5f5f7] dark:text-[#09090b]">
                    {userInitial}
                  </span>
                  <span className="hidden md:inline min-w-0 truncate">
                    {accountTitle}
                  </span>
                  <ChevronDown className="hidden md:block h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
                </button>
              </DropdownMenuPrimitive.Trigger>
              <DropdownMenuPrimitive.Portal>
                <DropdownMenuPrimitive.Content
                  align="end"
                  sideOffset={6}
                  collisionPadding={8}
                  className="z-50 w-60 max-w-[calc(100vw-16px)] rounded-2xl border border-[var(--border-subtle)] glass-popover p-1.5 animate-dialog-in focus:outline-none"
                >
                  <div className="border-b border-[var(--border-subtle)] px-2.5 py-2 mb-1">
                    <div className="truncate text-sm font-semibold text-[var(--text-primary)]" title={identity?.username}>
                      {identity?.username}
                    </div>
                    <div className="truncate text-[11px] text-[var(--text-muted)]">
                      {isPlatformAdmin ? '平台管理员' : myRoleLabel || '运维人员'}
                    </div>
                  </div>

                  <div className="px-2.5 py-1.5">
                    <div className="mb-1.5 text-[11px] font-medium text-[var(--text-muted)]">外观主题</div>
                    <div className="grid grid-cols-3 gap-1 rounded-lg bg-[var(--bg-surface-subtle)] p-0.5">
                      {(
                        [
                          { key: 'auto', label: '系统', icon: <MonitorSmartphone className="h-3 w-3" /> },
                          { key: 'light', label: '浅色', icon: <Sun className="h-3 w-3" /> },
                          { key: 'dark', label: '深色', icon: <Moon className="h-3 w-3" /> },
                        ] as const
                      ).map((opt) => (
                        <button
                          key={opt.key}
                          type="button"
                          aria-pressed={mode === opt.key}
                          onClick={() => handleAppearance(opt.key)}
                          className={cn(
                            'flex items-center justify-center gap-1 rounded-md py-1.5 text-[11px] font-medium transition-colors cursor-pointer focus-ring',
                            mode === opt.key
                              ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-xs'
                              : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]',
                          )}
                        >
                          {opt.icon}
                          <span>{opt.label}</span>
                        </button>
                      ))}
                    </div>
                  </div>

                  <DropdownMenuPrimitive.Separator className="my-1 h-px bg-[var(--border-subtle)]" />

                  <DropdownMenuPrimitive.Item
                    onSelect={() => onOpenMyClients()}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium text-[var(--text-primary)] outline-none data-[highlighted]:bg-[var(--bg-hover)] cursor-pointer"
                  >
                    <Laptop className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                    我的客户端
                  </DropdownMenuPrimitive.Item>
                  <DropdownMenuPrimitive.Item
                    onSelect={() => onOpenChangePassword()}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium text-[var(--text-primary)] outline-none data-[highlighted]:bg-[var(--bg-hover)] cursor-pointer"
                  >
                    <KeyRound className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                    修改密码
                  </DropdownMenuPrimitive.Item>

                  <DropdownMenuPrimitive.Separator className="my-1 h-px bg-[var(--border-subtle)]" />

                  <DropdownMenuPrimitive.Item
                    onSelect={() => void logout()}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium text-rose-600 dark:text-rose-400 outline-none data-[highlighted]:bg-rose-50 dark:data-[highlighted]:bg-rose-950/40 cursor-pointer"
                  >
                    <LogOut className="h-3.5 w-3.5" />
                    退出登录
                  </DropdownMenuPrimitive.Item>
                </DropdownMenuPrimitive.Content>
              </DropdownMenuPrimitive.Portal>
            </DropdownMenuPrimitive.Root>
          </div>
        </header>

        {/* Page Body */}
        <main className="flex-1 min-w-0 p-3.5 pb-24 sm:p-5 sm:pb-24 lg:p-6 lg:pb-10">{children}</main>

        {/* Mobile Floating Glass Dock */}
        <nav
          aria-label="主导航"
          className="fixed inset-x-3 bottom-0 z-30 mb-[max(0.6rem,env(safe-area-inset-bottom))] flex items-center justify-around gap-1 rounded-2xl border border-[var(--border-subtle)] glass-bar p-1 shadow-[var(--shadow-float)] lg:hidden"
        >
          {visibleNav.map((item) => {
            const active = view === item.key;
            return (
              <button
                key={item.key}
                type="button"
                aria-current={active ? 'page' : undefined}
                onClick={() => onNavigate(item.key)}
                className={cn(
                  'flex min-h-[48px] flex-1 flex-col items-center justify-center gap-0.5 rounded-xl py-1.5 text-[10px] font-medium transition-all duration-150 active:scale-[0.95] cursor-pointer focus-ring',
                  active
                    ? 'bg-[var(--accent-soft)] text-[var(--text-primary)] font-semibold'
                    : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]',
                )}
              >
                {item.icon}
                <span>{item.shortLabel}</span>
              </button>
            );
          })}
        </nav>
      </div>
    </div>
  );
}
