import * as React from 'react';
import { Check, Copy } from 'lucide-react';
import { copyToClipboard } from '@/lib/copy';
import { cn } from '@/lib/cn';

export function CopyButton({
  value,
  label,
  className,
  showText = false,
  size = 'sm',
}: {
  value: string;
  label?: string;
  className?: string;
  showText?: boolean;
  size?: 'xs' | 'sm';
}) {
  const [copied, setCopied] = React.useState(false);
  const timerRef = React.useRef<number | null>(null);

  React.useEffect(() => {
    return () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    };
  }, []);

  const handleCopy = async (e: React.MouseEvent) => {
    e.stopPropagation();
    const ok = await copyToClipboard(value);
    if (ok) {
      setCopied(true);
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 1500);
    }
  };

  return (
    <button
      type="button"
      onClick={handleCopy}
      title={copied ? '已复制' : label ? `复制 ${label}` : '复制'}
      aria-label={copied ? '已复制' : label ? `复制 ${label}` : '复制'}
      className={cn(
        'inline-flex shrink-0 items-center gap-1 rounded-md border border-transparent text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] cursor-pointer focus-ring',
        size === 'xs' ? 'h-5 px-1 text-[11px]' : 'h-6 px-1.5 text-xs',
        copied && 'text-emerald-600 dark:text-emerald-400',
        className,
      )}
    >
      {copied ? <Check className="h-3 w-3 shrink-0" /> : <Copy className="h-3 w-3 shrink-0" />}
      {showText && <span>{copied ? '已复制' : label || '复制'}</span>}
    </button>
  );
}
