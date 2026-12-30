import * as React from 'react';
import { cn } from '@/lib/cn';
import { Select } from './FormControls';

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
  mobileSelect = true,
}: {
  items: TabItem<T>[];
  value: T;
  onChange: (next: T) => void;
  className?: string;
  mobileSelect?: boolean;
}) {
  return (
    <div className={cn('w-full', className)}>
      {mobileSelect && (
        <div className="sm:hidden">
          <Select value={value} onChange={(e) => onChange(e.target.value as T)}>
            {items.map((item) => (
              <option key={item.key} value={item.key}>
                {item.label}
                {item.badge !== undefined && item.badge !== 0 ? ` (${item.badge})` : ''}
              </option>
            ))}
          </Select>
        </div>
      )}
      <div
        role="tablist"
        className={cn(
          'items-center gap-1 overflow-x-auto border-b border-[var(--border-subtle)]',
          mobileSelect ? 'hidden sm:flex' : 'flex',
        )}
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
                  ? 'text-blue-600 dark:text-blue-400'
                  : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]',
              )}
            >
              {item.icon && <span className="shrink-0 opacity-85">{item.icon}</span>}
              <span>{item.label}</span>
              {item.badge !== undefined && item.badge !== 0 && (
                <span
                  className={cn(
                    'inline-flex min-w-[18px] items-center justify-center rounded-full px-1.5 text-[11px] font-semibold leading-4',
                    active
                      ? 'bg-blue-100 text-blue-700 dark:bg-blue-500/20 dark:text-blue-300'
                      : 'bg-[var(--bg-surface-subtle)] text-[var(--text-muted)]',
                  )}
                >
                  {item.badge}
                </span>
              )}
              {active && (
                <span className="absolute inset-x-1 bottom-0 h-0.5 rounded-full bg-blue-600 dark:bg-blue-400" />
              )}
            </button>
          );
        })}
      </div>
    </div>
  );
}
