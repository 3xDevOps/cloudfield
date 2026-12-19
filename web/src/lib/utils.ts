import { clsx, type ClassValue } from 'clsx'
import { extendTailwindMerge } from 'tailwind-merge'

// Without the custom names, tailwind-merge reads `text-ui` as a text colour
// and drops it when a colour class follows, and keeps both of
// `rounded-control rounded-panel`, `animate-overlay-in animate-none` or
// `opacity-muted opacity-100`.
const twMerge = extendTailwindMerge({
  extend: {
    theme: {
      radius: ['chip', 'thumb', 'control-sm', 'control', 'panel', 'card', 'composer', 'dialog'],
      shadow: ['lit', 'sunk', 'panel', 'card', 'card-hover', 'button', 'thumb', 'keycap', 'field', 'field-hover', 'field-focus', 'field-invalid', 'overlay', 'overlay-failed', 'overlay-warning', 'dialog'],
      ease: ['hover', 'standard', 'enter', 'glide', 'press', 'pop', 'sheet'],
      animate: [
        'overlay-in',
        'fade-in',
        'swap-in',
        'toast-in',
        'count-pop',
        'dialog-in',
        'scrim-in',
        'sheet-up',
        'sheet-left',
        'sheet-left-out',
        'sheet-right',
        'expand-right',
        'collapsible-down',
        'collapsible-up',
        'entrance',
        'skeleton-sweep',
        'progress-sweep',
        'pop-in',
        'shake',
        'bob',
        'mark-turn',
        'mark-nudge',
        'mark-nod',
      ],
    },
    classGroups: {
      'font-size': [{ text: ['ui-xs', 'ui-sm', 'ui', 'prose', 'title', 'page-title', 'eyebrow', 'avatar', 'stat'] }],
      duration: [{ duration: ['instant', 'hover', 'press', 'release', 'popover', 'glide', 'expand', 'pulse'] }],
      opacity: [{ opacity: ['muted', 'track'] }],
      scale: [{ scale: ['press', 'popover', 'enter', 'lift', 'count'] }],
    },
  },
})

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

/** An outline, not a ring: forced-colors mode discards box shadows, and ring
 * classes already mean "selected" on some controls. */
export const focusRing =
  'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus focus-visible:transition-none'

/** For the control a dialog focuses when it opens: the ring shows though the keyboard did not move focus there. */
export const focusRingShown = 'focus:outline-2 focus:outline-offset-2 focus:outline-accent focus:transition-none'

export const focusRingInset =
  'focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-focus focus-visible:transition-none'

/** A disclosure marker that turns as its body opens. */
export const chevronTurn = 'transition-transform duration-200 ease-standard motion-reduce:transition-none'

export const surface = 'rounded-panel border border-transparent bg-raised text-text shadow-overlay'

/** A text field shows focus by its ring and the caret, never the sky outline; forced colours paint the hidden one. */
export const fieldFocus = 'focus-visible:outline-hidden focus-visible:shadow-field-focus focus-visible:transition-none'

/** Composed by `Input`, `Textarea`, `SelectTrigger` and `PopoverFieldTrigger`; only the sidebar's Search bar wears it by hand.
 * A text field adds `fieldFocus`; anything else adds `focusRing`. */
export const field = cn(
  'h-7 w-full rounded-control border border-transparent bg-canvas px-2 py-0 text-ui text-text shadow-field hover:shadow-field-hover coarse:h-11',
  'focus-visible:shadow-field-focus focus-visible:transition-none',
  'placeholder:text-muted aria-[invalid=true]:shadow-field-invalid',
  'disabled:cursor-not-allowed disabled:opacity-50',
  'read-only:cursor-default read-only:bg-chrome read-only:text-muted',
)

/** A random id. crypto.randomUUID exists only in a secure context; a phone on plain HTTP lacks it. */
export function randomID(prefix: string): string {
  return typeof crypto !== 'undefined' && 'randomUUID' in crypto ? crypto.randomUUID() : `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2)}`
}
