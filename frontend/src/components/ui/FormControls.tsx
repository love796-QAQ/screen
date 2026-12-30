import * as React from 'react';
import * as SelectPrimitive from '@radix-ui/react-select';
import { cn } from '@/lib/cn';
import { Check, ChevronDown } from 'lucide-react';

export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  ({ className, ...props }, ref) => (
    <input
      ref={ref}
      className={cn(
        'flex h-9.5 w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3.5 py-1.5 text-sm text-[var(--text-primary)] placeholder:text-[var(--text-muted)] transition-all focus-ring hover:border-[var(--border-strong)] disabled:cursor-not-allowed disabled:opacity-55 disabled:bg-[var(--bg-surface-subtle)]',
        className,
      )}
      {...props}
    />
  ),
);
Input.displayName = 'Input';

export const Textarea = React.forwardRef<HTMLTextAreaElement, React.TextareaHTMLAttributes<HTMLTextAreaElement>>(
  ({ className, ...props }, ref) => (
    <textarea
      ref={ref}
      className={cn(
        'flex min-h-[84px] w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3.5 py-2.5 text-sm text-[var(--text-primary)] placeholder:text-[var(--text-muted)] transition-all focus-ring hover:border-[var(--border-strong)] disabled:cursor-not-allowed disabled:opacity-55 disabled:bg-[var(--bg-surface-subtle)]',
        className,
      )}
      {...props}
    />
  ),
);
Textarea.displayName = 'Textarea';

export interface SelectProps extends React.SelectHTMLAttributes<HTMLSelectElement> {
  wrapperClassName?: string;
}

export const Select = React.forwardRef<HTMLSelectElement, SelectProps>(
  ({ className, wrapperClassName, children, ...props }, ref) => (
    <div className={cn('relative inline-flex w-full items-center', wrapperClassName)}>
      <select
        ref={ref}
        className={cn(
          'h-9.5 w-full appearance-none rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] pl-3.5 pr-8 text-sm text-[var(--text-primary)] transition-all focus-ring hover:border-[var(--border-strong)] disabled:cursor-not-allowed disabled:opacity-55 disabled:bg-[var(--bg-surface-subtle)] cursor-pointer',
          className,
        )}
        {...props}
      >
        {children}
      </select>
      <ChevronDown className="pointer-events-none absolute right-2.5 h-4 w-4 text-[var(--text-muted)]" />
    </div>
  ),
);
Select.displayName = 'Select';

const EMPTY_OPTION_VALUE = '__EMPTY_VALUE__';

export interface RichSelectOption {
  value: string;
  label: string;
  disabled?: boolean;
}

