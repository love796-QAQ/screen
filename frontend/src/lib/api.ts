import { auth } from './auth';

export async function apiRequest(url: string, options: RequestInit = {}): Promise<Response> {
  return auth.request(url, options);
}

export async function apiJSON<T = unknown>(
  url: string,
  options: RequestInit & { json?: unknown; timeoutMs?: number } = {},
): Promise<T> {
  const { json, timeoutMs, signal, ...rest } = options;
  const headers = new Headers(rest.headers);
  let body = rest.body;
  if (json !== undefined) {
    body = JSON.stringify(json);
    if (!headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
  }
  let controller: AbortController | null = null;
  let timer: number | null = null;
  let finalSignal = signal;
  if (timeoutMs && timeoutMs > 0) {
    controller = new AbortController();
    finalSignal = controller.signal;
    if (signal) {
      if (signal.aborted) controller.abort();
      else signal.addEventListener('abort', () => controller?.abort(), { once: true });
    }
    timer = window.setTimeout(() => controller?.abort(), timeoutMs);
  }
  try {
    return await auth.json<T>(url, { ...rest, headers, body, signal: finalSignal });
  } finally {
    if (timer !== null) window.clearTimeout(timer);
  }
}

export function unwrapList<T>(data: T[] | { items?: T[] } | null | undefined): T[] {
  if (Array.isArray(data)) return data;
  if (data && Array.isArray(data.items)) return data.items;
  return [];
}

export function getErrorMessage(err: unknown, fallback = '操作失败，请稍后重试'): string {
  if (!err) return fallback;
  if (err instanceof DOMException && err.name === 'AbortError') {
    return '请求超时，请稍后重试';
  }
  if (err instanceof Error) return err.message || fallback;
  return String(err) || fallback;
}
