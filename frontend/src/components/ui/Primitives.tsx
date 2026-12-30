import * as React from 'react';
import { cn } from '@/lib/cn';

export type BadgeTone = 'neutral' | 'success' | 'danger' | 'warning' | 'info' | 'purple';

export interface BadgeProps extends React.HTMLAttributes<HTMLSpanElement> {
  tone?: BadgeTone;
  dot?: boolean;
}

export function Badge({ tone = 'neutral', dot = false, className, children, ...props }: BadgeProps) {
  const tones: Record<BadgeTone, string> = {
    neutral:
      'bg-zinc-500/[0.08] text-zinc-700 border-zinc-500/15 dark:bg-white/[0.06] dark:text-zinc-300 dark:border-white/10',
    success:
      'bg-emerald-500/[0.10] text-emerald-700 border-emerald-500/20 dark:bg-emerald-400/[0.12] dark:text-emerald-300 dark:border-emerald-400/20',
    danger:
      'bg-rose-500/[0.10] text-rose-700 border-rose-500/20 dark:bg-rose-400/[0.12] dark:text-rose-300 dark:border-rose-400/20',
    warning:
      'bg-amber-500/[0.12] text-amber-800 border-amber-500/25 dark:bg-amber-400/[0.12] dark:text-amber-300 dark:border-amber-400/20',
    info:
      'bg-blue-500/[0.09] text-blue-700 border-blue-500/20 dark:bg-blue-400/[0.12] dark:text-blue-300 dark:border-blue-400/20',
    purple:
      'bg-violet-500/[0.09] text-violet-700 border-violet-500/20 dark:bg-violet-400/[0.12] dark:text-violet-300 dark:border-violet-400/20',
  };
  const dotColors: Record<BadgeTone, string> = {
    neutral: 'bg-zinc-400',
    success: 'bg-emerald-500',
    danger: 'bg-rose-500',
    warning: 'bg-amber-500',
    info: 'bg-blue-500',
    purple: 'bg-violet-500',
  };
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium leading-4 whitespace-nowrap',
        tones[tone],
        className,
      )}
      {...props}
    >
      {dot && <span className={cn('h-1.5 w-1.5 rounded-full shrink-0', dotColors[tone])} />}
      {children}
    </span>
  );
}

export function Card({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn(
        'rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] shadow-[var(--shadow-card)]',
        className,
      )}
      {...props}
    />
  );
}

export function EmptyState({
  icon,
  title,
  description,
  action,
  className,
}: {
  icon?: React.ReactNode;
  title: string;
  description?: string;
  action?: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn('flex flex-col items-center justify-center px-6 py-12 text-center', className)}>
      {icon && (
        <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] text-[var(--text-muted)]">
          {icon}
        </div>
      )}
      <p className="text-sm font-medium text-[var(--text-primary)]">{title}</p>
      {description && <p className="mt-1 max-w-md text-xs text-[var(--text-muted)] leading-relaxed">{description}</p>}
      {action && <div className="mt-4">{action}</div>}
    </div>
  );
}

export function Spinner({ className }: { className?: string }) {
  return (
    <span
      className={cn(
        'inline-block h-4 w-4 animate-spin rounded-full border-2 border-current border-t-transparent',
        className,
      )}
      aria-label="加载中"
    />
  );
}
