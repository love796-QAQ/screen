import * as React from 'react';
import { ShieldAlert, ShieldCheck } from 'lucide-react';
import { apiJSON } from '@/lib/api';
import type { HostTrustInfo } from '@/types/api';
import { Dialog } from './Dialog';
import { Button } from './Button';
import { Badge } from './Primitives';
import { CopyButton } from './CopyButton';

export function formatHostTrustError(err: unknown): string {
  const msg = err instanceof Error ? err.message : String(err || '');
  if (/401|登录/.test(msg)) return '登录已失效，请重新登录。';
  if (/403|permission/i.test(msg)) return '当前账号无权确认 SSH 主机密钥。';
  if (/409|changed/i.test(msg)) return 'SSH 主机密钥已变更，请重新核对指纹后再确认。';
  return msg || 'SSH 主机信任校验失败';
}

export function HostTrustDialog({
  open,
  trust,
  confirming,
  error,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  trust: HostTrustInfo | null;
  confirming: boolean;
  error?: string;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const isChanged = trust?.state === 'changed';
  const canConfirm = trust?.canConfirm === true;

  return (
    <Dialog
      open={open}
      onClose={onCancel}
      dismissible={!confirming}
      size="md"
      title={
        <span className="flex items-center gap-2">
          {isChanged ? (
            <ShieldAlert className="h-5 w-5 text-rose-500" />
          ) : (
            <ShieldCheck className="h-5 w-5 text-amber-500" />
          )}
          <span>{isChanged ? 'SSH 主机密钥已变更' : '首次连接 · 核对 SSH 主机密钥'}</span>
        </span>
      }
      description={
        isChanged
          ? '远端主机的 SSH 公钥指纹与之前记录的不一致，可能存在重装系统或中间人风险，请仔细核对后再决定是否信任。'
          : '请核对目标主机的 SHA256 指纹，确认无误后将其加入受信任记录。'
      }
      footer={
        <>
          <Button variant="secondary" disabled={confirming} onClick={onCancel}>
            取消
          </Button>
          {canConfirm && (
            <Button variant={isChanged ? 'danger' : 'primary'} loading={confirming} onClick={onConfirm}>
              {isChanged ? '确认信任新密钥' : '信任此主机密钥'}
            </Button>
          )}
        </>
      }
    >
      {trust && (
        <div className="space-y-4">
          {error && (
            <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-300">
              {error}
            </div>
          )}

          {!canConfirm && (
            <div className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-950/40 dark:text-amber-200">
              当前账号为只读查看模式，无权确认或更新主机密钥，请联系有“管理主机信任”权限的管理员操作。
            </div>
          )}

          <div className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 p-3.5 space-y-2.5 text-xs">
            <div className="flex items-center justify-between gap-3">
              <span className="text-[var(--text-muted)] shrink-0">目标主机</span>
              <span className="tabular-mono font-medium text-[var(--text-primary)] break-all text-right">
                {trust.target || '—'}
              </span>
            </div>
            <div className="flex items-center justify-between gap-3">
              <span className="text-[var(--text-muted)] shrink-0">密钥类型</span>
              <Badge tone="neutral" className="tabular-mono">
                {trust.algorithm || '—'}
              </Badge>
            </div>
            {isChanged && trust.oldFingerprint && (
              <div className="space-y-1 border-t border-[var(--border-subtle)] pt-2.5">
                <span className="text-[var(--text-muted)]">原信任指纹</span>
                <div className="flex items-center justify-between gap-2 rounded-lg bg-[var(--bg-surface)] px-2.5 py-1.5 border border-[var(--border-subtle)]">
                  <code className="tabular-mono text-[11px] text-rose-600 dark:text-rose-400 break-all">
                    {trust.oldFingerprint}
                  </code>
                  <CopyButton value={trust.oldFingerprint} label="原指纹" size="xs" />
                </div>
              </div>
            )}
            <div className="space-y-1 border-t border-[var(--border-subtle)] pt-2.5">
              <span className="text-[var(--text-muted)]">{isChanged ? '新 SHA256 指纹' : 'SHA256 指纹'}</span>
              <div className="flex items-center justify-between gap-2 rounded-lg bg-[var(--bg-surface)] px-2.5 py-1.5 border border-[var(--border-subtle)]">
                <code className="tabular-mono text-[11px] text-[var(--text-primary)] break-all">
                  {trust.fingerprint || '—'}
                </code>
                {trust.fingerprint && <CopyButton value={trust.fingerprint} label="指纹" size="xs" />}
              </div>
            </div>
            {trust.publicKey && (
              <details className="pt-1">
                <summary className="cursor-pointer text-[11px] text-[var(--text-muted)] hover:text-[var(--text-primary)]">
                  查看完整公钥
                </summary>
                <pre className="mt-1.5 max-h-28 overflow-auto rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2 tabular-mono text-[10px] leading-4 text-[var(--text-secondary)] break-all whitespace-pre-wrap">
                  {trust.publicKey}
                </pre>
              </details>
            )}
          </div>
        </div>
      )}
    </Dialog>
  );
}

/**
 * Reusable controller hook for HostTrust gate (sessions) and settings (probe/confirm).
 */
export function useHostTrustController() {
  const [open, setOpen] = React.useState(false);
  const [trust, setTrust] = React.useState<HostTrustInfo | null>(null);
  const [confirming, setConfirming] = React.useState(false);
  const [error, setError] = React.useState('');

  const handlersRef = React.useRef<{
    resolve: (res: { ok: boolean; trust?: HostTrustInfo; reason?: string }) => void;
    mode: 'gate' | 'settings';
    sessionId?: string;
    endpoint?: string;
    currentTrust: HostTrustInfo | null;
  } | null>(null);

  const gate = React.useCallback(async (sessionId: string) => {
    const info = await apiJSON<HostTrustInfo>(
      `/api/v1/ssh-host-trust/sessions/${encodeURIComponent(sessionId)}`,
    );
    if (info.state === 'trusted') {
      return { ok: true, trust: info };
    }
    if (info.state !== 'untrusted' && info.state !== 'changed') {
      throw new Error(`未知的主机信任状态：${info.state || 'unknown'}`);
    }
    setTrust(info);
    setError('');
    setConfirming(false);
    setOpen(true);
    return new Promise<{ ok: boolean; trust?: HostTrustInfo; reason?: string }>((resolve) => {
      handlersRef.current = { resolve, mode: 'gate', sessionId, currentTrust: info };
    });
  }, []);

  const settings = React.useCallback(async (endpoint: string, expectedFingerprint = '') => {
    const probe = await apiJSON<HostTrustInfo>(endpoint, { method: 'POST', body: '{}' });
    const computedState: HostTrustInfo['state'] =
      expectedFingerprint && probe.fingerprint === expectedFingerprint
        ? 'trusted'
        : expectedFingerprint
          ? 'changed'
          : 'untrusted';
    const info: HostTrustInfo = {
      ...probe,
      state: computedState,
      oldFingerprint: expectedFingerprint || undefined,
    };
    setTrust(info);
    setError('');
    setConfirming(false);
    setOpen(true);
    return new Promise<{ ok: boolean; trust?: HostTrustInfo; reason?: string }>((resolve) => {
      handlersRef.current = { resolve, mode: 'settings', endpoint, currentTrust: info };
    });
  }, []);

  const onConfirm = React.useCallback(async () => {
    const ctx = handlersRef.current;
    if (!ctx || !ctx.currentTrust) return;
    setConfirming(true);
    setError('');
    try {
      if (ctx.mode === 'gate' && ctx.sessionId) {
        await apiJSON('/api/v1/ssh-host-trust/confirm', {
          method: 'POST',
          json: {
            sessionId: ctx.sessionId,
            publicKey: ctx.currentTrust.publicKey,
            expectedFingerprint: ctx.currentTrust.oldFingerprint || '',
          },
        });
        const verified = await apiJSON<HostTrustInfo>(
          `/api/v1/ssh-host-trust/sessions/${encodeURIComponent(ctx.sessionId)}`,
        );
        if (verified.state !== 'trusted') {
          ctx.currentTrust = verified;
          setTrust(verified);
          setError('主机密钥确认后状态仍未受信任，请重新核对。');
          return;
        }
        handlersRef.current = null;
        setOpen(false);
        ctx.resolve({ ok: true, trust: verified });
      } else if (ctx.mode === 'settings' && ctx.endpoint) {
        const res = await apiJSON<HostTrustInfo>(ctx.endpoint, {
          method: 'POST',
          json: {
            publicKey: ctx.currentTrust.publicKey,
            expectedFingerprint: ctx.currentTrust.oldFingerprint || '',
          },
        });
        handlersRef.current = null;
        setOpen(false);
        ctx.resolve({ ok: true, trust: res });
      }
    } catch (err) {
      const msg = formatHostTrustError(err);
      setError(msg);
      // On 409 / changed, re-fetch or re-probe
      if (/409|changed/i.test(err instanceof Error ? err.message : '')) {
        try {
          if (ctx.mode === 'gate' && ctx.sessionId) {
            const refreshed = await apiJSON<HostTrustInfo>(
              `/api/v1/ssh-host-trust/sessions/${encodeURIComponent(ctx.sessionId)}`,
            );
            ctx.currentTrust = refreshed;
            setTrust(refreshed);
          } else if (ctx.mode === 'settings' && ctx.endpoint) {
            const refreshed = await apiJSON<HostTrustInfo>(ctx.endpoint, { method: 'POST', body: '{}' });
            const nextInfo: HostTrustInfo = {
              ...refreshed,
              state: ctx.currentTrust.oldFingerprint ? 'changed' : 'untrusted',
              oldFingerprint: ctx.currentTrust.oldFingerprint,
            };
            ctx.currentTrust = nextInfo;
            setTrust(nextInfo);
          }
        } catch {
          // keep existing error
        }
      }
    } finally {
      setConfirming(false);
    }
  }, []);

  const onCancel = React.useCallback(() => {
    const ctx = handlersRef.current;
    handlersRef.current = null;
    setOpen(false);
    ctx?.resolve({ ok: false, reason: '已取消 SSH 主机密钥确认，未建立连接。' });
  }, []);

  const dialog = (
    <HostTrustDialog
      open={open}
      trust={trust}
      confirming={confirming}
      error={error}
      onConfirm={() => void onConfirm()}
      onCancel={onCancel}
    />
  );

  return { gate, settings, dialog };
}
