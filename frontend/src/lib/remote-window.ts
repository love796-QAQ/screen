import { apiJSON } from './api';

export function preopenRemoteWindow(title = '正在连接设备...'): Window | null {
  const win = window.open('', '_blank');
  if (!win) return null;
  try {
    win.opener = null;
  } catch {
    // ignore
  }
  try {
    const doc = win.document;
    doc.open();
    doc.write(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${title}</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,-apple-system,sans-serif;background:#0b1120;color:#e2e8f0;padding:24px;text-align:center}.box{max-width:420px}.spin{width:28px;height:28px;border:3px solid rgba(148,163,184,.25);border-top-color:#3b82f6;border-radius:50%;margin:0 auto 14px;animation:s .8s linear infinite}@keyframes s{to{transform:rotate(360deg)}}p{margin:0;color:#94a3b8;font-size:14px}</style></head><body><div class="box"><div class="spin"></div><p>${title}</p></div></body></html>`);
    doc.close();
  } catch {
    // ignore cross-origin or popup restriction
  }
  return win;
}

export function showWindowError(win: Window | null, message: string) {
  if (!win || win.closed) return;
  try {
    const doc = win.document;
    const safe = message.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] || c));
    doc.open();
    doc.write(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>连接失败</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,-apple-system,sans-serif;background:#0b1120;color:#f1f5f9;padding:24px;text-align:center}.box{max-width:460px;background:#111827;border:1px solid #334155;border-radius:12px;padding:24px}h1{font-size:16px;margin:0 0 8px;color:#f87171}p{margin:0;font-size:14px;line-height:1.6;color:#cbd5e1;word-break:break-word}</style></head><body><div class="box"><h1>无法打开目标页面</h1><p>${safe}</p></div></body></html>`);
    doc.close();
  } catch {
    // ignore
  }
}

export function navigateRemotePage(path: '/terminal.html' | '/sftp.html', sessionId: string, preopened?: Window | null) {
  const target = `${path}?session=${encodeURIComponent(sessionId)}`;
  if (preopened && !preopened.closed) {
    preopened.location.replace(target);
    return;
  }
  window.open(target, '_blank', 'noopener,noreferrer');
}

export function validateWebLaunchURL(rawUrl: string, expiresAt?: string): string {
  const parsed = new URL(rawUrl, window.location.href);
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error('不支持的 Web 代理协议');
  }
  if (parsed.username || parsed.password) {
    throw new Error('代理地址包含非法认证信息');
  }
  if (parsed.searchParams.has('access_token')) {
    throw new Error('代理地址包含非法令牌参数');
  }
  if (parsed.origin === window.location.origin && !parsed.pathname.startsWith('/__remote_ops/web/')) {
    throw new Error('代理路径不符合安全策略');
  }
  if (expiresAt) {
    const exp = Date.parse(expiresAt);
    if (!Number.isNaN(exp) && exp <= Date.now()) {
      throw new Error('代理访问地址已过期，请重试');
    }
  }
  return parsed.toString();
}

export async function launchWebSession(sessionId: string, preopened?: Window | null): Promise<void> {
  try {
    const res = await apiJSON<{ url: string; expiresAt?: string }>(
      `/api/v1/sessions/${encodeURIComponent(sessionId)}/web-launch`,
      { method: 'POST', json: {} },
    );
    const valid = validateWebLaunchURL(res.url, res.expiresAt);
    if (preopened && !preopened.closed) {
      preopened.location.replace(valid);
    } else {
      window.open(valid, '_blank', 'noopener,noreferrer');
    }
  } catch (err) {
    // Cleanup orphaned session on failure
    apiJSON(`/api/v1/sessions/${encodeURIComponent(sessionId)}`, { method: 'DELETE' }).catch(() => {});
    const msg = err instanceof Error ? err.message : '无法启动 Web 访问会话';
    showWindowError(preopened ?? null, msg);
    throw err;
  }
}
