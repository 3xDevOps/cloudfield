import { AlertDialog as AlertDialogPrimitive } from 'radix-ui'
import type * as React from 'react'
import { type ButtonProps, buttonVariants } from '@/components/ui/button'
import {
  dialogContentClass,
  dialogDescriptionClass,
  dialogFooterClass,
  dialogHeaderClass,
  DialogHeading,
  type DialogSize,
  dialogTitleClass,
  overlayClass,
} from '@/components/ui/dialog'
import { Kbd } from '@/components/ui/kbd'
import { cn } from '@/lib/utils'

export function AlertDialog(props: React.ComponentProps<typeof AlertDialogPrimitive.Root>) {
  return <AlertDialogPrimitive.Root data-slot="alert-dialog" {...props} />
}

/** 400px by default: an alert confirms one consequence. */
export function AlertDialogContent({
  className,
  overlayClassName,
  size = 'sm',
  ...props
}: React.ComponentProps<typeof AlertDialogPrimitive.Content> & { overlayClassName?: string; size?: DialogSize }) {
  return (
    <AlertDialogPrimitive.Portal>
      <AlertDialogPrimitive.Overlay data-slot="alert-dialog-overlay" className={cn(overlayClass, overlayClassName)} />
      <AlertDialogPrimitive.Content
        data-slot="alert-dialog-content"
        className={cn(dialogContentClass('center', 'right', size), className)}
        {...props}
      />
    </AlertDialogPrimitive.Portal>
  )
}

// Radix scopes AlertDialog's context apart from Dialog's, so DialogFooter's close button would throw here.
export function AlertDialogHeader({ className, icon, danger, children, ...props }: React.ComponentProps<'div'> & { icon?: React.ReactNode; danger?: boolean }) {
  return (
    <div data-slot="alert-dialog-header" className={cn(dialogHeaderClass, 'pr-0', className)} {...props}>
      <DialogHeading icon={icon} danger={danger}>{children}</DialogHeading>
    </div>
  )
}

/**
 * An alert has no close button, so its footer says that Escape is the way out without acting. `escapeHint={false}`
 * where Escape does not keep it: the alert ignores Escape, or the action is already under way.
 */
export function AlertDialogFooter({
  className,
  escapeHint = true,
  children,
  ...props
}: React.ComponentProps<'div'> & { escapeHint?: boolean }) {
  return (
    <div data-slot="alert-dialog-footer" className={cn(dialogFooterClass, className)} {...props}>
      {escapeHint && (
        <span aria-hidden data-slot="escape-hint" className="mr-auto flex min-w-0 shrink items-center gap-1 overflow-hidden text-ui-sm whitespace-nowrap text-muted max-md:hidden coarse:hidden">
          <Kbd>Esc</Kbd>
          keeps it
        </span>
      )}
      {children}
    </div>
  )
}

export function AlertDialogTitle({ className, ...props }: React.ComponentProps<typeof AlertDialogPrimitive.Title>) {
  return (
    <AlertDialogPrimitive.Title data-slot="alert-dialog-title" className={cn(dialogTitleClass, className)} {...props} />
  )
}

export function AlertDialogDescription({
  className,
  ...props
}: React.ComponentProps<typeof AlertDialogPrimitive.Description>) {
  return (
    <AlertDialogPrimitive.Description
      data-slot="alert-dialog-description"
      className={cn(dialogDescriptionClass, className)}
      {...props}
    />
  )
}

/** The main action: `danger` only when it loses something. */
export function AlertDialogAction({
  className,
  variant = 'primary',
  ...props
}: React.ComponentProps<typeof AlertDialogPrimitive.Action> & Pick<ButtonProps, 'variant'>) {
  return (
    <AlertDialogPrimitive.Action
      data-slot="alert-dialog-action"
      className={cn(buttonVariants({ variant }), className)}
      {...props}
    />
  )
}

export function AlertDialogCancel({ className, ...props }: React.ComponentProps<typeof AlertDialogPrimitive.Cancel>) {
  return (
    <AlertDialogPrimitive.Cancel
      data-slot="alert-dialog-cancel"
      className={cn(buttonVariants({ variant: 'secondary' }), className)}
      {...props}
    />
  )
}
