import type * as React from 'react'
import { Toaster as Sonner } from 'sonner'
import { CircleCheck, CircleX, Info, TriangleAlert, X } from '@/components/icons'
import { buttonVariants } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { toneClasses } from '@/components/ui/status-dot'
import { cn, focusRing, surface } from '@/lib/utils'

const action = cn(buttonVariants({ variant: 'secondary', size: 'sm' }), 'relative max-w-[40%] self-center')

// Sonner's own rules are unlayered, so they outrank utilities: the classes that must win over them are `!`.
const toast = cn(
  surface,
  focusRing,
  'group flex w-(--width) items-center gap-2.75 py-3.25 pr-9 pl-3.5 font-sans text-ui shadow-overlay! focus-visible:outline-2! focus-visible:outline-focus!',
  // A wash of the tone over the raised fill, and the tone's ring in place of the neutral one.
  'data-[type=error]:bg-[color-mix(in_srgb,var(--state-failed)_var(--tone-wash),var(--raised))] data-[type=error]:shadow-overlay-failed!',
  'data-[type=warning]:bg-[color-mix(in_srgb,var(--state-warning)_var(--tone-wash),var(--raised))] data-[type=warning]:shadow-overlay-warning!',
  // Arrives sliding 12px in from the right; the stack's own moves glide.
  '[transition:transform_var(--duration-glide)_var(--ease-glide),height_var(--duration-glide)_var(--ease-glide),opacity_var(--duration-250)_var(--ease-enter),translate_var(--duration-250)_var(--ease-enter)]! data-[mounted=false]:translate-x-(--slide-toast) data-[mounted=true]:translate-x-0 data-[mounted=false]:[--y:translateY(0)]! data-[swiping=true]:transition-none! motion-reduce:transition-none!',
  // Folded, the toasts behind the newest peek 10px each at 0.97 and 0.95, their content hidden; a fourth waits unseen.
  'data-[expanded=false]:data-[front=false]:*:opacity-0 data-[expanded=false]:data-[index=1]:[--scale:(-1*var(--scale-press))]! data-[expanded=false]:data-[index=2]:[--scale:(-1*var(--scale-enter))]! data-[expanded=false]:data-[index=3]:opacity-0! data-[expanded=false]:data-[index=3]:pointer-events-none',
)

export function Toaster(props: React.ComponentProps<typeof Sonner>) {
  return (
    <Sonner
      style={{ '--width': '372px' } as React.CSSProperties}
      gap={10}
      duration={5000}
      closeButton
      icons={{
        success: <CircleCheck className="text-state-done" />,
        error: <CircleX className="text-state-failed" />,
        info: <Info className="text-(--accent-mark)" />,
        warning: <TriangleAlert className={toneClasses('warning').text} />,
        loading: <Spinner className="size-4" />,
        close: <X className="size-3" />,
      }}
      {...props}
      toastOptions={{
        unstyled: true,
        closeButtonAriaLabel: 'Dismiss',
        classNames: {
          toast,
          // As tall as the title's line, so the mark sits on its first line.
          icon: 'flex h-5 w-4 shrink-0 items-center self-start [&>svg]:size-4',
          content: 'flex min-w-0 flex-1 flex-col gap-0.5',
          title: 'font-medium break-words',
          description: 'text-ui-sm break-words text-muted',
          actionButton: action,
          cancelButton: action,
          closeButton: cn(
            focusRing,
            // Sonner paints its close button in its own theme colours even when unstyled.
            'absolute top-2 right-2 grid size-5.5 place-items-center rounded-control-sm bg-transparent! text-icon-faint! opacity-0 transition-opacity hover:bg-hover! hover:text-text!',
            'group-hover:opacity-100 group-focus-within:opacity-100 group-data-[type=error]:opacity-100 coarse:opacity-100 coarse:after:absolute coarse:after:-inset-2.75 motion-reduce:transition-none',
          ),
        },
      }}
    />
  )
}
