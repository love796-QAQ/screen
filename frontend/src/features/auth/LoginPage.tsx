import * as React from 'react';
import { Monitor, Moon, MonitorSmartphone, Sun } from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { getErrorMessage } from '@/lib/api';
import { AuthError } from '@/lib/auth';
import { getAppearance, setAppearance, subscribeAppearance, type AppearanceMode } from '@/lib/appearance';
import { Button } from '@/components/ui/Button';
import { Field, Input } from '@/components/ui/FormControls';
import { cn } from '@/lib/cn';

export function LoginPage() {
  const { login, authState } = useAuth();
  const [username, setUsername] = React.useState('');
  const [password, setPassword] = React.useState('');
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState('');
  const [retryAfterSeconds, setRetryAfterSeconds] = React.useState(0);
  const [mode, setMode] = React.useState<AppearanceMode>(() => getAppearance());
  const composingRef = React.useRef(false);
  const inFlightRef = React.useRef(false);

  React.useEffect(() => subscribeAppearance(setMode), []);

  const isRateLimited = retryAfterSeconds > 0;
  React.useEffect(() => {
    if (!isRateLimited) return;
    const timer = window.setInterval(() => {
      setRetryAfterSeconds((prev) => (prev <= 1 ? 0 : prev - 1));
    }, 1000);
    return () => window.clearInterval(timer);
  }, [isRateLimited]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (composingRef.current || inFlightRef.current || retryAfterSeconds > 0) return;
    const u = username.trim();
    if (!u || !password) {
      setError('请输入账号和密码');
      return;
    }
    inFlightRef.current = true;
    setSubmitting(true);
    setError('');
    try {
      await login(u, password);
      setPassword('');
      setRetryAfterSeconds(0);
    } catch (err) {
      if (err instanceof AuthError && err.status === 429) {
        const waitSec = err.retryAfter && err.retryAfter > 0 ? err.retryAfter : 0;
        setRetryAfterSeconds(waitSec);
        setError(getErrorMessage(err, '登录尝试过于频繁，请稍后重试'));
      } else {
        setError(getErrorMessage(err, '登录失败，请检查账号或密码'));
      }
    } finally {
      inFlightRef.current = false;
      setSubmitting(false);
    }
  };

  const cycleMode = (next: AppearanceMode) => {
    setMode(next);
    setAppearance(next);
  };

  return (
    <div className="relative flex min-h-dvh flex-col items-center justify-center overflow-hidden bg-[var(--bg-canvas)] p-5 sm:p-8">
      {/* Subtle ambient glow + dot grid */}
      <div
        aria-hidden="true"
        className="pointer-events-none fixed inset-0 opacity-70 dark:opacity-50"
        style={{
          backgroundImage:
            'radial-gradient(640px circle at 20% 15%, rgba(0,113,227,0.12), transparent 55%), radial-gradient(560px circle at 82% 85%, rgba(16,185,129,0.09), transparent 55%)',
        }}
      />
      <div
        aria-hidden="true"
        className="pointer-events-none fixed inset-0 opacity-[0.35] dark:opacity-[0.18]"
        style={{
          backgroundImage: 'radial-gradient(currentColor 0.75px, transparent 0.75px)',
          backgroundSize: '24px 24px',
          color: 'var(--border-strong)',
        }}
      />

      {/* Floating Theme Switcher */}
      <div className="fixed right-4 top-4 z-10 flex items-center gap-0.5 rounded-full border border-[var(--border-subtle)] glass-bar p-1 shadow-xs">
        {(
          [
            { key: 'light', icon: <Sun className="h-3.5 w-3.5" />, label: '浅色' },
            { key: 'auto', icon: <MonitorSmartphone className="h-3.5 w-3.5" />, label: '系统' },
            { key: 'dark', icon: <Moon className="h-3.5 w-3.5" />, label: '深色' },
          ] as const
        ).map((item) => (
          <button
            key={item.key}
            type="button"
            title={item.label}
            aria-label={`切换为${item.label}主题`}
            aria-pressed={mode === item.key}
            onClick={() => cycleMode(item.key)}
            className={cn(
              'flex h-7 w-7 items-center justify-center rounded-full transition-all cursor-pointer focus-ring',
              mode === item.key
                ? 'bg-[#111113] text-white dark:bg-[#f5f5f7] dark:text-[#09090b]'
                : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]',
            )}
          >
            {item.icon}
          </button>
        ))}
      </div>

      {/* Centered Glass Card */}
      <div className="relative z-10 w-full max-w-[400px] rounded-3xl border border-[var(--border-subtle)] glass-popover p-7 sm:p-9 space-y-6 animate-dialog-in">
        <div className="flex flex-col items-center text-center space-y-3">
          <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-[#111113] text-white shadow-md dark:bg-[#f5f5f7] dark:text-[#09090b]">
            <Monitor className="h-6 w-6" />
          </div>
          <div className="space-y-1">
            <h1 className="text-xl font-semibold tracking-[-0.025em] text-[var(--text-primary)]">
              大屏远程运维平台
            </h1>
            <p className="text-xs text-[var(--text-muted)]">
              使用您的运维或管理员账号登录控制台
            </p>
          </div>
        </div>

        {(error || (authState.reason && authState.reason !== 'missing' && authState.message)) && (
          <div
            role="alert"
            className={cn(
              'rounded-2xl border px-3.5 py-2.5 text-xs leading-relaxed',
              error
                ? 'border-rose-500/25 bg-rose-500/10 text-rose-700 dark:text-rose-300'
                : 'border-amber-500/25 bg-amber-500/10 text-amber-800 dark:text-amber-200',
            )}
          >
            {error
              ? retryAfterSeconds > 0
                ? `${error}（请等待 ${retryAfterSeconds} 秒后重试）`
                : error
              : authState.message}
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-4">
          <Field label="账号" required>
            <Input
              id="username"
              name="username"
              autoComplete="username"
              placeholder="请输入用户名"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              onCompositionStart={() => {
                composingRef.current = true;
              }}
              onCompositionEnd={() => {
                composingRef.current = false;
              }}
              disabled={submitting}
              className="h-11"
              autoFocus
            />
          </Field>
          <Field label="密码" required>
            <Input
              id="password"
              name="password"
              type="password"
              autoComplete="current-password"
              placeholder="请输入密码"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              onCompositionStart={() => {
                composingRef.current = true;
              }}
              onCompositionEnd={() => {
                composingRef.current = false;
              }}
              disabled={submitting}
              className="h-11"
            />
          </Field>
          <Button
            type="submit"
            variant="primary"
            loading={submitting}
            disabled={retryAfterSeconds > 0}
            className="h-11 w-full text-sm"
          >
            {submitting
              ? '正在验证...'
              : retryAfterSeconds > 0
                ? `请等待 ${retryAfterSeconds} 秒后重试`
                : '登录'}
          </Button>
        </form>

        <p className="text-center text-[11px] text-[var(--text-muted)]">
          同源安全 Cookie 会话 · 支持多标签页实时同步
        </p>
      </div>
    </div>
  );
}
