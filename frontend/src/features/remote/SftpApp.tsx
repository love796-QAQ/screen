import * as React from 'react';
import {
  ArrowUp,
  ChevronRight,
  Download,
  Edit3,
  File,
  Folder,
  FolderPlus,
  HardDrive,
  Package,
  Power,
  RefreshCw,
  Trash2,
  Upload,
} from 'lucide-react';
import { auth } from '@/lib/auth';
import { getAppearance, subscribeAppearance } from '@/lib/appearance';
import { isAutoReconnectEnabled, isSessionUnavailable, isTransientError, SessionRetry } from '@/lib/session-retry';
import { formatBytes, formatDateTime } from '@/lib/time';
import type { SftpEntry } from '@/types/api';
import { Button } from '@/components/ui/Button';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Dialog } from '@/components/ui/Dialog';
import { Checkbox, Field, Input } from '@/components/ui/FormControls';
import { formatHostTrustError, useHostTrustController } from '@/components/ui/HostTrustDialog';
import { IdleExpiryBanner } from '@/components/ui/IdleExpiryBanner';
import { cn } from '@/lib/cn';

function joinPath(folder: string, name: string): string {
  if (!folder || folder === '/') return `/${name}`;
  return `${folder.replace(/\/+$/, '')}/${name}`;
}

function parentPath(path: string): string {
  const clean = path.replace(/\/+$/, '');
  if (!clean || clean === '/') return '/';
  const idx = clean.lastIndexOf('/');
  return idx <= 0 ? '/' : clean.slice(0, idx);
}

