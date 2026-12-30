import * as React from 'react';
import { Clock, ShieldAlert } from 'lucide-react';
import { auth } from '@/lib/auth';
import { formatCountdown } from '@/lib/time';
import { Button } from './Button';

export function IdleExpiryBanner() {
  const [now, setNow] = React.useState(Date.now());
  const [state, setState] = React.useState(() => auth.read());

  React.useEffect(() => {
    const unsub = auth.subscribe(setState);
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => {
      unsub();
      window.clearInterval(id);
    };
  }, []);

  if (!state.token || !state.expiresAt) return null;
  const expMs = Date.parse(state.expiresAt);
  if (Number.isNaN(expMs)) return null;

  const remainingSec = Math.max(0, Math.floor((expMs - now) / 1000));
  const warnMin = state.securitySettings?.warningMinutes || 5;
  if (remainingSec > warnMin * 60) return null;

  const absMs = state.absoluteExpiresAt ? Date.parse(state.absoluteExpiresAt) : NaN;
  const isAbsolute = !Number.isNaN(absMs) && absMs <= expMs + 1000;

  return (
    <div
      id="remoteOpsIdleNotice"
      role="alert"
      aria-live="assertive"
      className="fixed bottom-4 left-1/2 z-[75] flex w-[calc(100vw-2rem)] max-w-xl -translate-x-1/2 items-center justify-between gap-3 rounded-xl border border-amber-300 bg-amber-50/95 px-4 py-3 text-amber-950 shadow-xl backdrop-blur dark:border-amber-500/40 dark:bg-amber-950/90 dark:text-amber-100 pb-safe-bar"
    >
      <div className="flex items-start gap-2.5 min-w-0">
        {isAbsolute ? (
          <ShieldAlert className="h-4 w-4 shrink-0 mt-0.5 text-amber-600 dark:text-amber-400" />
        ) : (
          <Clock className="h-4 w-4 shrink-0 mt-0.5 text-amber-600 dark:text-amber-400" />
        )}
        <div className="min-w-0 text-xs leading-relaxed">
          {isAbsolute ? (
            <>
              <strong className="font-semibold">登录即将达到最长有效期</strong>，将在{' '}
              <span className="tabular-mono font-semibold">{formatCountdown(remainingSec)}</span> 后自动退出，请及时保存当前操作。
            </>
          ) : (
            <>
              <strong className="font-semibold">会话即将空闲超时</strong>，将在{' '}
              <span className="tabular-mono font-semibold">{formatCountdown(remainingSec)}</span> 后退出登录。
            </>
          )}
        </div>
      </div>
      {!isAbsolute && (
        <Button size="sm" variant="primary" onClick={() => void auth.activity(true)}>
          继续使用
        </Button>
      )}
    </div>
  );
}
