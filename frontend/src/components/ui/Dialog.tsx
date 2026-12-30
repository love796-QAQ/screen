import * as React from 'react';
import * as DialogPrimitive from '@radix-ui/react-dialog';
import { X } from 'lucide-react';
import { cn } from '@/lib/cn';

export interface DialogProps {
  open: boolean;
  onClose: () => void;
  title?: React.ReactNode;
  description?: React.ReactNode;
  size?: 'sm' | 'md' | 'lg' | 'xl' | '2xl';
  dismissible?: boolean;
  children: React.ReactNode;
  footer?: React.ReactNode;
  className?: string;
}

const SIZE_CLASSES: Record<string, string> = {
  sm: 'sm:max-w-md',
  md: 'sm:max-w-lg',
  lg: 'sm:max-w-2xl',
  xl: 'sm:max-w-3xl',
  '2xl': 'sm:max-w-4xl',
};

export function Dialog({
  open,
  onClose,
  title,
  description,
  size = 'md',
  dismissible = true,
  children,
  footer,
  className,
}: DialogProps) {
  return (
    <DialogPrimitive.Root
      open={open}
      onOpenChange={(next) => {
        if (!next && dismissible) onClose();
      }}
    >
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="fixed inset-0 z-50 bg-slate-950/50 backdrop-blur-[2px] animate-fade-in" />
        <div className="fixed inset-0 z-50 flex items-end justify-center sm:items-center sm:p-4 pointer-events-none">
          <DialogPrimitive.Content
            onPointerDownOutside={(e) => {
              if (!dismissible) e.preventDefault();
            }}
            onInteractOutside={(e) => {
              if (!dismissible) e.preventDefault();
            }}
            onEscapeKeyDown={(e) => {
              if (!dismissible) e.preventDefault();
            }}
            aria-describedby={description ? undefined : undefined}
            className={cn(
              'pointer-events-auto relative z-10 flex w-full max-h-[90dvh] flex-col overflow-hidden rounded-t-2xl sm:rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] shadow-2xl animate-sheet-in sm:animate-dialog-in focus:outline-none',
              SIZE_CLASSES[size],
              className,
            )}
          >
            {(title || dismissible) && (
              <div className="flex items-start justify-between gap-4 border-b border-[var(--border-subtle)] px-5 py-4 shrink-0">
                <div className="min-w-0">
                  {title ? (
                    <DialogPrimitive.Title className="text-base font-semibold text-[var(--text-primary)] leading-6 break-words">
                      {title}
                    </DialogPrimitive.Title>
                  ) : (
                    <DialogPrimitive.Title className="sr-only">对话框</DialogPrimitive.Title>
                  )}
                  {description && (
                    <DialogPrimitive.Description className="mt-1 text-xs text-[var(--text-muted)] leading-relaxed break-words">
                      {description}
                    </DialogPrimitive.Description>
                  )}
                </div>
                {dismissible && (
                  <DialogPrimitive.Close
                    aria-label="关闭弹窗"
                    className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] cursor-pointer focus-ring"
                  >
                    <X className="h-4 w-4" />
                  </DialogPrimitive.Close>
                )}
              </div>
            )}
            <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">{children}</div>
            {footer && (
              <div className="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-5 py-3 pb-safe sm:pb-3 shrink-0 rounded-b-none sm:rounded-b-2xl">
                {footer}
              </div>
            )}
          </DialogPrimitive.Content>
        </div>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
