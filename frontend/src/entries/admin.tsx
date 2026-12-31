import * as React from 'react';
import { createRoot } from 'react-dom/client';
import '@/styles/globals.css';
import { QueryClientProvider } from '@tanstack/react-query';
import { queryClient } from '@/lib/query';
import { AuthProvider, useAuth } from '@/context/AuthContext';
import { OrgProvider, useOrg } from '@/context/OrgContext';
import { ToastProvider } from '@/context/ToastContext';
import { ConfirmProvider } from '@/context/ConfirmContext';
import { IdleExpiryBanner } from '@/components/ui/IdleExpiryBanner';
import { AppShell } from '@/components/layout/AppShell';
import { LoginPage } from '@/features/auth/LoginPage';
import { ChangePasswordDialog } from '@/features/auth/ChangePasswordDialog';
import { OverviewPage } from '@/features/overview/OverviewPage';
import { WorkspacePage } from '@/features/workspace/WorkspacePage';
import { AuditsPage } from '@/features/audits/AuditsPage';
import { SettingsPage } from '@/features/settings/SettingsPage';
import { PlatformPage } from '@/features/platform/PlatformPage';
import { MyClientsDialog } from '@/features/headscale/MyClientsDialog';
import { DeviceShareDialog } from '@/features/headscale/DeviceShareDialog';
import { consumeJoinHash, parseHashRoute, type TopView, writeHashRoute } from '@/lib/router';
import { Spinner } from '@/components/ui/Primitives';

function AdminApp() {
  const { identity, initializing, isPlatformAdmin } = useAuth();
  const { setActiveOrgId } = useOrg();
  const [joinAuthId, setJoinAuthId] = React.useState<string | null>(() => consumeJoinHash());
  const [route, setRoute] = React.useState(() => parseHashRoute(false));
  const [myClientsOpen, setMyClientsOpen] = React.useState(false);
  const [changePwdOpen, setChangePwdOpen] = React.useState(false);
  const [shareModal, setShareModal] = React.useState<{
    gateway?: string;
    offline?: boolean;
    client?: string;
    subnet?: string;
  } | null>(null);

  // Re-evaluate hash route once identity/platformAdmin is resolved
  React.useEffect(() => {
    if (!initializing && identity) {
      setRoute(parseHashRoute(isPlatformAdmin));
    }
  }, [initializing, identity, isPlatformAdmin]);

  // Listen for browser back/forward
  React.useEffect(() => {
    const onHash = () => {
      const next = parseHashRoute(isPlatformAdmin);
      const org = next.params.get('org');
      if (next.view === 'settings' && org) setActiveOrgId(org);
      setRoute(next);
    };
    window.addEventListener('hashchange', onHash);
    window.addEventListener('popstate', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
      window.removeEventListener('popstate', onHash);
    };
  }, [isPlatformAdmin, setActiveOrgId]);

  // Open join dialog automatically once authenticated via #join=...
  React.useEffect(() => {
    if (identity && joinAuthId) {
      setMyClientsOpen(true);
    }
  }, [identity, joinAuthId]);

  if (initializing) {
    return (
      <div className="flex min-h-dvh items-center justify-center bg-[var(--bg-canvas)] text-[var(--text-muted)]">
        <div className="flex items-center gap-2.5 text-sm">
          <Spinner className="h-5 w-5 text-blue-600" />
          <span>正在加载控制台…</span>
        </div>
      </div>
    );
  }

  if (!identity) {
    return <LoginPage />;
  }

  const navigate = (next: TopView, params?: Record<string, string | undefined>) => {
    const sp = new URLSearchParams();
    if (params) {
      for (const [k, v] of Object.entries(params)) {
        if (v) sp.set(k, v);
      }
    }
    setRoute({ view: next, params: sp });
    writeHashRoute(next, params, false);
  };

  return (
    <AppShell
      view={route.view}
      onNavigate={(v) => navigate(v)}
      onOpenMyClients={() => {
        setJoinAuthId(null);
        setMyClientsOpen(true);
      }}
      onOpenChangePassword={() => setChangePwdOpen(true)}
    >
      {route.view === 'overview' && (
        <OverviewPage
          onOpenWorkspace={(opts) => navigate('canteen', opts)}
          onOpenAudits={() => navigate('audits')}
        />
      )}
      {route.view === 'canteen' && (
        <WorkspacePage
          initialParams={route.params}
          onOpenDeviceShare={(gateway, offline) => setShareModal({ gateway, offline })}
        />
      )}
      {route.view === 'audits' && <AuditsPage />}
      {route.view === 'settings' && <SettingsPage initialTab={route.params.get('tab')} />}
      {route.view === 'platform' && isPlatformAdmin && (
        <PlatformPage
          initialTab={route.params.get('tab')}
          onOpenDeviceShare={(opts) => setShareModal(opts)}
        />
      )}

      <MyClientsDialog
        open={myClientsOpen}
        joinAuthId={joinAuthId}
        onClose={() => {
          setMyClientsOpen(false);
          setJoinAuthId(null);
        }}
      />
      <ChangePasswordDialog open={changePwdOpen} onClose={() => setChangePwdOpen(false)} />
      <DeviceShareDialog
        open={Boolean(shareModal)}
        gateway={shareModal?.gateway}
        offline={shareModal?.offline}
        client={shareModal?.client}
        subnet={shareModal?.subnet}
        onClose={() => setShareModal(null)}
      />
      <IdleExpiryBanner />
    </AppShell>
  );
}

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <QueryClientProvider client={queryClient}>
      <ToastProvider>
        <ConfirmProvider>
          <AuthProvider>
            <OrgProvider>
              <AdminApp />
            </OrgProvider>
          </AuthProvider>
        </ConfirmProvider>
      </ToastProvider>
    </QueryClientProvider>
  </React.StrictMode>,
);
