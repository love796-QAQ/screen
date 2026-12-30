import * as React from 'react';
import { Monitor, Network, ShieldCheck, Terminal, Sun, Moon, MonitorSmartphone } from 'lucide-react';
import { useAuth } from '@/context/AuthContext';
import { getErrorMessage } from '@/lib/api';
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
  const [mode, setMode] = React.useState<AppearanceMode>(() => getAppearance());
  const composingRef = React.useRef(false);
  const inFlightRef = React.useRef(false);

  React.useEffect(() => subscribeAppearance(setMode), []);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (composingRef.current || inFlightRef.current) return;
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
    } catch (err) {
      setError(getErrorMessage(err, '登录失败，请检查账号或密码'));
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
    <div className="relative flex min-h-dvh flex-col bg-[var(--bg-canvas)] lg:grid lg:grid-cols-[1.15fr_1fr]">
      {/* Theme switcher */}
      <div className="absolute right-4 top-4 z-10 flex items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)]/80 p-1 backdrop-blur">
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
              'flex h-7 w-7 items-center justify-center rounded-md transition-colors cursor-pointer',
              mode === item.key
                ? 'bg-blue-600 text-white'
                : 'text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
            )}
          >
            {item.icon}
          </button>
        ))}
      </div>

      {/* Left brand panel (desktop) */}
      <div className="hidden lg:flex flex-col justify-between bg-slate-950 p-12 text-slate-100 relative overflow-hidden">
        <div
          className="pointer-events-none absolute inset-0 opacity-40"
          style={{
            backgroundImage:
              'radial-gradient(circle at 20% 20%, rgba(37,99,235,0.45), transparent 45%), radial-gradient(circle at 80% 85%, rgba(16,185,129,0.22), transparent 40%)',
          }}
        />
        <div
          className="pointer-events-none absolute inset-0 opacity-[0.06]"
          style={{
            backgroundImage:
              'linear-gradient(to right, #fff 1px, transparent 1px), linear-gradient(to bottom, #fff 1px, transparent 1px)',
            backgroundSize: '40px 40px',
          }}
        />
        <div className="relative z-10 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-blue-600 shadow-lg shadow-blue-600/30">
            <Monitor className="h-5 w-5 text-white" />
          </div>
          <div>
            <div className="text-base font-semibold tracking-tight">大屏远程运维平台</div>
            <div className="text-xs text-slate-400">Screen Remote Operations Console</div>
          </div>
        </div>

        <div className="relative z-10 max-w-md space-y-6">
          <h1 className="text-3xl font-semibold leading-tight tracking-tight text-white">
            集中管控边缘网关、大屏终端与内网服务
          </h1>
          <p className="text-sm leading-relaxed text-slate-400">
            通过同源加密会话与零信任组网，为多组织、多部门提供安全可控的 SSH、SFTP、Web 代理、设备分享与全链路审计能力。
          </p>
          <div className="grid grid-cols-1 gap-3 pt-2">
            {[
              { icon: <Terminal className="h-4 w-4 text-blue-400" />, title: '即时远程终端与文件管理', desc: '内置主机密钥指纹核验与断线自动恢复' },
              { icon: <Network className="h-4 w-4 text-emerald-400" />, title: 'Headscale 组网与 4via6', desc: '客户端审批、子网路由授权与临时设备分享' },
              { icon: <ShieldCheck className="h-4 w-4 text-violet-400" />, title: '细粒度组织 RBAC 与审计', desc: '按部门与动作控制访问边界，全程可追溯' },
            ].map((feat) => (
              <div
                key={feat.title}
                className="flex items-start gap-3 rounded-xl border border-slate-800/80 bg-slate-900/50 p-3.5 backdrop-blur-xs"
              >
                <div className="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-slate-800/80">
                  {feat.icon}
                </div>
                <div>
                  <div className="text-sm font-medium text-slate-100">{feat.title}</div>
                  <div className="mt-0.5 text-xs text-slate-400">{feat.desc}</div>
                </div>
              </div>
            ))}
          </div>
        </div>

        <div className="relative z-10 text-xs text-slate-500">
          安全提示：请勿在公共设备上勾选保存密码或长时间离开控制台。
        </div>
      </div>

      {/* Right login form */}
      <div className="flex flex-1 items-center justify-center p-6 sm:p-10">
        <div className="w-full max-w-sm space-y-6">
          <div className="flex items-center gap-3 lg:hidden">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-blue-600 text-white shadow-md">
              <Monitor className="h-5 w-5" />
            </div>
            <div>
              <div className="text-base font-semibold text-[var(--text-primary)]">大屏远程运维平台</div>
              <div className="text-xs text-[var(--text-muted)]">管理端控制台</div>
            </div>
          </div>

          <div className="space-y-1.5">
            <h2 className="text-2xl font-semibold tracking-tight text-[var(--text-primary)]">登录控制台</h2>
            <p className="text-sm text-[var(--text-muted)]">使用您的运维或管理员账号访问平台</p>
          </div>

          {(error || (authState.reason && authState.reason !== 'missing' && authState.message)) && (
            <div
              role="alert"
              className={cn(
                'rounded-xl border px-3.5 py-2.5 text-xs leading-relaxed',
                error
                  ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300'
                  : 'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-500/30 dark:bg-amber-950/40 dark:text-amber-200',
              )}
            >
              {error || authState.message}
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
                className="h-10"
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
                className="h-10"
              />
            </Field>
            <Button type="submit" variant="primary" loading={submitting} className="h-10 w-full text-sm">
              {submitting ? '正在验证...' : '登录'}
            </Button>
          </form>

          <p className="text-center text-xs text-[var(--text-muted)]">
            会话基于同源安全 Cookie 维护，支持多标签页状态同步
          </p>
        </div>
      </div>
    </div>
  );
}
