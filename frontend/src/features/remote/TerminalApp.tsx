import * as React from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import { Power, RefreshCw, Terminal as TerminalIcon } from 'lucide-react';
import { auth } from '@/lib/auth';
import { subscribeAppearance, getAppearance } from '@/lib/appearance';
import { isAutoReconnectEnabled, isSessionUnavailable, isTransientError, SessionRetry } from '@/lib/session-retry';
import { Button } from '@/components/ui/Button';
import { Badge } from '@/components/ui/Primitives';
import { formatHostTrustError, useHostTrustController } from '@/components/ui/HostTrustDialog';
import { IdleExpiryBanner } from '@/components/ui/IdleExpiryBanner';

const AUTH_FATAL_RE = /认证|主机密钥|身份|权限|受信任/;

export function TerminalApp() {
  const sessionId = React.useMemo(() => new URLSearchParams(window.location.search).get('session') || '', []);
  const hostRef = React.useRef<HTMLDivElement>(null);
  const termRef = React.useRef<Terminal | null>(null);
  const fitRef = React.useRef<FitAddon | null>(null);
  const wsRef = React.useRef<WebSocket | null>(null);
  const retryRef = React.useRef(new SessionRetry());
  const sessionClosedRef = React.useRef(false);
  const stoppedRef = React.useRef(false);
  const suspendedRef = React.useRef(false);
  const hadConnectedRef = React.useRef(false);
  const hostTrust = useHostTrustController();

  const [target, setTarget] = React.useState('SSH');
  const [status, setStatus] = React.useState<'connecting' | 'connected' | 'reconnecting' | 'stopped'>('connecting');
  const [statusText, setStatusText] = React.useState('正在初始化…');
  const [errorMsg, setErrorMsg] = React.useState('');
  const [viewportHeight, setViewportHeight] = React.useState<number | null>(null);

  React.useEffect(() => {
    getAppearance();
    return subscribeAppearance(() => {});
  }, []);

  const releaseSession = React.useCallback(() => {
    if (!sessionId || sessionClosedRef.current) return;
    sessionClosedRef.current = true;
    try {
      void fetch(auth.authenticatedURL(`/api/v1/sessions/${encodeURIComponent(sessionId)}`, false), {
        method: 'DELETE',
        credentials: 'same-origin',
        keepalive: true,
      });
    } catch {
      // ignore
    }
  }, [sessionId]);

  const sendResize = React.useCallback(() => {
    const term = termRef.current;
    const ws = wsRef.current;
    if (!term || !ws || ws.readyState !== WebSocket.OPEN) return;
    const cols = Math.max(20, Math.min(500, term.cols));
    const rows = Math.max(5, Math.min(200, term.rows));
    ws.send(JSON.stringify({ type: 'resize', cols, rows }));
  }, []);

  const stop = React.useCallback(
    (reason: string, shouldRelease = false) => {
      stoppedRef.current = true;
      retryRef.current.cancel();
      if (wsRef.current) {
        try {
          wsRef.current.close();
        } catch {
          // ignore
        }
        wsRef.current = null;
      }
      setStatus('stopped');
      setStatusText(reason);
      setErrorMsg(reason);
      if (shouldRelease) releaseSession();
    },
    [releaseSession],
  );

  const connectRef = React.useRef<() => void>(() => {});

  const scheduleReconnect = React.useCallback(() => {
    if (stoppedRef.current || suspendedRef.current) return;
    setStatus('reconnecting');
    const scheduled = retryRef.current.schedule(() => connectRef.current());
    setStatusText(scheduled ? '连接中断，正在自动重连…' : '连接已断开，请点击重连');
  }, []);

  const connect = React.useCallback(async () => {
    if (!sessionId || stoppedRef.current || suspendedRef.current) return;
    setStatus(hadConnectedRef.current ? 'reconnecting' : 'connecting');
    setStatusText(hadConnectedRef.current ? '正在重新连接…' : '正在验证会话与主机密钥…');
    setErrorMsg('');

    try {
      const restored = await auth.restore();
      if (!restored) {
        stop('登录已失效，请从管理页重新登录后打开终端。', false);
        return;
      }
      const gateRes = await hostTrust.gate(sessionId);
      if (!gateRes.ok) {
        stop(gateRes.reason || '已取消 SSH 主机密钥确认，未建立连接。', true);
        return;
      }
      const tName = gateRes.trust?.target;
      if (tName) setTarget(tName);
      if (stoppedRef.current || suspendedRef.current) return;

      const wsUrl = auth.authenticatedURL(`/api/v1/sessions/${encodeURIComponent(sessionId)}/terminal`, true);
      const ws = new WebSocket(wsUrl);
      ws.binaryType = 'arraybuffer';
      wsRef.current = ws;

      const decoder = new TextDecoder('utf-8');
      let failure = '';
      let ended = false;

      ws.onopen = () => {
        setStatusText('等待远端 SSH 就绪…');
      };

      ws.onmessage = (event) => {
        if (typeof event.data === 'string') {
          try {
            const msg = JSON.parse(event.data) as { ready?: unknown; error?: string; ended?: unknown };
            if (msg.ready) {
              const isReload =
                (performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming | undefined)?.type === 'reload';
              const wasConnected = hadConnectedRef.current;
              hadConnectedRef.current = true;
              retryRef.current.reset();
              setStatus('connected');
              setStatusText('已连接');
              if (wasConnected || isReload) {
                termRef.current?.writeln('\r\n\x1b[33m[提示] 已建立新的 SSH shell（原 shell 及未发送输入不会恢复）。\x1b[0m');
              }
              fitRef.current?.fit();
              sendResize();
              termRef.current?.focus();
            }
            if (msg.error) {
              failure = msg.error;
              termRef.current?.writeln(`\r\n\x1b[31m[错误] ${msg.error}\x1b[0m`);
            }
            if (msg.ended) {
              ended = true;
            }
          } catch {
            // ignore non-JSON text frame
          }
          return;
        }
        if (event.data instanceof ArrayBuffer) {
          const text = decoder.decode(event.data, { stream: true });
          if (text) termRef.current?.write(text);
        }
      };

      ws.onclose = () => {
        decoder.decode(); // flush
        if (wsRef.current === ws) wsRef.current = null;
        if (stoppedRef.current || suspendedRef.current) return;
        if (ended) {
          stop('SSH shell 已结束。', true);
        } else if (failure && AUTH_FATAL_RE.test(failure)) {
          stop(`请检查 SSH 设置后重新打开终端（${failure}）。`, true);
        } else {
          scheduleReconnect();
        }
      };

      ws.onerror = () => {
        // handled by onclose
      };
    } catch (err) {
      if (isSessionUnavailable(err)) {
        stop('会话已过期、撤销或无权访问，请从管理页重新打开。', false);
      } else if (isTransientError(err)) {
        scheduleReconnect();
      } else {
        stop(formatHostTrustError(err), false);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId, sendResize, scheduleReconnect, stop]);

  connectRef.current = () => void connect();

  // Initialize xterm once
  React.useEffect(() => {
    if (!sessionId) {
      setStatus('stopped');
      setStatusText('缺少会话参数 (?session=...)');
      setErrorMsg('无法启动终端：URL 中缺少 session 参数。');
      return;
    }
    if (!hostRef.current) return;

    const term = new Terminal({
      cursorBlink: true,
      scrollback: 5000,
      fontFamily: '"JetBrains Mono", ui-monospace, SFMono-Regular, Consolas, "Liberation Mono", monospace',
      fontSize: 14,
      theme: {
        background: '#070d17',
        foreground: '#dbeafe',
        cursor: '#93c5fd',
        selectionBackground: '#2563eb66',
        black: '#0f172a',
        red: '#f87171',
        green: '#4ade80',
        yellow: '#facc15',
        blue: '#60a5fa',
        magenta: '#c084fc',
        cyan: '#22d3ee',
        white: '#f1f5f9',
      },
    });
    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.open(hostRef.current);
    fitAddon.fit();

    termRef.current = term;
    fitRef.current = fitAddon;

    const encoder = new TextEncoder();
    const dataDisp = term.onData((data) => {
      const ws = wsRef.current;
      if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(encoder.encode(data));
      }
    });

    let resizeTimer: number | null = null;
    const scheduleFit = () => {
      if (resizeTimer !== null) window.clearTimeout(resizeTimer);
      resizeTimer = window.setTimeout(() => {
        fitAddon.fit();
        sendResize();
      }, 80);
    };
    const ro = new ResizeObserver(scheduleFit);
    ro.observe(hostRef.current);

    const vv = window.visualViewport;
    const syncViewport = () => {
      if (vv) {
        setViewportHeight(Math.round(vv.height));
      }
      scheduleFit();
    };
    if (vv) {
      setViewportHeight(Math.round(vv.height));
      vv.addEventListener('resize', syncViewport);
      vv.addEventListener('scroll', syncViewport);
    }
    window.addEventListener('orientationchange', syncViewport);

    let authWasActive = false;
    const unsubAuth = auth.subscribe((st) => {
      if (st.token) authWasActive = true;
      else if (authWasActive) stop('登录已失效，终端连接已断开。', false);
    });

    const onOffline = () => {
      retryRef.current.cancel();
      wsRef.current?.close();
    };
    const onOnline = () => {
      if (!stoppedRef.current && !suspendedRef.current && !wsRef.current) {
        retryRef.current.reset();
        if (isAutoReconnectEnabled()) connectRef.current();
        else scheduleReconnect();
      }
    };
    const onPageHide = () => {
      suspendedRef.current = true;
      retryRef.current.cancel();
      wsRef.current?.close();
    };
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted && !stoppedRef.current) {
        suspendedRef.current = false;
        if (isAutoReconnectEnabled()) connectRef.current();
        else scheduleReconnect();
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
      if (resizeTimer !== null) window.clearTimeout(resizeTimer);
      ro.disconnect();
      if (vv) {
        vv.removeEventListener('resize', syncViewport);
        vv.removeEventListener('scroll', syncViewport);
      }
      window.removeEventListener('orientationchange', syncViewport);
      dataDisp.dispose();
      unsubAuth();
      window.removeEventListener('offline', onOffline);
      window.removeEventListener('online', onOnline);
      window.removeEventListener('pagehide', onPageHide);
      window.removeEventListener('pageshow', onPageShow);
      wsRef.current?.close();
      term.dispose();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId]);

  const handleClose = () => {
    stop('已主动关闭终端。', true);
    window.close();
  };

  const badgeTone =
    status === 'connected' ? 'success' : status === 'stopped' ? 'danger' : 'warning';

  return (
    <div
      className="flex w-full flex-col bg-[#070d17] text-slate-100 h-dvh overflow-hidden"
      style={viewportHeight ? { height: `${viewportHeight}px` } : undefined}
    >
      <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-slate-800 bg-slate-950/95 px-4 pt-safe">
        <div className="flex min-w-0 items-center gap-2.5">
          <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-blue-600/20 text-blue-400">
            <TerminalIcon className="h-4 w-4" />
          </div>
          <span className="truncate tabular-mono text-sm font-medium text-slate-100">{target}</span>
          <Badge tone={badgeTone} dot className="shrink-0">
            {statusText}
          </Badge>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          {status === 'reconnecting' && (
            <Button
              size="xs"
              variant="secondary"
              onClick={() => {
                retryRef.current.reset();
                connectRef.current();
              }}
            >
              <RefreshCw className="h-3 w-3" />
              立即重连
            </Button>
          )}
          <Button size="xs" variant="danger" onClick={handleClose}>
            <Power className="h-3 w-3" />
            关闭终端
          </Button>
        </div>
      </header>

      {errorMsg && status === 'stopped' && (
        <div className="border-b border-rose-500/30 bg-rose-950/60 px-4 py-2 text-xs text-rose-200">
          {errorMsg}
        </div>
      )}

      <div ref={hostRef} className="min-h-0 flex-1 p-2 pb-safe-bar" />
      <IdleExpiryBanner />
      {hostTrust.dialog}
    </div>
  );
}
