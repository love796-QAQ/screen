import type { SecuritySettings } from '@/types/api';

export interface AuthState {
  token: string;
  username?: string;
  role?: 'admin' | 'operator' | string;
  platformAdmin?: boolean;
  expiresAt?: string;
  absoluteExpiresAt?: string;
  securitySettings?: Partial<SecuritySettings>;
  reason: string;
  message: string;
}

const REASON_MESSAGES: Record<string, string> = {
  missing: '请先登录',
  expired: '登录已到期，请重新登录',
  unauthorized: '登录已失效，请重新登录',
  changed: '登录状态已更改，请重新操作',
  logout: '已退出登录',
};

const ACTIVITY_EVENTS = ['pointerdown', 'keydown', 'touchstart', 'wheel', 'paste'] as const;
const ACTIVITY_THROTTLE_MS = 45_000;

type Listener = (state: AuthState) => void;

class AuthError extends Error {
  status?: number;
  code?: string;
  retryAfter?: number;
  constructor(message: string, status?: number, code?: string, retryAfter?: number) {
    super(message);
    this.name = 'AuthError';
    this.status = status;
    this.code = code;
    this.retryAfter = retryAfter;
  }
}

class AuthManager {
  private tokenValue = '';
  private meta: Partial<AuthState> = {};
  private reason = '';
  private listeners = new Set<Listener>();
  private channel: BroadcastChannel | null = null;
  private lastActivitySent = 0;
  private expiryTimer: number | null = null;
  private activityInstalled = false;

  constructor() {
    if (typeof window !== 'undefined' && typeof BroadcastChannel !== 'undefined') {
      try {
        this.channel = new BroadcastChannel('remote-ops-auth');
        this.channel.onmessage = (e) => {
          const data = e.data;
          if (!data || typeof data !== 'object') return;
          if (data.type === 'logout') {
            this.clearLocal('logout');
          } else if (data.type === 'expiry' && data.expiresAt && this.tokenValue) {
            const incoming = Date.parse(String(data.expiresAt));
            const current = this.meta.expiresAt ? Date.parse(this.meta.expiresAt) : 0;
            if (!Number.isNaN(incoming) && incoming > current) {
              this.meta.expiresAt = String(data.expiresAt);
              this.scheduleExpiryCheck();
              this.emit();
            }
          }
        };
      } catch {
        // BroadcastChannel unavailable
      }
    }
    this.installActivityListeners();
  }

  private installActivityListeners() {
    if (this.activityInstalled || typeof window === 'undefined') return;
    this.activityInstalled = true;
    const handler = (e: Event) => {
      if (!e.isTrusted || !this.tokenValue) return;
      const target = e.target as HTMLElement | null;
      if (target?.closest?.('#remoteOpsIdleNotice')) return;
      void this.activity(false);
    };
    ACTIVITY_EVENTS.forEach((evt) => {
      window.addEventListener(evt, handler, { passive: true, capture: true });
    });
  }

  private emit() {
    const snap = this.read();
    this.listeners.forEach((fn) => fn(snap));
  }

  private scheduleExpiryCheck() {
    if (this.expiryTimer !== null) {
      window.clearTimeout(this.expiryTimer);
      this.expiryTimer = null;
    }
    if (!this.tokenValue || !this.meta.expiresAt) return;
    const ms = Date.parse(this.meta.expiresAt) - Date.now();
    if (Number.isNaN(ms)) return;
    if (ms <= 0) {
      this.expiryTimer = window.setTimeout(() => void this.confirmExpiry(), 0);
      return;
    }
    // Check right when it expires (capped to 24h for setTimeout safety)
    this.expiryTimer = window.setTimeout(() => void this.confirmExpiry(), Math.min(ms + 500, 86_400_000));
  }

  private async confirmExpiry() {
    if (!this.tokenValue) return;
    try {
      await this.restore();
    } catch (err: unknown) {
      const code = (err as { code?: string })?.code;
      if (code === 'auth_unavailable' && this.tokenValue) {
        this.expiryTimer = window.setTimeout(() => void this.confirmExpiry(), 15_000);
      }
    }
  }

  token(): string {
    return this.tokenValue;
  }

  requireToken(): string {
    if (!this.tokenValue) {
      throw new AuthError('请先登录', 401);
    }
    return this.tokenValue;
  }

  read(): AuthState {
    return {
      token: this.tokenValue,
      username: this.meta.username,
      role: this.meta.role,
      platformAdmin: this.meta.platformAdmin,
      expiresAt: this.meta.expiresAt,
      absoluteExpiresAt: this.meta.absoluteExpiresAt,
      securitySettings: this.meta.securitySettings,
      reason: this.reason,
      message: REASON_MESSAGES[this.reason] || '',
    };
  }

  subscribe(fn: Listener): () => void {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  }

  setToken(meta: Partial<AuthState> & { username?: string }) {
    this.tokenValue = 'cookie-session';
    this.reason = '';
    this.meta = {
      ...this.meta,
      username: meta.username ?? this.meta.username,
      role: meta.role ?? this.meta.role,
      platformAdmin: meta.platformAdmin ?? this.meta.platformAdmin,
      expiresAt: meta.expiresAt ?? this.meta.expiresAt,
      absoluteExpiresAt: meta.absoluteExpiresAt ?? this.meta.absoluteExpiresAt,
      securitySettings: meta.securitySettings ?? this.meta.securitySettings,
    };
    this.scheduleExpiryCheck();
    this.emit();
  }