export function SftpApp() {
  const sessionId = React.useMemo(() => new URLSearchParams(window.location.search).get('session') || '', []);
  const storageKey = `remote-ops-sftp-path:${sessionId}`;
  const hostTrust = useHostTrustController();

  const retryRef = React.useRef(new SessionRetry());
  const attachIdRef = React.useRef('');
  const sessionClosedRef = React.useRef(false);
  const stoppedRef = React.useRef(false);
  const suspendedRef = React.useRef(false);
  const lastActivityRef = React.useRef(0);
  const loadGenRef = React.useRef(0);
  const fileInputRef = React.useRef<HTMLInputElement>(null);

  const [target, setTarget] = React.useState('SFTP');
  const [connState, setConnState] = React.useState<'connecting' | 'connected' | 'reconnecting' | 'stopped'>('connecting');
  const [connText, setConnText] = React.useState('正在连接…');
  const [notice, setNotice] = React.useState<{ tone: 'info' | 'error' | 'success'; text: string } | null>(null);

  const initialPath = (() => {
    try {
      return sessionStorage.getItem(storageKey) || '/tmp';
    } catch {
      return '/tmp';
    }
  })();
  const uploadFolderRef = React.useRef(initialPath);
  const [pathInput, setPathInput] = React.useState(initialPath);
  // Start from the remembered directory so the first listing matches the path
  // shown in the address bar after a reconnect/reload.
  const [loadedPath, setLoadedPath] = React.useState(initialPath);
  const [entries, setEntries] = React.useState<SftpEntry[]>([]);
  const [selected, setSelected] = React.useState<Set<string>>(new Set());
  const [busy, setBusy] = React.useState(false);

  const [nameModal, setNameModal] = React.useState<{ mode: 'mkdir' | 'rename'; entry?: SftpEntry } | null>(null);
  const [nameDraft, setNameDraft] = React.useState('');
  const [removeTargets, setRemoveTargets] = React.useState<SftpEntry[] | null>(null);

  const base = `/api/v1/sessions/${encodeURIComponent(sessionId)}`;

  React.useEffect(() => {
    getAppearance();
    return subscribeAppearance(() => {});
  }, []);

  // Hidden download iframe error listener
  React.useEffect(() => {
    const onLoad = (e: Event) => {
      const el = e.target as HTMLIFrameElement | null;
      if (!el || el.tagName !== 'IFRAME') return;
      if (el.id !== 'sftpFileDownload' && el.id !== 'sftpZipDownload') return;
      try {
        const text = (el.contentDocument?.body?.innerText || '').trim();
        if (text) {
          setNotice({ tone: 'error', text: `下载失败：${text.slice(0, 240)}` });
        }
      } catch {
        // ignore cross-origin
      }
    };
    document.addEventListener('load', onLoad, true);
    return () => document.removeEventListener('load', onLoad, true);
  }, []);

  const detach = React.useCallback(() => {
    const attId = attachIdRef.current;
    attachIdRef.current = '';
    if (!attId || !sessionId) return;
    try {
      void fetch(auth.authenticatedURL(`${base}/detach`, false), {
        method: 'POST',
        credentials: 'same-origin',
        keepalive: true,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ attachmentId: attId }),
      });
    } catch {
      // ignore
    }
  }, [base, sessionId]);

  const releaseSession = React.useCallback(() => {
    if (!sessionId || sessionClosedRef.current) return;
    sessionClosedRef.current = true;
    try {
      void fetch(auth.authenticatedURL(base, false), {
        method: 'DELETE',
        credentials: 'same-origin',
        keepalive: true,
      });
    } catch {
      // ignore
    }
  }, [base, sessionId]);

  const stop = React.useCallback(
    (msg: string, shouldRelease = false) => {
      stoppedRef.current = true;
      retryRef.current.cancel();
      detach();
      setConnState('stopped');
      setConnText(msg);
      setNotice({ tone: 'error', text: msg });
      if (shouldRelease) releaseSession();
    },
    [detach, releaseSession],
  );

  // Activity heartbeat (30s throttle)
  React.useEffect(() => {
    const ping = (e: Event) => {
      if (!e.isTrusted || !attachIdRef.current) return;
      const el = e.target as HTMLElement | null;
      if (el?.closest?.('#closeSftpBtn')) return;
      const now = Date.now();
      if (now - lastActivityRef.current < 30_000) return;
      lastActivityRef.current = now;
      void auth
        .json(`${base}/activity`, {
          method: 'POST',
          body: JSON.stringify({ attachmentId: attachIdRef.current }),
        })
        .catch(() => {});
    };
    ['pointerdown', 'keydown', 'touchstart', 'wheel', 'paste'].forEach((evt) =>
      window.addEventListener(evt, ping, { passive: true, capture: true }),
    );
    return () => {
      ['pointerdown', 'keydown', 'touchstart', 'wheel', 'paste'].forEach((evt) =>
        window.removeEventListener(evt, ping, true),
      );
    };
  }, [base]);

  const loadDir = React.useCallback(
    async (targetPath: string) => {
      if (!sessionId) return;
      const gen = ++loadGenRef.current;
      setBusy(true);
      setNotice(null);
      try {
        const res = await auth.json<{ entries?: SftpEntry[] }>(`${base}/sftp/list`, {
          method: 'POST',
          body: JSON.stringify({ path: targetPath }),
        });
        if (gen !== loadGenRef.current) return;
        const list = (res?.entries || []).sort((a, b) => {
          if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
          return a.name.localeCompare(b.name);
        });
        setEntries(list);
        setLoadedPath(targetPath);
        setPathInput(targetPath);
        setSelected(new Set());
        try {
          sessionStorage.setItem(storageKey, targetPath);
        } catch {
          // ignore
        }
      } catch (err) {
        if (gen !== loadGenRef.current) return;
        setNotice({ tone: 'error', text: err instanceof Error ? err.message : '读取目录失败' });
      } finally {
        if (gen === loadGenRef.current) setBusy(false);
      }
    },
    [base, sessionId, storageKey],
  );

  const connectRef = React.useRef<() => void>(() => {});

  const scheduleReconnect = React.useCallback(() => {
    if (stoppedRef.current || suspendedRef.current) return;
    detach();
    setConnState('reconnecting');
    const scheduled = retryRef.current.schedule(() => connectRef.current());
    setConnText(scheduled ? '连接中断，正在自动重连…' : '连接已断开，请点击重连');
  }, [detach]);

  const connect = React.useCallback(async () => {
    if (!sessionId || stoppedRef.current || suspendedRef.current) return;
    setConnState('connecting');
    setConnText('正在校验会话与主机密钥…');
    try {
      const restored = await auth.restore();
      if (!restored) {
        stop('登录已失效，请重新登录后打开文件管理。', false);
        return;
      }
      const gateRes = await hostTrust.gate(sessionId);
      if (!gateRes.ok) {
        stop(gateRes.reason || '已取消 SSH 主机密钥确认。', true);
        return;
      }
      if (gateRes.trust?.target) setTarget(gateRes.trust.target);
      const att = await auth.json<{ attachmentId?: string }>(`${base}/attach`, {
        method: 'POST',
        body: '{}',
      });
      if (!att?.attachmentId) throw new Error('未能取得会话附着 ID');
      attachIdRef.current = att.attachmentId;
      retryRef.current.reset();
      setConnState('connected');
      setConnText('已连接');
      await loadDir(loadedPath || '/tmp');
    } catch (err) {
      const e = err as { status?: number; message?: string };
      if (isSessionUnavailable(err)) {
        stop('会话已过期、撤销或无权访问，请从管理页重新打开。', false);
      } else if (e?.status === 502 && /认证失败|主机密钥|身份不可用|权限/.test(e.message || '')) {
        stop(e.message || 'SSH 认证失败', true);
      } else if (isTransientError(err)) {
        scheduleReconnect();
      } else {
        stop(formatHostTrustError(err), false);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [base, sessionId, loadDir, scheduleReconnect, stop]);

  connectRef.current = () => void connect();

  React.useEffect(() => {
    if (!sessionId) {
      setConnState('stopped');
      setConnText('缺少会话参数');
      setNotice({ tone: 'error', text: 'URL 缺少 ?session= 参数。' });
      return;
    }
    let authWasActive = false;
    const unsub = auth.subscribe((st) => {
      if (st.token) authWasActive = true;
      else if (authWasActive) {
        setEntries([]);
        setSelected(new Set());
        if (fileInputRef.current) fileInputRef.current.value = '';
        stop('登录已失效，会话已关闭。', false);
      }
    });
    const onOffline = () => {
      retryRef.current.cancel();
      scheduleReconnect();
    };
    const onOnline = () => {
      if (!stoppedRef.current && !suspendedRef.current && !attachIdRef.current) {
        retryRef.current.reset();
        if (isAutoReconnectEnabled()) connectRef.current();
      }
    };
    const onPageHide = () => {
      suspendedRef.current = true;
      retryRef.current.cancel();
      detach();
    };
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted && !stoppedRef.current) {
        suspendedRef.current = false;
        if (isAutoReconnectEnabled()) connectRef.current();
      }
    };
    window.addEventListener('offline', onOffline);
    window.addEventListener('online', onOnline);
    window.addEventListener('pagehide', onPageHide);
    window.addEventListener('pageshow', onPageShow);

    void connect();
    return () => {
      stoppedRef.current = true;
      retryRef.current.cancel();
      detach();
      unsub();
      window.removeEventListener('offline', onOffline);
      window.removeEventListener('online', onOnline);
      window.removeEventListener('pagehide', onPageHide);
      window.removeEventListener('pageshow', onPageShow);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId]);

  const handleUploadFiles = async (files: FileList | null) => {
    if (!files || files.length === 0) return;
    const folder = uploadFolderRef.current || loadedPath;
    setBusy(true);
    let ok = 0;
    for (const file of Array.from(files)) {
      try {
        const fd = new FormData();
        fd.append('path', joinPath(folder, file.name));
        fd.append('file', file);
        await auth.request(`${base}/sftp/upload`, { method: 'POST', body: fd });
        ok++;
      } catch (err) {
        setNotice({
          tone: 'error',
          text: isTransientError(err)
            ? '连接中断，请重连后核对上传结果。'
            : `${file.name} 上传失败：${err instanceof Error ? err.message : ''}`,
        });
        break;
      }
    }
    if (fileInputRef.current) fileInputRef.current.value = '';
    if (ok > 0) setNotice({ tone: 'success', text: `已上传 ${ok} 个文件` });
    await loadDir(loadedPath);
  };

  const handleDownloadSingle = async (entry: SftpEntry) => {
    const p = joinPath(loadedPath, entry.name);
    const qs = new URLSearchParams({ path: p });
    try {
      await auth.request(`${base}/sftp/download?${qs.toString()}&preflight=1`);
      const a = document.createElement('a');
      a.href = `${base}/sftp/download?${qs.toString()}`;
      a.target = 'sftpFileDownload';
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
    } catch (err) {
      setNotice({ tone: 'error', text: err instanceof Error ? err.message : '下载预检失败' });
    }
  };

  const handleDownloadZip = async () => {
    const items = entries.filter((e) => selected.has(e.name));
    if (items.length === 0) return;
    if (items.some((e) => e.isDir)) {
      setNotice({ tone: 'error', text: '批量 ZIP 下载不支持包含目录，请取消勾选目录后重试。' });
      return;
    }
    if (items.length > 64) {
      setNotice({ tone: 'error', text: '单次最多打包下载 64 个普通文件。' });
      return;
    }
    const qs = new URLSearchParams();
    for (const item of items) qs.append('path', joinPath(loadedPath, item.name));
    if (qs.toString().length > 8192) {
      setNotice({ tone: 'error', text: '所选文件路径总长度超出限制，请分批下载。' });
      return;
    }
    try {
      await auth.request(`${base}/sftp/download-zip?${qs.toString()}&preflight=1`);
      const a = document.createElement('a');
      a.href = `${base}/sftp/download-zip?${qs.toString()}`;
      a.target = 'sftpZipDownload';
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
    } catch (err) {
      setNotice({ tone: 'error', text: err instanceof Error ? err.message : 'ZIP 下载预检失败' });
    }
  };

  const handleNameSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const v = nameDraft.trim();
    if (!v || !nameModal) return;
    if (nameModal.mode === 'rename') {
      if (v === nameModal.entry?.name) {
        setNameModal(null);
        return;
      }
      if (v.includes('/') || v.includes('\\')) {
        setNotice({ tone: 'error', text: '名称不能包含 / 或 \\' });
        return;
      }
    }
    setBusy(true);
    try {
      if (nameModal.mode === 'mkdir') {
        await auth.json(`${base}/sftp/mkdir`, {
          method: 'POST',
          body: JSON.stringify({ path: joinPath(loadedPath, v) }),
        });
        setNotice({ tone: 'success', text: `已新建目录 ${v}` });
      } else if (nameModal.entry) {
        await auth.json(`${base}/sftp/rename`, {
          method: 'POST',
          body: JSON.stringify({
            path: joinPath(loadedPath, nameModal.entry.name),
            destination: joinPath(loadedPath, v),
          }),
        });
        setNotice({ tone: 'success', text: '重命名成功' });
      }
      setNameModal(null);
      await loadDir(loadedPath);
    } catch (err) {
      setNotice({
        tone: 'error',
        text: isTransientError(err) ? '连接中断，请重连后核对操作结果。' : err instanceof Error ? err.message : '操作失败',
      });
    } finally {
      setBusy(false);
    }
  };

  const handleConfirmRemove = async () => {
    if (!removeTargets || removeTargets.length === 0) return;
    setBusy(true);
    const failed = new Set<string>();
    let ok = 0;
    for (const item of removeTargets) {
      try {
        await auth.json(`${base}/sftp/remove`, {
          method: 'POST',
          body: JSON.stringify({ path: joinPath(loadedPath, item.name) }),
        });
        ok++;
      } catch {
        failed.add(item.name);
      }
    }
    setRemoveTargets(null);
    await loadDir(loadedPath);
    if (failed.size > 0) {
      setSelected(failed);
      setNotice({ tone: 'error', text: `已删除 ${ok} 项，${failed.size} 项失败（已保留勾选）` });
    } else {
      setNotice({ tone: 'success', text: `已删除 ${ok} 项` });
    }
  };

  const selectedItems = entries.filter((e) => selected.has(e.name));
  const allSelected = entries.length > 0 && selectedItems.length === entries.length;
  const someSelected = selectedItems.length > 0 && !allSelected;

  const breadcrumbs = loadedPath.split('/').filter(Boolean);

  return (
    <div className="flex min-h-dvh flex-col bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      {/* Header */}
      <header className="sticky top-0 z-20 flex h-14 items-center justify-between gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)]/95 px-4 backdrop-blur pt-safe">
        <div className="flex min-w-0 items-center gap-2.5">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-blue-600/15 text-blue-600 dark:bg-blue-500/20 dark:text-blue-400">
            <HardDrive className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className="truncate tabular-mono text-sm font-semibold">{target}</span>
              <Badge
                tone={connState === 'connected' ? 'success' : connState === 'stopped' ? 'danger' : 'warning'}
                dot
              >
                {connText}
              </Badge>
            </div>
          </div>
        </div>
        <div className="flex items-center gap-2 shrink-0">
          {connState === 'reconnecting' && (
            <Button
              size="xs"
              variant="secondary"
              onClick={() => {
                retryRef.current.reset();
                connectRef.current();
              }}
            >
              <RefreshCw className="h-3 w-3" />
              重连
            </Button>
          )}
          <Button
            id="closeSftpBtn"
            size="xs"
            variant="danger"
            onClick={() => {
              stop('已关闭文件管理会话', true);
              window.close();
            }}
          >
            <Power className="h-3 w-3" />
            关闭
          </Button>
        </div>
      </header>

      <main className="mx-auto flex w-full max-w-[1280px] flex-1 flex-col gap-4 p-4 pb-safe lg:p-6">
        {notice && (
          <div
            className={cn(
              'rounded-xl border px-3.5 py-2.5 text-xs',
              notice.tone === 'error'
                ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-200'
                : notice.tone === 'success'
                  ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-950/40 dark:text-emerald-200'
                  : 'border-blue-200 bg-blue-50 text-blue-700 dark:border-blue-500/30 dark:bg-blue-950/40 dark:text-blue-200',
            )}
          >
            {notice.text}
          </div>
        )}

        {/* Toolbar & Path */}
        <Card className="p-3 space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="secondary"
              disabled={busy || connState !== 'connected' || loadedPath === '/'}
              onClick={() => void loadDir(parentPath(loadedPath))}
            >
              <ArrowUp className="h-3.5 w-3.5" />
              上级
            </Button>
            <form
              className="flex flex-1 min-w-[200px] gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (!busy && connState === 'connected') void loadDir(pathInput.trim() || '/');
              }}
            >
              <Input
                value={pathInput}
                onChange={(e) => setPathInput(e.target.value)}
                className="h-8 tabular-mono text-xs"
                placeholder="/tmp"
              />
              <Button size="sm" variant="secondary" type="submit" disabled={busy || connState !== 'connected'}>
                前往
              </Button>
            </form>
            <Button
              size="sm"
              variant="ghost"
              disabled={busy || connState !== 'connected'}
              onClick={() => void loadDir(loadedPath)}
            >
              <RefreshCw className={cn('h-3.5 w-3.5', busy && 'animate-spin')} />
            </Button>
            <Button
              size="sm"
              variant="secondary"
              disabled={busy || connState !== 'connected'}
              onClick={() => {
                setNameDraft('');
                setNameModal({ mode: 'mkdir' });
              }}
            >
              <FolderPlus className="h-3.5 w-3.5" />
              新建目录
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={busy || connState !== 'connected'}
              onClick={() => {
                uploadFolderRef.current = loadedPath;
                fileInputRef.current?.click();
              }}
            >
              <Upload className="h-3.5 w-3.5" />
              上传文件
            </Button>
            <input
              ref={fileInputRef}
              type="file"
              multiple
              className="hidden"
              onChange={(e) => void handleUploadFiles(e.target.files)}
            />
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
            <div className="flex flex-wrap items-center gap-1 tabular-mono text-[var(--text-muted)]">
              <button
                type="button"
                className="rounded px-1.5 py-0.5 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] cursor-pointer"
                onClick={() => void loadDir('/')}
              >
                /
              </button>
              {breadcrumbs.map((seg, idx) => {
                const full = '/' + breadcrumbs.slice(0, idx + 1).join('/');
                return (
                  <React.Fragment key={full}>
                    <ChevronRight className="h-3 w-3 opacity-50" />
                    <button
                      type="button"
                      className="rounded px-1.5 py-0.5 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] cursor-pointer"
                      onClick={() => void loadDir(full)}
                    >
                      {seg}
                    </button>
                  </React.Fragment>
                );
              })}
            </div>

            {selectedItems.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
                <span className="text-[var(--text-muted)]">已选 {selectedItems.length} 项</span>
                <Button size="xs" variant="secondary" onClick={() => void handleDownloadZip()}>
                  <Package className="h-3 w-3" />
                  下载所选 ZIP
                </Button>
                <Button size="xs" variant="danger-ghost" onClick={() => setRemoveTargets(selectedItems)}>
                  <Trash2 className="h-3 w-3" />
                  删除所选
                </Button>
              </div>
            )}
          </div>
        </Card>

        {/* File Table */}
        <Card className="overflow-hidden flex-1">
          {entries.length === 0 ? (
            <EmptyState
              icon={<Folder className="h-5 w-5" />}
              title={busy ? '正在读取目录…' : '当前目录为空'}
              description="批量 ZIP 下载最多 64 个普通文件，合计不超过 256 MiB，目录不会递归下载。"
            />
          ) : (
            <>
              {/* Mobile vertical file list */}
              <div className="md:hidden">
                <div className="flex items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 px-4 py-2.5 text-xs">
                  <Checkbox
                    checked={allSelected}
                    indeterminate={someSelected}
                    onChange={(c) => setSelected(c ? new Set(entries.map((e) => e.name)) : new Set())}
                    label={`全选 (${entries.length})`}
                  />
                  {selectedItems.length > 0 && (
                    <span className="tabular-mono text-[var(--text-muted)]">已选 {selectedItems.length} 项</span>
                  )}
                </div>
                <div className="divide-y divide-[var(--border-subtle)]">
                  {entries.map((entry) => {
                    const checked = selected.has(entry.name);
                    return (
                      <div
                        key={`m-${entry.name}`}
                        className={cn('flex items-start gap-3 px-4 py-3 text-xs', checked && 'bg-[var(--accent-soft)]/50')}
                      >
                        <div className="pt-0.5">
                          <Checkbox
                            checked={checked}
                            onChange={(c) =>
                              setSelected((prev) => {
                                const next = new Set(prev);
                                if (c) next.add(entry.name);
                                else next.delete(entry.name);
                                return next;
                              })
                            }
                          />
                        </div>
                        <div className="min-w-0 flex-1 space-y-1.5">
                          <div className="flex items-start justify-between gap-2">
                            {entry.isDir ? (
                              <button
                                type="button"
                                onClick={() => void loadDir(joinPath(loadedPath, entry.name))}
                                className="flex min-w-0 items-start gap-1.5 text-left font-medium text-blue-600 dark:text-blue-400"
                              >
                                <Folder className="mt-0.5 h-4 w-4 shrink-0" />
                                <span className="break-all" title={entry.name}>{entry.name}</span>
                              </button>
                            ) : (
                              <span className="flex min-w-0 items-start gap-1.5 text-[var(--text-primary)]">
                                <File className="mt-0.5 h-4 w-4 shrink-0 text-[var(--text-muted)]" />
                                <span className="break-all" title={entry.name}>{entry.name}</span>
                              </span>
                            )}
                            <span className="shrink-0 tabular-mono text-[11px] text-[var(--text-muted)]">
                              {entry.isDir ? '目录' : formatBytes(entry.size)}
                            </span>
                          </div>
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <span className="tabular-mono text-[11px] text-[var(--text-muted)]">
                              {entry.mode ? `${entry.mode} · ` : ''}
                              {formatDateTime(entry.modTime).slice(5, 16)}
                            </span>
                            <div className="inline-flex flex-nowrap items-center gap-1">
                              {!entry.isDir && (
                                <Button size="xs" variant="secondary" onClick={() => void handleDownloadSingle(entry)}>
                                  <Download className="h-3 w-3" />
                                  下载
                                </Button>
                              )}
                              <Button
                                size="xs"
                                variant="ghost"
                                aria-label={`重命名 ${entry.name}`}
                                onClick={() => {
                                  setNameDraft(entry.name);
                                  setNameModal({ mode: 'rename', entry });
                                }}
                              >
                                <Edit3 className="h-3.5 w-3.5" />
                              </Button>
                              <Button
                                size="xs"
                                variant="danger-ghost"
                                aria-label={`删除 ${entry.name}`}
                                onClick={() => setRemoveTargets([entry])}
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            </div>
                          </div>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>

              {/* Desktop table */}
              <div className="hidden md:block overflow-x-auto">
                <table className="w-full min-w-[640px] text-left text-xs">
                  <thead>
                    <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 text-[var(--text-muted)]">
                      <th className="w-10 px-4 py-3">
                        <Checkbox
                          checked={allSelected}
                          indeterminate={someSelected}
                          onChange={(c) => setSelected(c ? new Set(entries.map((e) => e.name)) : new Set())}
                        />
                      </th>
                      <th className="px-4 py-3 font-medium">名称</th>
                      <th className="px-4 py-3 font-medium">大小</th>
                      <th className="px-4 py-3 font-medium">权限</th>
                      <th className="px-4 py-3 font-medium">修改时间</th>
                      <th className="px-4 py-3 font-medium text-right whitespace-nowrap">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-subtle)]">
                    {entries.map((entry) => {
                      const checked = selected.has(entry.name);
                      return (
                        <tr
                          key={entry.name}
                          className={cn(
                            'transition-colors hover:bg-[var(--bg-hover)]/40',
                            checked && 'bg-[var(--accent-soft)]/50',
                          )}
                        >
                          <td className="px-4 py-2.5">
                            <Checkbox
                              checked={checked}
                              onChange={(c) =>
                                setSelected((prev) => {
                                  const next = new Set(prev);
                                  if (c) next.add(entry.name);
                                  else next.delete(entry.name);
                                  return next;
                                })
                              }
                            />
                          </td>
                          <td className="px-4 py-2.5">
                            {entry.isDir ? (
                              <button
                                type="button"
                                onClick={() => void loadDir(joinPath(loadedPath, entry.name))}
                                className="inline-flex items-center gap-2 font-medium text-blue-600 hover:underline dark:text-blue-400 cursor-pointer"
                              >
                                <Folder className="h-4 w-4 shrink-0" />
                                <span className="break-all" title={entry.name}>{entry.name}</span>
                              </button>
                            ) : (
                              <span className="inline-flex items-center gap-2 text-[var(--text-primary)]">
                                <File className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
                                <span className="break-all" title={entry.name}>{entry.name}</span>
                              </span>
                            )}
                          </td>
                          <td className="px-4 py-2.5 tabular-mono text-[var(--text-muted)]">
                            {entry.isDir ? '—' : formatBytes(entry.size)}
                          </td>
                          <td className="px-4 py-2.5 tabular-mono text-[var(--text-muted)]">{entry.mode || '—'}</td>
                          <td className="px-4 py-2.5 tabular-mono text-[var(--text-muted)]">
                            {formatDateTime(entry.modTime)}
                          </td>
                          <td className="px-4 py-2.5 text-right whitespace-nowrap">
                            <div className="inline-flex flex-nowrap items-center justify-end gap-1">
                              {!entry.isDir && (
                                <Button size="xs" variant="ghost" onClick={() => void handleDownloadSingle(entry)} aria-label={`下载 ${entry.name}`}>
                                  <Download className="h-3.5 w-3.5" />
                                  下载
                                </Button>
                              )}
                              <Button
                                size="xs"
                                variant="ghost"
                                aria-label={`重命名 ${entry.name}`}
                                title="重命名"
                                onClick={() => {
                                  setNameDraft(entry.name);
                                  setNameModal({ mode: 'rename', entry });
                                }}
                              >
                                <Edit3 className="h-3.5 w-3.5" />
                              </Button>
                              <Button size="xs" variant="danger-ghost" aria-label={`删除 ${entry.name}`} title="删除" onClick={() => setRemoveTargets([entry])}>
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </>
          )}
        </Card>
      </main>

      {/* Hidden download iframes */}
      <iframe id="sftpFileDownload" name="sftpFileDownload" title="file-download" className="hidden" />
      <iframe id="sftpZipDownload" name="sftpZipDownload" title="zip-download" className="hidden" />

      {/* Mkdir / Rename Dialog */}
      <Dialog
        open={Boolean(nameModal)}
        onClose={() => setNameModal(null)}
        size="sm"
        title={nameModal?.mode === 'mkdir' ? '新建目录' : '重命名'}
        footer={
          <>
            <Button variant="secondary" onClick={() => setNameModal(null)}>
              取消
            </Button>
            <Button variant="primary" loading={busy} type="submit" form="sftpNameForm">
              确定
            </Button>
          </>
        }
      >
        <form id="sftpNameForm" onSubmit={handleNameSubmit}>
          <Field label={nameModal?.mode === 'mkdir' ? '目录名称' : '新名称'} required>
            <Input value={nameDraft} onChange={(e) => setNameDraft(e.target.value)} maxLength={255} required autoFocus />
          </Field>
        </form>
      </Dialog>

      {/* Remove Confirm Dialog */}
      <Dialog
        open={Boolean(removeTargets)}
        onClose={() => setRemoveTargets(null)}
        size="sm"
        title="确认删除"
        footer={
          <>
            <Button variant="secondary" onClick={() => setRemoveTargets(null)}>
              取消
            </Button>
            <Button variant="danger" loading={busy} onClick={() => void handleConfirmRemove()}>
              确认删除
            </Button>
          </>
        }
      >
        <div className="space-y-2 text-xs text-[var(--text-secondary)]">
          <p>
            即将删除 <strong>{removeTargets?.length || 0}</strong> 项（目录非递归删除，仅空目录可删）：
          </p>
          <ul className="space-y-1 rounded-lg bg-[var(--bg-surface-subtle)] p-2.5 tabular-mono text-[11px]">
            {(removeTargets || []).slice(0, 4).map((e) => (
              <li key={e.name} className="break-all">
                {joinPath(loadedPath, e.name)}
              </li>
            ))}
            {(removeTargets?.length || 0) > 4 && <li>…等 {(removeTargets?.length || 0) - 4} 项</li>}
          </ul>
        </div>
      </Dialog>

      <IdleExpiryBanner />
      {hostTrust.dialog}
    </div>
  );
}
