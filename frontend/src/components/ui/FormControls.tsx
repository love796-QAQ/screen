import * as React from 'react';
import * as SelectPrimitive from '@radix-ui/react-select';
import { cn } from '@/lib/cn';
import { Check, ChevronDown, Minus } from 'lucide-react';

export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  ({ className, ...props }, ref) => (
    <input
      ref={ref}
      className={cn(
        'flex h-9.5 w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3.5 py-1.5 text-sm text-[var(--text-primary)] placeholder:text-[var(--text-muted)] transition-all hover:border-[var(--border-strong)] focus:outline-none focus:border-[var(--accent-brand)] focus:ring-3 focus:ring-[var(--accent-brand)]/15 disabled:cursor-not-allowed disabled:opacity-55 disabled:bg-[var(--bg-surface-subtle)]',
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
        'flex min-h-[84px] w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3.5 py-2.5 text-sm text-[var(--text-primary)] placeholder:text-[var(--text-muted)] transition-all hover:border-[var(--border-strong)] focus:outline-none focus:border-[var(--accent-brand)] focus:ring-3 focus:ring-[var(--accent-brand)]/15 disabled:cursor-not-allowed disabled:opacity-55 disabled:bg-[var(--bg-surface-subtle)]',
        className,
      )}
      {...props}
    />
  ),
);
Textarea.displayName = 'Textarea';

const EMPTY_OPTION_VALUE = '__EMPTY_VALUE__';

export interface SelectOption {
  value: string;
  label: string;
  disabled?: boolean;
}

export type RichSelectOption = SelectOption;

function readNodeText(node: React.ReactNode): string {
  if (node === null || node === undefined || typeof node === 'boolean') return '';
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(readNodeText).join('');
  if (React.isValidElement<{ children?: React.ReactNode }>(node)) {
    return readNodeText(node.props.children);
  }
  return '';
}

export function extractSelectOptions(children: React.ReactNode): SelectOption[] {
  const result: SelectOption[] = [];
  const seen = new Set<string>();

  const walk = (nodes: React.ReactNode) => {
    React.Children.forEach(nodes, (child) => {
      if (child === null || child === undefined || typeof child === 'boolean') return;
      if (Array.isArray(child)) {
        walk(child);
        return;
      }
      if (!React.isValidElement<Record<string, unknown>>(child)) return;
      if (child.type === React.Fragment) {
        walk(child.props.children as React.ReactNode);
        return;
      }
      if (child.type === 'option') {
        const label = readNodeText(child.props.children as React.ReactNode);
        const value = child.props.value !== undefined ? String(child.props.value) : label;
        if (seen.has(value)) return;
        seen.add(value);
        result.push({
          value,
          label,
          disabled: Boolean(child.props.disabled),
        });
      }
    });
  };

  walk(children);
  return result;
}

interface SelectControlProps {
  value?: string;
  defaultValue?: string;
  onValueChange?: (next: string) => void;
  options: SelectOption[];
  placeholder?: string;
  id?: string;
  name?: string;
  ariaLabel?: string;
  ariaDescribedBy?: string;
  ariaLabelledBy?: string;
  ariaInvalid?: React.AriaAttributes['aria-invalid'];
  ariaRequired?: boolean;
  title?: string;
  required?: boolean;
  disabled?: boolean;
  triggerRef?: React.Ref<HTMLButtonElement>;
  onBlur?: React.FocusEventHandler<HTMLButtonElement>;
  onFocus?: React.FocusEventHandler<HTMLButtonElement>;
  triggerClassName?: string;
  contentClassName?: string;
  mapEmptyOption?: boolean;
}

