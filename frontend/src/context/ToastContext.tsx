import * as React from 'react';
import { createPortal } from 'react-dom';
import { AlertCircle, CheckCircle2, Info, X } from 'lucide-react';
import { cn } from '@/lib/cn';

type ToastTone = 'info' | 'success' | 'error' | 'warning';

interface ToastItem {
  id: number;
  message: string;
  tone: ToastTone;
}

interface ToastContextValue {
  toast: (message: string, tone?: ToastTone) => void;
  success: (message: string) => void;
  error: (message: string) => void;
  info: (message: string) => void;
  warning: (message: string) => void;
}

const ToastContext = React.createContext<ToastContextValue | null>(null);

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const [items, setItems] = React.useState<ToastItem[]>([]);
  const nextId = React.useRef(1);

  const dismiss = React.useCallback((id: number) => {
    setItems((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const push = React.useCallback(
    (message: string, tone: ToastTone = 'info') => {
      if (!message) return;
      const id = nextId.current++;
      setItems((prev) => [...prev.slice(-4), { id, message, tone }]);
      window.setTimeout(() => dismiss(id), tone === 'error' ? 7000 : 4500);
    },
    [dismiss],
  );

  React.useEffect(() => {
    const onRejection = (e: PromiseRejectionEvent) => {
      const msg = e.reason instanceof Error ? e.reason.message : String(e.reason || '');
      if (msg && msg !== 'AbortError') {
        push(msg, 'error');
      }
    };
    window.addEventListener('unhandledrejection', onRejection);
    return () => window.removeEventListener('unhandledrejection', onRejection);
  }, [push]);

  const value = React.useMemo<ToastContextValue>(
    () => ({
      toast: push,
      success: (m) => push(m, 'success'),
      error: (m) => push(m, 'error'),
      info: (m) => push(m, 'info'),
      warning: (m) => push(m, 'warning'),
    }),
    [push],
  );

  const icons: Record<ToastTone, React.ReactNode> = {
    info: <Info className="h-4 w-4 text-blue-500 shrink-0 mt-0.5" />,
    success: <CheckCircle2 className="h-4 w-4 text-emerald-500 shrink-0 mt-0.5" />,
    error: <AlertCircle className="h-4 w-4 text-rose-500 shrink-0 mt-0.5" />,
    warning: <AlertCircle className="h-4 w-4 text-amber-500 shrink-0 mt-0.5" />,
  };

  return (
    <ToastContext.Provider value={value}>
      {children}
      {typeof document !== 'undefined' &&
        createPortal(
          <div
            aria-live="polite"
            aria-atomic="true"
            className="toast-stack pointer-events-none fixed bottom-4 right-4 z-[80] flex w-[calc(100vw-2rem)] max-w-sm flex-col gap-2 pb-safe-bar"
          >
            {items.map((item) => (
              <div
                key={item.id}
                role="status"
                className={cn(
                  'pointer-events-auto flex items-start gap-2.5 rounded-xl border bg-[var(--bg-surface)] px-3.5 py-2.5 text-sm shadow-lg animate-dialog-in',
                  item.tone === 'error'
                    ? 'border-rose-200 dark:border-rose-500/35'
                    : item.tone === 'warning'
                      ? 'border-amber-200 dark:border-amber-500/35'
                      : item.tone === 'success'
                        ? 'border-emerald-200 dark:border-emerald-500/35'
                        : 'border-[var(--border-subtle)]',
                )}
              >
                {icons[item.tone]}
                <span className="min-w-0 flex-1 text-xs leading-5 text-[var(--text-primary)] break-words">
                  {item.message}
                </span>
                <button
                  type="button"
                  onClick={() => dismiss(item.id)}
                  aria-label="关闭通知"
                  className="shrink-0 rounded p-0.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] cursor-pointer"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}
          </div>,
          document.body,
        )}
    </ToastContext.Provider>
  );
}

export function useToast(): ToastContextValue {
  const ctx = React.useContext(ToastContext);
  if (!ctx) throw new Error('useToast must be used within ToastProvider');
  return ctx;
}
