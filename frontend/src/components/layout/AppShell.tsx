import * as React from 'react';
import {
  Activity,
  Building2,
  ChevronDown,
  KeyRound,
  Laptop,
  LayoutDashboard,
  LogOut,
  Menu,
  Monitor,
  MonitorSmartphone,
  Moon,
  RefreshCw,
  ScrollText,
  Server,
  Settings,
  ShieldCheck,
  Sun,
  X,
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
  const { organizations, activeOrgId, activeOrg, setActiveOrgId, myRoleLabel, refreshAll, loading } = useOrg();
  const [mobileMenuOpen, setMobileMenuOpen] = React.useState(false);
  const [profileOpen, setProfileOpen] = React.useState(false);
  const [mode, setMode] = React.useState<AppearanceMode>(() => getAppearance());
  const profileRef = React.useRef<HTMLDivElement>(null);

  React.useEffect(() => subscribeAppearance(setMode), []);

  React.useEffect(() => {
    if (!profileOpen) return;
    const onDown = (e: MouseEvent) => {
      if (!profileRef.current?.contains(e.target as Node)) setProfileOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setProfileOpen(false);
    };
    window.addEventListener('mousedown', onDown);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('mousedown', onDown);
      window.removeEventListener('keydown', onKey);
    };
  }, [profileOpen]);

  const visibleNav = NAV_ITEMS.filter((item) => !item.platformOnly || isPlatformAdmin);
  const currentNav = visibleNav.find((n) => n.key === view) || visibleNav[0];

  const handleAppearance = (next: AppearanceMode) => {
    setMode(next);
    setAppearance(next);
  };

  const userInitial = (identity?.username || 'U').slice(0, 1).toUpperCase();

  return (
    <div className="flex min-h-dvh w-full bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      {/* Desktop Sidebar */}
      <aside className="hidden lg:flex lg:w-60 lg:shrink-0 lg:flex-col lg:border-r lg:border-[var(--border-subtle)] lg:bg-[var(--bg-sidebar)] lg:sticky lg:top-0 lg:h-dvh">
        <div className="flex h-14 items-center gap-2.5 px-4 border-b border-[var(--border-subtle)]">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-blue-600 text-white shadow-sm">
            <Monitor className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <div className="truncate text-sm font-semibold tracking-tight">大屏运维平台</div>
            <div className="truncate text-[10px] text-[var(--text-muted)]">Remote Ops Console</div>
          </div>
        </div>

        <nav className="flex-1 overflow-y-auto px-3 py-4 space-y-1">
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
                    'flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm font-medium transition-colors cursor-pointer focus-ring',
                    active
                      ? 'bg-[var(--accent-soft)] text-blue-700 dark:text-blue-400'
                      : 'text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
                  )}
                >
                  <span className={cn('shrink-0', active ? 'text-blue-600 dark:text-blue-400' : 'text-[var(--text-muted)]')}>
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
                        'flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm font-medium transition-colors cursor-pointer focus-ring',
                        active
                          ? 'bg-[var(--accent-soft)] text-blue-700 dark:text-blue-400'
                          : 'text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
                      )}
                    >
                      <span className={cn('shrink-0', active ? 'text-blue-600 dark:text-blue-400' : 'text-[var(--text-muted)]')}>
                        {item.icon}
                      </span>
                      <span className="truncate">{item.label}</span>
                    </button>
                  );
                })}
            </>
          )}
        </nav>

        <div className="border-t border-[var(--border-subtle)] p-3">
          <button
            type="button"
            onClick={onOpenMyClients}
            className="flex w-full items-center gap-2.5 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2 text-xs font-medium text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] cursor-pointer focus-ring"
          >
            <Laptop className="h-3.5 w-3.5 text-blue-500 shrink-0" />
            <span className="truncate">我的组网客户端</span>
          </button>
          <div className="mt-2.5 flex items-center justify-between px-1 text-[11px] text-[var(--text-muted)]">
            <span className="inline-flex items-center gap-1.5">
              <Activity className="h-3 w-3 text-emerald-500" />
              Cookie 会话安全
            </span>
          </div>
        </div>
      </aside>

      {/* Mobile Drawer */}
      {mobileMenuOpen && (
        <div className="fixed inset-0 z-50 flex lg:hidden">
          <div
            className="fixed inset-0 bg-slate-950/50 backdrop-blur-[1px] animate-fade-in"
            onClick={() => setMobileMenuOpen(false)}
          />
          <div className="relative z-10 flex w-64 max-w-[80vw] flex-col bg-[var(--bg-sidebar)] border-r border-[var(--border-subtle)] shadow-2xl">
            <div className="flex h-14 items-center justify-between px-4 border-b border-[var(--border-subtle)]">
              <div className="flex items-center gap-2.5">
                <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-blue-600 text-white">
                  <Monitor className="h-4 w-4" />
                </div>
                <span className="text-sm font-semibold">大屏运维平台</span>
              </div>
              <button
                type="button"
                onClick={() => setMobileMenuOpen(false)}
                className="flex h-7 w-7 items-center justify-center rounded-lg text-[var(--text-muted)] hover:bg-[var(--bg-hover)]"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <nav className="flex-1 overflow-y-auto p-3 space-y-1">
              {visibleNav.map((item) => {
                const active = view === item.key;
                return (
                  <button
                    key={item.key}
                    type="button"
                    onClick={() => {
                      onNavigate(item.key);
                      setMobileMenuOpen(false);
                    }}
                    className={cn(
                      'flex w-full items-center gap-2.5 rounded-lg px-3 py-2.5 text-sm font-medium transition-colors',
                      active
                        ? 'bg-[var(--accent-soft)] text-blue-700 dark:text-blue-400'
                        : 'text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]',
                    )}
                  >
                    {item.icon}
                    <span>{item.label}</span>
                  </button>
                );
              })}
            </nav>
            <div className="border-t border-[var(--border-subtle)] p-3 pb-safe">
              <button
                type="button"
                onClick={() => {
                  setMobileMenuOpen(false);
                  onOpenMyClients();
                }}
                className="flex w-full items-center gap-2.5 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2 text-xs font-medium text-[var(--text-secondary)]"
              >
                <Laptop className="h-3.5 w-3.5 text-blue-500" />
                <span>我的组网客户端</span>
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Main Column */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Topbar */}
        <header className="sticky top-0 z-30 flex h-14 sm:h-16 items-center justify-between gap-2 sm:gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)]/85 px-3 sm:px-4 backdrop-blur-md lg:px-6 pt-safe">
          <div className="flex min-w-0 items-center gap-2">
            <button
              type="button"
              onClick={() => setMobileMenuOpen(true)}
              aria-label="打开菜单"
              className="flex h-11 w-11 shrink-0 items-center justify-center rounded-lg text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] lg:hidden cursor-pointer focus-ring"
            >
              <Menu className="h-5 w-5" />
            </button>
            <h1 className="truncate text-sm font-semibold text-[var(--text-primary)] sm:text-base">
              {currentNav.label}
            </h1>
          </div>

          <div className="flex items-center gap-1.5 sm:gap-2 shrink-0">
            {/* Global organization switcher (hidden on platform view) */}
            {view !== 'platform' && organizations.length > 0 && (
              <div className="flex items-center gap-1.5 min-w-0">
                <Building2 className="hidden sm:block h-4 w-4 text-[var(--text-muted)] shrink-0" />
                {organizations.length > 1 ? (
                  <RichSelect
                    ariaLabel="切换组织"
                    value={activeOrgId}
                    onValueChange={setActiveOrgId}
                    options={organizations.map((org) => ({ value: org.id, label: org.name }))}
                    triggerClassName="h-11 sm:h-10 w-[132px] sm:w-[220px] text-xs font-medium"
                  />
                ) : (
                  <span className="inline-flex h-11 sm:h-10 items-center max-w-[140px] sm:max-w-[220px] truncate rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 text-xs font-medium text-[var(--text-secondary)]">
                    {activeOrg?.name || organizations[0].name}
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
              className="inline-flex h-11 w-11 sm:h-10 sm:w-10 shrink-0 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-50 cursor-pointer focus-ring"
            >
              <RefreshCw className={cn('h-5 w-5', loading && 'animate-spin')} />
            </button>

            {/* Account Menu */}
            <div ref={profileRef} className="relative">
              <button
                type="button"
                aria-label="账号菜单"
                onClick={() => setProfileOpen((v) => !v)}
                aria-expanded={profileOpen}
                className="inline-flex h-11 w-11 sm:h-10 sm:w-10 md:w-auto md:px-2.5 shrink-0 items-center justify-center gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-xs font-medium text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-hover)] cursor-pointer focus-ring"
              >
                <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-blue-600/15 text-xs font-semibold text-blue-700 dark:bg-blue-500/20 dark:text-blue-300">
                  {userInitial}
                </span>
                <span className="hidden md:inline max-w-[140px] truncate">
                  {identity?.username}
                  {myRoleLabel ? ` · ${myRoleLabel}` : ''}
                </span>
                <ChevronDown className="hidden md:block h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
              </button>

              {profileOpen && (
                <div className="absolute right-0 mt-1.5 w-60 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-1.5 shadow-xl animate-dialog-in z-50">
                  <div className="border-b border-[var(--border-subtle)] px-2.5 py-2 mb-1">
                    <div className="truncate text-sm font-semibold text-[var(--text-primary)]">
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
                            'flex items-center justify-center gap-1 rounded-md py-1 text-[11px] font-medium transition-colors cursor-pointer',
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

                  <div className="my-1 h-px bg-[var(--border-subtle)]" />

                  <button
                    type="button"
                    onClick={() => {
                      setProfileOpen(false);
                      onOpenMyClients();
                    }}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-hover)] cursor-pointer"
                  >
                    <Laptop className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                    我的客户端
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setProfileOpen(false);
                      onOpenChangePassword();
                    }}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-hover)] cursor-pointer"
                  >
                    <KeyRound className="h-3.5 w-3.5 text-[var(--text-muted)]" />
                    修改密码
                  </button>
                  <div className="my-1 h-px bg-[var(--border-subtle)]" />
                  <button
                    type="button"
                    onClick={() => {
                      setProfileOpen(false);
                      void logout();
                    }}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-xs font-medium text-rose-600 dark:text-rose-400 hover:bg-rose-50 dark:hover:bg-rose-950/40 cursor-pointer"
                  >
                    <LogOut className="h-3.5 w-3.5" />
                    退出登录
                  </button>
                </div>
              )}
            </div>
          </div>
        </header>

        {/* Page Body */}
        <main className="flex-1 min-w-0 p-4 pb-20 lg:p-6 lg:pb-8">{children}</main>

        {/* Mobile Bottom Tab Bar */}
        <nav
          aria-label="主导航"
          className="fixed inset-x-0 bottom-0 z-30 flex items-center justify-around border-t border-[var(--border-subtle)] bg-[var(--bg-surface)]/95 backdrop-blur-md lg:hidden pb-safe-bar"
        >
          {visibleNav.map((item) => {
            const active = view === item.key;
            return (
              <button
                key={item.key}
                type="button"
                onClick={() => onNavigate(item.key)}
                className={cn(
                  'flex flex-1 flex-col items-center justify-center gap-1 py-2 text-[10px] font-medium transition-colors',
                  active ? 'text-blue-600 dark:text-blue-400' : 'text-[var(--text-muted)]',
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
