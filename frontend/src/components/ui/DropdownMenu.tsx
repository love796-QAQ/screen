import * as React from 'react';
import * as DropdownMenuPrimitive from '@radix-ui/react-dropdown-menu';
import * as DialogPrimitive from '@radix-ui/react-dialog';
import { X } from 'lucide-react';
import { cn } from '@/lib/cn';

export interface MenuItem {
  key: string;
  label: string;
  icon?: React.ReactNode;
  danger?: boolean;
  disabled?: boolean;
  dividerBefore?: boolean;
  onSelect: () => void;
}

const noop = () => {};

export function DropdownMenu({
  trigger,
  title,
  items,
  align = 'right',
}: {
  trigger: (props: { open: boolean; toggle: () => void; ref: React.RefObject<HTMLButtonElement | null> }) => React.ReactNode;
  title?: string;
  items: MenuItem[];
  align?: 'left' | 'right';
}) {
  const [open, setOpen] = React.useState(false);
  const [isMobile, setIsMobile] = React.useState(false);
  const triggerRef = React.useRef<HTMLButtonElement | null>(null);

  React.useEffect(() => {
    const mq = window.matchMedia('(max-width: 760px)');
    const update = () => setIsMobile(mq.matches);
    update();
    mq.addEventListener?.('change', update);
    return () => mq.removeEventListener?.('change', update);
  }, []);

  const visibleItems = items.filter(Boolean);

  if (isMobile) {
    return (
      <DialogPrimitive.Root open={open} onOpenChange={setOpen}>
        <DialogPrimitive.Trigger asChild>
          {trigger({ open, toggle: noop, ref: triggerRef })}
        </DialogPrimitive.Trigger>
        <DialogPrimitive.Portal>
          <DialogPrimitive.Overlay className="fixed inset-0 z-50 bg-slate-950/50 backdrop-blur-[1px] animate-fade-in" />
          <DialogPrimitive.Content
            className="fixed inset-x-0 bottom-0 z-50 w-full rounded-t-2xl border-t border-[var(--border-subtle)] bg-[var(--bg-surface)] pb-safe shadow-2xl animate-sheet-in focus:outline-none"
          >
            <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-4 py-3">
              <DialogPrimitive.Title className="truncate text-sm font-semibold text-[var(--text-primary)]">
                {title || '操作'}
              </DialogPrimitive.Title>
              <DialogPrimitive.Close
                aria-label="关闭操作面板"
                className="flex h-9 w-9 items-center justify-center rounded-lg text-[var(--text-muted)] hover:bg-[var(--bg-hover)] focus-ring"
              >
                <X className="h-4.5 w-4.5" />
              </DialogPrimitive.Close>
            </div>
            <div className="max-h-[60dvh] overflow-y-auto p-2">
              {visibleItems.map((item) => (
                <React.Fragment key={item.key}>
                  {item.dividerBefore && <div className="my-1.5 h-px bg-[var(--border-subtle)]" />}
                  <button
                    type="button"
                    disabled={item.disabled}
                    onClick={() => {
                      setOpen(false);
                      item.onSelect();
                    }}
                    className={cn(
                      'flex w-full min-h-[44px] items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm font-medium transition-colors disabled:opacity-45',
                      item.danger
                        ? 'text-rose-600 dark:text-rose-400 active:bg-rose-50 dark:active:bg-rose-950/40'
                        : 'text-[var(--text-primary)] active:bg-[var(--bg-hover)]',
                    )}
                  >
                    {item.icon && <span className="shrink-0 opacity-80">{item.icon}</span>}
                    <span className="truncate">{item.label}</span>
                  </button>
                </React.Fragment>
              ))}
            </div>
          </DialogPrimitive.Content>
        </DialogPrimitive.Portal>
      </DialogPrimitive.Root>
    );
  }

  return (
    <DropdownMenuPrimitive.Root open={open} onOpenChange={setOpen}>
      <DropdownMenuPrimitive.Trigger asChild>
        {trigger({ open, toggle: noop, ref: triggerRef })}
      </DropdownMenuPrimitive.Trigger>
      <DropdownMenuPrimitive.Portal>
        <DropdownMenuPrimitive.Content
          align={align === 'left' ? 'start' : 'end'}
          sideOffset={6}
          collisionPadding={8}
          className="z-50 min-w-[196px] max-w-[280px] rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-1.5 shadow-xl animate-dialog-in focus:outline-none"
        >
          {visibleItems.map((item) => (
            <React.Fragment key={item.key}>
              {item.dividerBefore && (
                <DropdownMenuPrimitive.Separator className="my-1 h-px bg-[var(--border-subtle)]" />
              )}
              <DropdownMenuPrimitive.Item
                disabled={item.disabled}
                onSelect={() => item.onSelect()}
                className={cn(
                  'flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-xs font-medium outline-none transition-colors cursor-pointer data-[disabled]:opacity-45 data-[disabled]:pointer-events-none',
                  item.danger
                    ? 'text-rose-600 dark:text-rose-400 data-[highlighted]:bg-rose-50 dark:data-[highlighted]:bg-rose-950/40'
                    : 'text-[var(--text-primary)] data-[highlighted]:bg-[var(--bg-hover)]',
                )}
              >
                {item.icon && <span className="shrink-0 text-[var(--text-muted)]">{item.icon}</span>}
                <span className="truncate">{item.label}</span>
              </DropdownMenuPrimitive.Item>
            </React.Fragment>
          ))}
        </DropdownMenuPrimitive.Content>
      </DropdownMenuPrimitive.Portal>
    </DropdownMenuPrimitive.Root>
  );
}
