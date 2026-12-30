import * as React from 'react';
import { auth, type AuthState } from '@/lib/auth';
import { apiJSON } from '@/lib/api';
import { queryClient } from '@/lib/query';
import type { AuthIdentity } from '@/types/api';

interface AuthContextValue {
  authState: AuthState;
  identity: AuthIdentity | null;
  initializing: boolean;
  isPlatformAdmin: boolean;
  isLegacyAdmin: boolean;
  login: (username: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
  refreshIdentity: () => Promise<AuthIdentity | null>;
}

const AuthContext = React.createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [authState, setAuthState] = React.useState<AuthState>(() => auth.read());
  const [identity, setIdentity] = React.useState<AuthIdentity | null>(null);
  const [initializing, setInitializing] = React.useState(true);

  const loadIdentity = React.useCallback(async (): Promise<AuthIdentity | null> => {
    const data = await apiJSON<AuthIdentity>('/api/v1/auth/me');
    if (!data || !['admin', 'operator'].includes(data.role)) {
      throw new Error('无效的用户角色信息');
    }
    auth.setToken(data);
    setIdentity(data);
    return data;
  }, []);

  React.useEffect(() => {
    const unsub = auth.subscribe((next) => {
      setAuthState(next);
      if (!next.token) {
        setIdentity(null);
        queryClient.clear();
      }
    });
    return unsub;
  }, []);

  React.useEffect(() => {
    let active = true;
    (async () => {
      try {
        const restored = await auth.restore();
        if (restored && active) {
          await loadIdentity();
        }
      } catch {
        // Leave logged out if unreachable or 401
      } finally {
        if (active) setInitializing(false);
      }
    })();
    return () => {
      active = false;
    };
  }, [loadIdentity]);

  const login = React.useCallback(
    async (username: string, password: string) => {
      const res = await apiJSON<Partial<AuthIdentity>>('/api/v1/auth/login', {
        method: 'POST',
        json: { username, password },
      });
      auth.setToken(res);
      await loadIdentity();
    },
    [loadIdentity],
  );

  const logout = React.useCallback(async () => {
    await auth.logout();
    setIdentity(null);
    queryClient.clear();
  }, []);

  const value = React.useMemo<AuthContextValue>(
    () => ({
      authState,
      identity,
      initializing,
      isPlatformAdmin: Boolean(identity?.platformAdmin && authState.token),
      isLegacyAdmin: Boolean(identity?.role === 'admin' && authState.token),
      login,
      logout,
      refreshIdentity: loadIdentity,
    }),
    [authState, identity, initializing, login, logout, loadIdentity],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = React.useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used within AuthProvider');
  return ctx;
}
