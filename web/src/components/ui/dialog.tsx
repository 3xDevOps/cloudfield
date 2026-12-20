import { Dialog as DialogPrimitive } from 'radix-ui'
import type * as React from 'react'
import { X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { cn, surface } from '@/lib/utils'

function Dialog(props: React.ComponentProps<typeof DialogPrimitive.Root>) {
  return <DialogPrimitive.Root data-slot="dialog" {...props} />
}

function DialogTrigger(props: React.ComponentProps<typeof DialogPrimitive.Trigger>) {
  return <DialogPrimitive.Trigger data-slot="dialog-trigger" {...props} />
}

function DialogPortal(props: React.ComponentProps<typeof DialogPrimitive.Portal>) {
  return <DialogPrimitive.Portal data-slot="dialog-portal" {...props} />
}

export const overlayClass = 'fixed inset-0 z-50 bg-scrim animate-scrim-in motion-reduce:animate-none'

function DialogOverlay({ className, ...props }: React.ComponentProps<typeof DialogPrimitive.Overlay>) {
  return <DialogPrimitive.Overlay data-slot="dialog-overlay" className={cn(overlayClass, className)} {...props} />
}

const bottomSheet = 'inset-x-0 bottom-[var(--keyboard-inset,0px)] max-h-[calc(100dvh-52px-var(--keyboard-inset,0px))] rounded-b-none pb-[calc(0.875rem+env(safe-area-inset-bottom))] animate-sheet-up'

type DialogVariant = 'center' | 'bottom' | 'side'

/** `sm` confirms one consequence, `md` is the default, `lg` holds a wide form or a composer. */
export type DialogSize = 'sm' | 'md' | 'lg'

const widths: Record<DialogSize, string> = { sm: 'max-w-100', md: 'max-w-120', lg: 'max-w-160' }

export function dialogContentClass(variant: DialogVariant = 'center', side: 'left' | 'right' = 'right', size: DialogSize = 'md') {
  return cn(
    surface,
    'fixed z-50 rounded-dialog shadow-dialog outline-none [-webkit-app-region:no-drag] motion-reduce:animate-none',
    variant !== 'side' && 'grid gap-3.5 overflow-y-auto px-4 pt-4 pb-3.5',
    variant === 'center' &&
      // The centring lives in `translate`, so the entrance's `transform` scale leaves it alone.
      `top-1/2 left-1/2 max-h-[calc(100dvh-48px)] w-[calc(100%-48px)] ${widths[size]} -translate-x-1/2 -translate-y-1/2 animate-dialog-in`,
    variant === 'center' &&
      'max-md:top-auto max-md:left-0 max-md:w-full max-md:max-w-none max-md:translate-x-0 max-md:translate-y-0 max-md:max-h-[calc(100dvh-52px-var(--keyboard-inset,0px))] max-md:inset-x-0 max-md:bottom-[var(--keyboard-inset,0px)] max-md:rounded-b-none max-md:pb-[calc(0.875rem+env(safe-area-inset-bottom))] motion-safe:max-md:animate-sheet-up',
    variant === 'bottom' && bottomSheet,
    variant === 'side' && 'inset-y-0 flex max-w-full flex-col overflow-hidden pt-[var(--safe-top)] pb-[env(safe-area-inset-bottom)]',
    variant === 'side' && side === 'left' && 'left-0 rounded-l-none pl-[env(safe-area-inset-left)] animate-sheet-left',
    variant === 'side' && side === 'right' && 'right-0 rounded-r-none pr-[env(safe-area-inset-right)] animate-sheet-right',
  )
}

function DialogContent({
  className,
  children,
  variant = 'center',
  side = 'right',
  size = 'md',
  showCloseButton = true,
  overlayClassName,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Content> & {
  variant?: DialogVariant
  side?: 'left' | 'right'
  size?: DialogSize
  showCloseButton?: boolean
  overlayClassName?: string
}) {
  return (
    <DialogPortal>
      <DialogOverlay className={overlayClassName} />
      <DialogPrimitive.Content
        data-slot="dialog-content"
        data-variant={variant}
        className={cn(dialogContentClass(variant, side, size), className)}
        {...props}
      >
        {children}
        {showCloseButton && (
          <DialogPrimitive.Close asChild>
            {/* On touch the button grows to 44px; the smaller inset keeps its centre level with the title. */}
            <Button variant="ghost" size="icon-sm" label="Close" className="absolute top-3.5 right-3.5 size-6.5 rounded-control coarse:top-1.25 coarse:right-1.25">
              <X />
            </Button>
          </DialogPrimitive.Close>
        )}
      </DialogPrimitive.Content>
    </DialogPortal>
  )
}

/** Clears the close button, and stands 16px above the body. */
export const dialogHeaderClass = 'mb-0.5 flex min-w-0 flex-col gap-1 pr-9 text-left'

/**
 * `icon`: a 32px tile that names the dialog's kind beside its title, or a person's avatar; `danger` tints it for Delete
 * and Kill.
 */
export function DialogHeading({ icon, danger = false, children }: { icon?: React.ReactNode; danger?: boolean; children: React.ReactNode }) {
  if (!icon) return children
  return (
    <div className="flex min-w-0 items-start gap-3">
      <IconTile aria-hidden className={cn('size-8 [&_svg]:size-4', danger && 'bg-state-failed-soft text-state-failed')}>{icon}</IconTile>
      <div className="flex min-w-0 flex-1 flex-col gap-1 pt-1">{children}</div>
    </div>
  )
}

function DialogHeader({ className, icon, danger, children, ...props }: React.ComponentProps<'div'> & { icon?: React.ReactNode; danger?: boolean }) {
  return (
    <div data-slot="dialog-header" className={cn(dialogHeaderClass, className)} {...props}>
      <DialogHeading icon={icon} danger={danger}>{children}</DialogHeading>
    </div>
  )
}

/** Cancel, then the main action last; on a phone's sheet they stack full width, the main action on top. */
export const dialogFooterClass = 'mt-1 flex flex-col-reverse gap-2 md:flex-row md:items-center md:justify-end'

// The footer stays at the dialog's bottom edge over a long body; the
// negative offset and margins reach over the dialog's own bottom padding.
export const stickyFooterClass = 'sticky -bottom-3.5 z-10 -mx-4 -mb-3.5 border-t border-seam bg-raised px-4 py-3.5 max-md:-bottom-[calc(0.875rem+env(safe-area-inset-bottom))] max-md:-mb-[calc(0.875rem+env(safe-area-inset-bottom))] max-md:pb-[calc(0.875rem+env(safe-area-inset-bottom))]'

function DialogFooter({
  className,
  showCloseButton = false,
  children,
  ...props
}: React.ComponentProps<'div'> & { showCloseButton?: boolean }) {
  return (
    <div data-slot="dialog-footer" className={cn(dialogFooterClass, className)} {...props}>
      {children}
      {showCloseButton && (
        <DialogPrimitive.Close asChild>
          <Button variant="secondary">Close</Button>
        </DialogPrimitive.Close>
      )}
    </div>
  )
}

export const dialogTitleClass = 'text-title text-text'
export const dialogDescriptionClass = 'text-ui text-muted'

function DialogTitle({ className, ...props }: React.ComponentProps<typeof DialogPrimitive.Title>) {
  return <DialogPrimitive.Title data-slot="dialog-title" className={cn(dialogTitleClass, className)} {...props} />
}

function DialogDescription({ className, ...props }: React.ComponentProps<typeof DialogPrimitive.Description>) {
  return (
    <DialogPrimitive.Description
      data-slot="dialog-description"
      className={cn(dialogDescriptionClass, className)}
      {...props}
    />
  )
}

export {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
}