function SelectControl({
  value,
  defaultValue,
  onValueChange,
  options,
  placeholder = '请选择…',
  id,
  name,
  ariaLabel,
  ariaDescribedBy,
  ariaLabelledBy,
  ariaInvalid,
  ariaRequired,
  title,
  required,
  disabled = false,
  triggerRef,
  onBlur,
  onFocus,
  triggerClassName,
  contentClassName,
  mapEmptyOption = true,
}: SelectControlProps) {
  const isControlled = value !== undefined;
  const encode = (v: string | undefined): string | undefined => {
    if (v === undefined) return undefined;
    if (mapEmptyOption && v === '') return EMPTY_OPTION_VALUE;
    return v;
  };
  const currentValue = isControlled ? value : defaultValue;
  const selectedOpt = options.find((o) => o.value === currentValue);
  const rootProps = isControlled
    ? { value: encode(value) }
    : defaultValue !== undefined
      ? { defaultValue: encode(defaultValue) }
      : {};

  return (
    <SelectPrimitive.Root
      {...rootProps}
      name={name}
      required={required}
      disabled={disabled}
      onValueChange={(v) => onValueChange?.(mapEmptyOption && v === EMPTY_OPTION_VALUE ? '' : v)}
    >
      <SelectPrimitive.Trigger
        ref={triggerRef}
        id={id}
        aria-label={ariaLabel}
        aria-describedby={ariaDescribedBy}
        aria-labelledby={ariaLabelledBy}
        aria-invalid={ariaInvalid}
        aria-required={ariaRequired ?? required ?? undefined}
        onBlur={onBlur}
        onFocus={onFocus}
        title={title ?? selectedOpt?.label}
        className={cn(
          'inline-flex h-9.5 w-full min-w-0 max-w-full items-center justify-between gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 text-left text-sm text-[var(--text-primary)] transition-all focus-ring hover:border-[var(--border-strong)] data-[state=open]:border-[var(--border-strong)] data-[state=open]:ring-2 data-[state=open]:ring-[var(--accent-soft)] data-[placeholder]:text-[var(--text-muted)] disabled:cursor-not-allowed disabled:opacity-55 disabled:bg-[var(--bg-surface-subtle)] cursor-pointer',
          triggerClassName,
        )}
      >
        <span className="min-w-0 truncate whitespace-nowrap">
          <SelectPrimitive.Value placeholder={placeholder}>
            {selectedOpt ? selectedOpt.label : placeholder}
          </SelectPrimitive.Value>
        </span>
        <SelectPrimitive.Icon asChild>
          <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)] transition-transform duration-150" />
        </SelectPrimitive.Icon>
      </SelectPrimitive.Trigger>
      <SelectPrimitive.Portal>
        <SelectPrimitive.Content
          position="popper"
          sideOffset={6}
          collisionPadding={12}
          className={cn(
            'z-[60] max-h-[min(320px,60dvh,var(--radix-select-content-available-height))] min-w-[var(--radix-select-trigger-width)] max-w-[min(360px,calc(100vw-24px))] overflow-hidden rounded-2xl border border-[var(--border-subtle)] glass-popover animate-dialog-in',
            contentClassName,
          )}
        >
          <SelectPrimitive.Viewport className="min-h-0 overflow-y-auto p-1.5">
            {options.map((opt) => {
              const itemVal = mapEmptyOption && opt.value === '' ? EMPTY_OPTION_VALUE : opt.value;
              return (
                <SelectPrimitive.Item
                  key={itemVal}
                  value={itemVal}
                  disabled={opt.disabled}
                  className="relative flex w-full cursor-pointer select-none items-center justify-between gap-2 rounded-xl py-2 pl-2.5 pr-8 text-xs text-[var(--text-primary)] outline-none transition-colors data-[disabled]:pointer-events-none data-[disabled]:opacity-45 data-[highlighted]:bg-[var(--bg-hover)] data-[state=checked]:font-semibold"
                >
                  <SelectPrimitive.ItemText>
                    <span className="block break-words whitespace-normal leading-snug">{opt.label}</span>
                  </SelectPrimitive.ItemText>
                  <SelectPrimitive.ItemIndicator className="absolute right-2.5 inline-flex items-center">
                    <Check className="h-3.5 w-3.5 text-[var(--accent-brand)]" />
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

export interface SelectProps {
  value?: string | number | readonly string[];
  defaultValue?: string | number | readonly string[];
  onChange?: (e: React.ChangeEvent<HTMLSelectElement>) => void;
  onValueChange?: (next: string) => void;
  onBlur?: React.FocusEventHandler<HTMLButtonElement>;
  onFocus?: React.FocusEventHandler<HTMLButtonElement>;
  disabled?: boolean;
  required?: boolean;
  name?: string;
  id?: string;
  title?: string;
  placeholder?: string;
  'aria-label'?: string;
  'aria-describedby'?: string;
  'aria-labelledby'?: string;
  'aria-invalid'?: React.AriaAttributes['aria-invalid'];
  'aria-required'?: boolean;
  className?: string;
  wrapperClassName?: string;
  contentClassName?: string;
  children?: React.ReactNode;
}

export const Select = React.forwardRef<HTMLButtonElement, SelectProps>(function Select(
  {
    value,
    defaultValue,
    onChange,
    onValueChange,
    onBlur,
    onFocus,
    disabled,
    required,
    name,
    id,
    title,
    placeholder,
    'aria-label': ariaLabel,
    'aria-describedby': ariaDescribedBy,
    'aria-labelledby': ariaLabelledBy,
    'aria-invalid': ariaInvalid,
    'aria-required': ariaRequired,
    className,
    wrapperClassName,
    contentClassName,
    children,
  },
  ref,
) {
  const rawOptions = React.useMemo(() => extractSelectOptions(children), [children]);
  const emptyOption = rawOptions.find((o) => o.value === '');
  const omitEmptyForRequired = Boolean(emptyOption && required);
  const options = omitEmptyForRequired ? rawOptions.filter((o) => o.value !== '') : rawOptions;

  const normalize = (v: SelectProps['value']): string | undefined => {
    if (v === undefined || v === null) return undefined;
    if (Array.isArray(v)) return v[0] !== undefined ? String(v[0]) : '';
    return String(v);
  };

  const strValue = normalize(value);
  const strDefaultValue = normalize(defaultValue);

  return (
    <div className={cn('relative inline-flex w-full min-w-0 items-center', wrapperClassName)}>
      <SelectControl
        value={strValue}
        defaultValue={strDefaultValue}
        options={options}
        placeholder={placeholder ?? (omitEmptyForRequired ? emptyOption?.label : undefined) ?? '请选择…'}
        mapEmptyOption={!omitEmptyForRequired}
        id={id}
        name={name}
        title={title}
        ariaLabel={ariaLabel}
        ariaDescribedBy={ariaDescribedBy}
        ariaLabelledBy={ariaLabelledBy}
        ariaInvalid={ariaInvalid}
        ariaRequired={ariaRequired}
        required={required}
        disabled={disabled}
        triggerRef={ref}
        onBlur={onBlur}
        onFocus={onFocus}
        triggerClassName={className}
        contentClassName={contentClassName}
        onValueChange={(actual) => {
          onValueChange?.(actual);
          if (onChange) {
            const synthetic = {
              target: { value: actual, name: name ?? '' },
              currentTarget: { value: actual, name: name ?? '' },
            } as React.ChangeEvent<HTMLSelectElement>;
            onChange(synthetic);
          }
        }}
      />
    </div>
  );
});
Select.displayName = 'Select';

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
  return (
    <SelectControl
      value={value}
      onValueChange={onValueChange}
      options={options}
      placeholder={placeholder}
      ariaLabel={ariaLabel}
      disabled={disabled}
      mapEmptyOption
      triggerClassName={cn('text-xs font-medium', triggerClassName)}
      contentClassName={contentClassName}
    />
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
  ariaLabel,
  className,
}: {
  checked: boolean;
  indeterminate?: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  label?: React.ReactNode;
  ariaLabel?: string;
  className?: string;
}) {
  const ref = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => {
    if (ref.current) ref.current.indeterminate = indeterminate;
  }, [indeterminate]);

  const active = checked || indeterminate;

  return (
    <label
      className={cn(
        'group inline-flex items-center gap-2.5 text-sm text-[var(--text-primary)] select-none',
        disabled ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer',
        className,
      )}
    >
      <span className="relative inline-flex h-[18px] w-[18px] shrink-0 items-center justify-center">
        <input
          ref={ref}
          type="checkbox"
          checked={checked}
          disabled={disabled}
          aria-label={ariaLabel}
          onChange={(e) => onChange(e.target.checked)}
          className="peer sr-only"
        />
        <span
          aria-hidden="true"
          className={cn(
            'flex h-[18px] w-[18px] items-center justify-center rounded-[6px] border transition-all duration-150 peer-focus-visible:ring-2 peer-focus-visible:ring-[var(--accent-brand)] peer-focus-visible:ring-offset-2 peer-focus-visible:ring-offset-[var(--bg-surface)]',
            active
              ? 'border-[#111113] bg-[#111113] text-white dark:border-[#f5f5f7] dark:bg-[#f5f5f7] dark:text-[#09090b]'
              : 'border-[var(--border-strong)] bg-[var(--bg-surface)] text-transparent group-hover:border-[var(--text-muted)]',
          )}
        >
          {indeterminate ? (
            <Minus className="h-3 w-3 stroke-[2.75]" />
          ) : checked ? (
            <Check className="h-3 w-3 stroke-[2.75]" />
          ) : null}
        </span>
      </span>
      {label !== undefined && <span className="min-w-0">{label}</span>}
    </label>
  );
}
