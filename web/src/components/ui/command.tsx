"use client"

import * as React from "react"
import { Command as CommandPrimitive } from "cmdk"
import { Search } from '@/components/icons'

import { cn } from "@/lib/utils"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"

function Command({
  className,
  ...props
}: React.ComponentProps<typeof CommandPrimitive>) {
  return (
    <CommandPrimitive
      data-slot="command"
      className={cn(
        'flex min-h-0 h-auto w-full flex-col overflow-hidden rounded-panel bg-raised text-text',
        className,
      )}
      {...props}
    />
  )
}

function CommandDialog({
  title = "Command Palette",
  description = "Search for a command to run…",
  children,
  className,
  showCloseButton = true,
  shouldFilter,
  onOpenAutoFocus,
  onCloseAutoFocus,
  ...props
}: React.ComponentProps<typeof Dialog> & {
  title?: string
  description?: string
  className?: string
  showCloseButton?: boolean
  shouldFilter?: boolean
  onOpenAutoFocus?: React.ComponentProps<typeof DialogContent>['onOpenAutoFocus']
  onCloseAutoFocus?: React.ComponentProps<typeof DialogContent>['onCloseAutoFocus']
}) {
  return (
    <Dialog {...props}>
      <DialogContent
        size="lg"
        onOpenAutoFocus={(event) => {
          onOpenAutoFocus?.(event)
          if (event.defaultPrevented) return
          // Skip Radix's walk through every option; its focus trap stays active.
          const input = (event.target as HTMLElement).querySelector<HTMLInputElement>('[cmdk-input]')
          if (input) {
            input.focus({ preventScroll: true })
            if (document.activeElement === input) event.preventDefault()
          }
        }}
        onCloseAutoFocus={onCloseAutoFocus}
        // One pane 84px from the top; the search row is 50px and the list scrolls in what is left.
        className={cn(
          'top-21 bottom-auto my-0 min-h-0 max-h-[calc(100dvh-108px)] w-[calc(100%-32px)] grid-rows-[auto_auto] gap-0 overflow-hidden p-0 origin-top [&_[cmdk-list]]:max-h-[min(520px,calc(100dvh-158px))] [&_[data-slot=command-input-wrapper]]:h-12.5',
          className,
        )}
        showCloseButton={showCloseButton}
      >
        {/* Radix needs the title inside the content, not beside it. */}
        <DialogHeader className="sr-only">
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <Command shouldFilter={shouldFilter} className="[&_[cmdk-group]:not([hidden])_~[cmdk-group]]:pt-0">
          {children}
        </Command>
      </DialogContent>
    </Dialog>
  )
}

function CommandInput({
  className,
  wrapperClassName,
  ...props
}: React.ComponentProps<typeof CommandPrimitive.Input> & { wrapperClassName?: string }) {
  return (
    <div
      data-slot="command-input-wrapper"
      className={cn('flex h-11 shrink-0 items-center gap-2.5 border-b border-seam px-3.5', wrapperClassName)}
    >
      <Search className="size-4 shrink-0 text-muted" />
      {/* The field and the list below it share one focus: the caret shows it, so the field draws no ring of its own. */}
      <CommandPrimitive.Input
        data-slot="command-input"
        className={cn(
          'flex h-full w-full bg-transparent text-ui outline-none placeholder:text-muted disabled:cursor-not-allowed disabled:opacity-muted',
          className,
        )}
        {...props}
      />
    </div>
  )
}

function CommandList({
  className,
  ...props
}: React.ComponentProps<typeof CommandPrimitive.List>) {
  return (
    <CommandPrimitive.List
      data-slot="command-list"
      className={cn(
        'max-h-[min(520px,calc(100dvh_-_2_*_var(--top-bar-height)_-_8px))] scroll-py-1 overflow-x-hidden overflow-y-auto',
        className,
      )}
      {...props}
    />
  )
}

function CommandEmpty({
  className,
  ...props
}: React.ComponentProps<typeof CommandPrimitive.Empty>) {
  return (
    <CommandPrimitive.Empty
      data-slot="command-empty"
      className={cn('py-4 text-center text-ui text-muted', className)}
      {...props}
    />
  )
}

function CommandGroup({
  className,
  ...props
}: React.ComponentProps<typeof CommandPrimitive.Group>) {
  return (
    <CommandPrimitive.Group
      data-slot="command-group"
      className={cn(
        'overflow-hidden p-1 text-text [&_[cmdk-group-heading]]:px-2.25 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:text-eyebrow [&_[cmdk-group-heading]]:text-muted',
        className,
      )}
      {...props}
    />
  )
}

function CommandSeparator({
  className,
  ...props
}: React.ComponentProps<typeof CommandPrimitive.Separator>) {
  return (
    <CommandPrimitive.Separator
      data-slot="command-separator"
      className={cn('-mx-1 h-px bg-seam', className)}
      {...props}
      aria-hidden="true"
    />
  )
}

function CommandItem({
  className,
  ...props
}: React.ComponentProps<typeof CommandPrimitive.Item>) {
  return (
    <CommandPrimitive.Item
      data-slot="command-item"
      className={cn(
        // The menu item's anatomy in a 36px row; the highlight moves at once, never gliding.
        'relative flex min-h-9 cursor-default items-center gap-2.25 rounded-control px-2.25 py-0 text-ui text-muted outline-hidden select-none coarse:min-h-11',
        'data-[selected=true]:bg-hover data-[selected=true]:text-text data-[selected=true]:[&_svg:not([class*="text-"])]:text-text',
        // Focus stays in the search field, and forced colours repaint the fill, so an outline marks the item Enter picks.
        'forced-colors:data-[selected=true]:outline-2 forced-colors:data-[selected=true]:-outline-offset-2 forced-colors:data-[selected=true]:outline-solid',
        'data-[disabled=true]:pointer-events-none data-[disabled=true]:text-icon-faint data-[disabled=true]:[&_svg]:opacity-50',
        '[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*="size-"])]:size-3.75 [&_svg:not([class*="text-"])]:text-icon-faint',
        className,
      )}
      {...props}
    />
  )
}

export {
  Command,
  CommandDialog,
  CommandInput,
  CommandList,
  CommandEmpty,
  CommandGroup,
  CommandItem,
  CommandSeparator,
}