export function RichSelect({
  value,
  onValueChange,
  options,
  placeholder = '请选择…',
  ariaLabel,
  triggerClassName,
  contentClassName,
  disabled = false,
}: {
  value: string;
  onValueChange: (next: string) => void;
  options: RichSelectOption[];
  placeholder?: string;
  ariaLabel?: string;
  triggerClassName?: string;
  contentClassName?: string;
  disabled?: boolean;
}) {
  const internalValue = value === '' ? EMPTY_OPTION_VALUE : value;
  const selectedOpt = options.find((o) => o.value === value);

  return (
    <SelectPrimitive.Root
      value={internalValue}
      disabled={disabled}
      onValueChange={(v) => onValueChange(v === EMPTY_OPTION_VALUE ? '' : v)}
    >
      <SelectPrimitive.Trigger
        aria-label={ariaLabel}
        title={selectedOpt?.label}
        className={cn(
          'inline-flex h-9.5 w-full min-w-0 max-w-full items-center justify-between gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 text-left text-xs font-medium text-[var(--text-primary)] transition-all focus-ring hover:border-[var(--border-strong)] disabled:cursor-not-allowed disabled:opacity-55 disabled:bg-[var(--bg-surface-subtle)] cursor-pointer',
          triggerClassName,
        )}
      >
        <span className="min-w-0 truncate whitespace-nowrap">
          <SelectPrimitive.Value placeholder={placeholder}>
            {selectedOpt ? selectedOpt.label : placeholder}
          </SelectPrimitive.Value>
        </span>
        <SelectPrimitive.Icon asChild>
          <ChevronDown className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
        </SelectPrimitive.Icon>
      </SelectPrimitive.Trigger>
      <SelectPrimitive.Portal>
        <SelectPrimitive.Content
          position="popper"
          sideOffset={6}
          collisionPadding={12}
          className={cn(
            'z-50 max-h-[min(320px,60dvh)] min-w-[var(--radix-select-trigger-width)] max-w-[min(360px,calc(100vw-24px))] overflow-hidden rounded-2xl border border-[var(--border-subtle)] glass-popover animate-dialog-in',
            contentClassName,
          )}
        >
          <SelectPrimitive.Viewport className="p-1.5 overflow-y-auto max-h-[min(308px,58dvh)]">
            {options.map((opt) => {
              const itemVal = opt.value === '' ? EMPTY_OPTION_VALUE : opt.value;
              return (
                <SelectPrimitive.Item
                  key={itemVal}
                  value={itemVal}
                  disabled={opt.disabled}
                  className="relative flex w-full cursor-pointer select-none items-center justify-between gap-2 rounded-lg py-2 pl-2.5 pr-8 text-xs text-[var(--text-primary)] outline-none transition-colors data-[disabled]:pointer-events-none data-[disabled]:opacity-45 data-[highlighted]:bg-[var(--bg-hover)] data-[state=checked]:font-semibold data-[state=checked]:text-blue-600 dark:data-[state=checked]:text-blue-400"
                >
                  <SelectPrimitive.ItemText>
                    <span className="block break-words whitespace-normal leading-snug">{opt.label}</span>
                  </SelectPrimitive.ItemText>
                  <SelectPrimitive.ItemIndicator className="absolute right-2.5 inline-flex items-center">
                    <Check className="h-3.5 w-3.5" />
                  </SelectPrimitive.ItemIndicator>
                </SelectPrimitive.Item>
              );
            })}
          </SelectPrimitive.Viewport>
        </SelectPrimitive.Content>
      </SelectPrimitive.Portal>
    </SelectPrimitive.Root>
  );
}

export function Field({
  label,
  hint,
  error,
  required,
  className,
  children,
}: {
  label?: React.ReactNode;
  hint?: React.ReactNode;
  error?: string;
  required?: boolean;
  className?: string;
  children: React.ReactNode;
}) {
  return (
    <div className={cn('space-y-1.5', className)}>
      {label && (
        <label className="flex items-center gap-1 text-xs font-medium text-[var(--text-secondary)]">
          {label}
          {required && <span className="text-rose-500">*</span>}
        </label>
      )}
      {children}
      {hint && !error && <p className="text-[11px] text-[var(--text-muted)] leading-relaxed">{hint}</p>}
      {error && <p className="text-[11px] text-rose-600 dark:text-rose-400">{error}</p>}
    </div>
  );
}

export function Switch({
  checked,
  onChange,
  disabled,
  label,
  className,
}: {
  checked: boolean;
  onChange: (next: boolean) => void;
  disabled?: boolean;
  label?: string;
  className?: string;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={cn(
        'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent transition-colors focus-ring cursor-pointer disabled:cursor-not-allowed disabled:opacity-50',
        checked ? 'bg-[#111113] dark:bg-[#f5f5f7]' : 'bg-zinc-300 dark:bg-zinc-700',
        className,
      )}
    >
      <span
        className={cn(
          'pointer-events-none inline-block h-3.5 w-3.5 rounded-full bg-white dark:bg-[#09090b] shadow-sm transition-transform',
          checked ? 'translate-x-[18px]' : 'translate-x-[3px]',
        )}
      />
    </button>
  );
}

export function Checkbox({
  checked,
  indeterminate = false,
  onChange,
  disabled,
  label,
  className,
}: {
  checked: boolean;
  indeterminate?: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  label?: React.ReactNode;
  className?: string;
}) {
  const ref = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => {
    if (ref.current) ref.current.indeterminate = indeterminate;
  }, [indeterminate]);

  return (
    <label
      className={cn(
        'inline-flex items-center gap-2 text-sm text-[var(--text-primary)] select-none',
        disabled ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer',
        className,
      )}
    >
      <input
        ref={ref}
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
        className="h-4 w-4 rounded border-[var(--border-strong)] accent-blue-600 cursor-pointer disabled:cursor-not-allowed"
      />
      {label !== undefined && <span>{label}</span>}
    </label>
  );
}
