import * as React from 'react';
import { cn } from '@/lib/cn';

export interface TabItem<T extends string> {
  key: T;
  label: string;
  shortLabel?: string;
  icon?: React.ReactNode;
  badge?: number | string;
}

export function Tabs<T extends string>({
  items,
  value,
  onChange,
  className,
}: {
  items: TabItem<T>[];
  value: T;
  onChange: (next: T) => void;
  className?: string;
  mobileSelect?: boolean;
}) {
  const mobileActiveRef = React.useRef<HTMLButtonElement | null>(null);
  const mobileScrollRef = React.useRef<HTMLDivElement | null>(null);
  const [canScrollLeft, setCanScrollLeft] = React.useState(false);
  const [canScrollRight, setCanScrollRight] = React.useState(false);

  const updateScrollHints = React.useCallback(() => {
    const el = mobileScrollRef.current;
    if (!el) return;
    const maxScroll = el.scrollWidth - el.clientWidth;
    setCanScrollLeft(el.scrollLeft > 2);
    setCanScrollRight(maxScroll - el.scrollLeft > 2);
  }, []);

  React.useEffect(() => {
    mobileActiveRef.current?.scrollIntoView({
      behavior: 'smooth',
      inline: 'center',
      block: 'nearest',
    });
    const t = window.setTimeout(updateScrollHints, 220);
    return () => window.clearTimeout(t);
  }, [value, updateScrollHints]);

  React.useEffect(() => {
    const el = mobileScrollRef.current;
    if (!el) return;
    updateScrollHints();
    const ro = new ResizeObserver(updateScrollHints);
    ro.observe(el);
    window.addEventListener('resize', updateScrollHints);
    return () => {
      ro.disconnect();
      window.removeEventListener('resize', updateScrollHints);
    };
  }, [items.length, updateScrollHints]);

  return (
    <div className={cn('w-full', className)}>
      {/* Mobile: horizontally scrollable pill segmented nav with dynamic edge fade hints */}
      <div className="relative sm:hidden -mx-1">
        {canScrollLeft && (
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-y-0 left-0 z-10 w-6 bg-gradient-to-r from-[var(--bg-canvas)] to-transparent"
          />
        )}
        {canScrollRight && (
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-y-0 right-0 z-10 w-6 bg-gradient-to-l from-[var(--bg-canvas)] to-transparent"
          />
        )}
        <div
          ref={mobileScrollRef}
          onScroll={updateScrollHints}
          role="tablist"
          aria-label="子页面导航"
          className="flex items-center gap-1.5 overflow-x-auto px-1 py-1 no-scrollbar"
        >
          {items.map((item) => {
            const active = item.key === value;
            return (
              <button
                key={item.key}
                ref={active ? mobileActiveRef : undefined}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => onChange(item.key)}
                className={cn(
                  'inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border px-3.5 text-xs font-medium transition-all duration-150 active:scale-[0.97] cursor-pointer focus-ring',
                  active
                    ? 'border-transparent bg-[#111113] text-white shadow-xs dark:bg-[#f5f5f7] dark:text-[#09090b]'
                    : 'border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] hover:text-[var(--text-primary)] active:bg-[var(--bg-hover)]',
                )}
              >
                {item.icon && (
                  <span className={cn('shrink-0 [&>svg]:h-3.5 [&>svg]:w-3.5', active ? 'opacity-100' : 'opacity-75')}>
                    {item.icon}
                  </span>
                )}
                <span>{item.shortLabel || item.label}</span>
                {item.badge !== undefined && item.badge !== 0 && (
                  <span
                    className={cn(
                      'inline-flex min-w-[16px] items-center justify-center rounded-full px-1 text-[10px] font-semibold leading-4',
                      active
                        ? 'bg-white/20 text-white dark:bg-black/15 dark:text-[#09090b]'
                        : 'bg-[var(--bg-surface-subtle)] text-[var(--text-muted)]',
                    )}
                  >
                    {item.badge}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      </div>

      {/* Desktop: clean underline tabs */}
      <div
        role="tablist"
        className="hidden sm:flex items-center gap-1 overflow-x-auto border-b border-[var(--border-subtle)] no-scrollbar"
      >
        {items.map((item) => {
          const active = item.key === value;
          return (
            <button
              key={item.key}
              type="button"
              role="tab"
              aria-selected={active}
              onClick={() => onChange(item.key)}
              className={cn(
                'relative inline-flex items-center gap-2 whitespace-nowrap px-3.5 py-2.5 text-sm font-medium transition-colors cursor-pointer focus-ring',
                active
                  ? 'text-[var(--text-primary)]'
                  : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]',
              )}
            >
              {item.icon && <span className="shrink-0 opacity-85">{item.icon}</span>}
              <span>{item.label}</span>
              {item.badge !== undefined && item.badge !== 0 && (
                <span
                  className={cn(
                    'inline-flex min-w-[18px] items-center justify-center rounded-full px-1.5 text-[11px] font-semibold leading-4',
                    active
                      ? 'bg-[var(--accent-soft)] text-[var(--text-primary)]'
                      : 'bg-[var(--bg-surface-subtle)] text-[var(--text-muted)]',
                  )}
                >
                  {item.badge}
                </span>
              )}
              {active && (
                <span className="absolute inset-x-1.5 bottom-0 h-[2px] rounded-full bg-[var(--text-primary)]" />
              )}
            </button>
          );
        })}
      </div>
    </div>
  );
}
