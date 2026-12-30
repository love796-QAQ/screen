import * as React from 'react';
import { cn } from '@/lib/cn';
import { Loader2 } from 'lucide-react';

export interface ButtonProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: 'primary' | 'secondary' | 'ghost' | 'danger' | 'outline' | 'danger-ghost';
  size?: 'xs' | 'sm' | 'md' | 'icon';
  loading?: boolean;
}

export const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant = 'secondary', size = 'md', loading = false, disabled, children, type = 'button', ...props }, ref) => {
    const variants: Record<string, string> = {
      primary:
        'bg-[#111113] text-white hover:bg-[#27272a] border border-transparent shadow-xs dark:bg-[#f5f5f7] dark:text-[#09090b] dark:hover:bg-white',
      secondary:
        'bg-[var(--bg-surface)] text-[var(--text-primary)] border border-[var(--border-subtle)] hover:bg-[var(--bg-hover)] hover:border-[var(--border-strong)] shadow-[0_1px_2px_rgba(0,0,0,0.03)]',
      outline:
        'bg-transparent text-[var(--text-primary)] border border-[var(--border-strong)] hover:bg-[var(--bg-hover)]',
      ghost:
        'bg-transparent text-[var(--text-secondary)] border border-transparent hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
      danger:
        'bg-rose-600 text-white border border-transparent hover:bg-rose-700 shadow-xs',
      'danger-ghost':
        'bg-transparent text-rose-600 dark:text-rose-400 border border-transparent hover:bg-rose-500/10',
    };
    const sizes: Record<string, string> = {
      xs: 'h-7 px-2.5 text-xs rounded-lg gap-1.5',
      sm: 'h-8.5 px-3 text-xs font-medium rounded-xl gap-1.5',
      md: 'h-9.5 px-4 text-sm font-medium rounded-xl gap-2',
      icon: 'h-8.5 w-8.5 p-0 rounded-xl justify-center',
    };
    return (
      <button
        ref={ref}
        type={type}
        disabled={disabled || loading}
        className={cn(
          'inline-flex items-center justify-center whitespace-nowrap font-medium transition-all duration-150 active:scale-[0.98] focus-ring disabled:opacity-45 disabled:pointer-events-none cursor-pointer select-none',
          variants[variant],
          sizes[size],
          className,
        )}
        {...props}
      >
        {loading && <Loader2 className="h-3.5 w-3.5 animate-spin shrink-0" />}
        {children}
      </button>
    );
  },
);
Button.displayName = 'Button';
