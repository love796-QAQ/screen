import { auth } from './auth';

interface HttpLikeError {
  status?: number;
  message?: string;
  name?: string;
  code?: string;
}

export function isSessionUnavailable(error: unknown): boolean {
  const e = error as HttpLikeError | null;
  const status = e?.status;
  if (!status || ![401, 403, 404, 410].includes(status)) return false;
  if (status === 404 && /file unavailable/i.test(e?.message || '')) return false;
  return true;
}

export function isTransientError(error: unknown): boolean {
  const e = error as HttpLikeError | null;
  if (typeof navigator !== 'undefined' && !navigator.onLine) return true;
  if (e?.name === 'TypeError') return true;
  if (e?.code === 'auth_unavailable') return true;
  if (typeof e?.status === 'number' && e.status >= 500) return true;
  return false;
}

export function isAutoReconnectEnabled(): boolean {
  return auth.read().securitySettings?.autoReconnect !== false;
}

export class SessionRetry {
  private timer: number | null = null;
  private delay = 1000;
  private readonly maxDelay = 15_000;

  reset() {
    this.cancel();
    this.delay = 1000;
  }

  cancel() {
    if (this.timer !== null) {
      window.clearTimeout(this.timer);
      this.timer = null;
    }
  }

  schedule(cb: () => void): boolean {
    if (this.timer !== null) return false;
    if (!isAutoReconnectEnabled()) return false;
    if (typeof navigator !== 'undefined' && !navigator.onLine) return false;
    const wait = this.delay;
    this.delay = Math.min(this.delay * 2, this.maxDelay);
    this.timer = window.setTimeout(() => {
      this.timer = null;
      cb();
    }, wait);
    return true;
  }
}