  private clearLocal(reason = 'logout') {
    this.tokenValue = '';
    this.meta = {};
    this.reason = reason;
    if (this.expiryTimer !== null) {
      window.clearTimeout(this.expiryTimer);
      this.expiryTimer = null;
    }
    this.emit();
  }

  clear(reason = 'logout') {
    this.clearLocal(reason);
  }

  async logout(): Promise<void> {
    this.clearLocal('logout');
    try {
      this.channel?.postMessage({ type: 'logout' });
    } catch {
      // ignore
    }
    try {
      const res = await fetch(this.authenticatedURL('/api/v1/auth/logout'), {
        method: 'POST',
        credentials: 'same-origin',
        cache: 'no-store',
      });
      if (!res.ok && res.status !== 401) {
        // ignore logout errors after clearing local state
      }
    } catch {
      // ignore
    }
  }

  authenticatedURL(path: string, websocket = false): string {
    const url = new URL(path, window.location.href);
    if (url.origin !== window.location.origin) {
      throw new Error('Cross-origin authentication is not allowed');
    }
    if (websocket) {
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
    }
    return url.toString();
  }

  async request(url: string, options: RequestInit = {}): Promise<Response> {
    const target = this.authenticatedURL(url, false);
    const res = await fetch(target, {
      ...options,
      credentials: 'same-origin',
      cache: 'no-store',
    });
    if (!res.ok) {
      let text = '';
      try {
        text = (await res.text()).trim();
      } catch {
        text = '';
      }
      let errorCode: string | undefined;
      // Parse JSON { code, error } while preserving plain-text error fallback
      if (text.startsWith('{')) {
        try {
          const parsed = JSON.parse(text) as { code?: string; error?: string; message?: string };
          if (parsed.code) errorCode = String(parsed.code);
          if (parsed.error || parsed.message) {
            text = String(parsed.error || parsed.message);
          }
        } catch {
          // keep raw text
        }
      }
      let retryAfter: number | undefined;
      if (res.status === 429) {
        const rawHeader = res.headers.get('Retry-After')?.trim();
        if (rawHeader && /^\d+$/.test(rawHeader)) {
          retryAfter = Math.max(1, Number.parseInt(rawHeader, 10));
        }
      }
      if (res.status === 401) {
        this.clearLocal('unauthorized');
      }
      throw new AuthError(text || `请求失败 (${res.status})`, res.status, errorCode, retryAfter);
    }
    return res;
  }

  async json<T = unknown>(url: string, options: RequestInit = {}): Promise<T> {
    const headers = new Headers(options.headers);
    if (options.body && typeof options.body === 'string' && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
    const res = await this.request(url, { ...options, headers });
    if (res.status === 204) return {} as T;
    const text = await res.text();
    if (!text) return {} as T;
    return JSON.parse(text) as T;
  }

  async restore(): Promise<AuthState | null> {
    let res: Response;
    try {
      res = await fetch(this.authenticatedURL('/api/v1/auth/me'), {
        credentials: 'same-origin',
        cache: 'no-store',
      });
    } catch {
      throw new AuthError('网络暂不可用，无法验证登录状态', undefined, 'auth_unavailable');
    }
    if (res.status === 401) {
      this.clearLocal(this.tokenValue ? 'expired' : 'missing');
      return null;
    }
    if (!res.ok) {
      if (res.status >= 500) {
        throw new AuthError('服务暂不可用，无法验证登录状态', res.status, 'auth_unavailable');
      }
      this.clearLocal('unauthorized');
      return null;
    }
    const data = (await res.json()) as Partial<AuthState>;
    this.setToken(data);
    return this.read();
  }

  async activity(explicit = false): Promise<void> {
    if (!this.tokenValue) return;
    const now = Date.now();
    if (!explicit && now - this.lastActivitySent < ACTIVITY_THROTTLE_MS) return;
    this.lastActivitySent = now;
    try {
      const res = await fetch(this.authenticatedURL('/api/v1/auth/activity'), {
        method: 'POST',
        credentials: 'same-origin',
        cache: 'no-store',
      });
      if (res.status === 401) {
        this.clearLocal('expired');
        return;
      }
      if (!res.ok) return;
      const data = (await res.json().catch(() => ({}))) as Partial<AuthState>;
      if (data.expiresAt || data.absoluteExpiresAt || data.securitySettings) {
        this.meta = {
          ...this.meta,
          ...(data.expiresAt ? { expiresAt: data.expiresAt } : {}),
          ...(data.absoluteExpiresAt ? { absoluteExpiresAt: data.absoluteExpiresAt } : {}),
          ...(data.securitySettings ? { securitySettings: data.securitySettings } : {}),
        };
        if (data.expiresAt) {
          try {
            this.channel?.postMessage({ type: 'expiry', expiresAt: data.expiresAt });
          } catch {
            // ignore
          }
        }
        this.scheduleExpiryCheck();
        this.emit();
      }
    } catch {
      // ignore transient heartbeat failures
    }
  }
}

export const auth = new AuthManager();
export { AuthError };
