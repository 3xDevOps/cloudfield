import { clsx, type ClassValue } from 'clsx'
import { extendTailwindMerge } from 'tailwind-merge'

// Without the custom names, tailwind-merge reads `text-ui` as a text colour
// and drops it when a colour class follows, and keeps both of
// `rounded-control rounded-panel`, `animate-overlay-in animate-none` or
// `opacity-muted opacity-100`.
const twMerge = extendTailwindMerge({
  extend: {
    theme: {
      radius: ['xs', 'bar', 'chip', 'thumb', 'control-sm', 'control', 'panel', 'card', 'composer', 'dialog', 'column'],
      shadow: ['lit', 'sunk', 'panel', 'card', 'card-hover', 'card-chosen', 'chosen', 'button', 'hairline', 'composer', 'composer-focus', 'scrim-up', 'scrim-up-raised', 'thumb', 'keycap', 'field', 'field-hover', 'field-focus', 'field-invalid', 'overlay', 'overlay-failed', 'overlay-warning', 'dialog'],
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
        'mark-slide',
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

/** Menus, popovers, select lists and toasts; a dialog swaps in `rounded-dialog` and `shadow-dialog`. Forced-colors
 * mode drops shadows, so the edge comes back as an outline there, which, unlike a border, moves nothing inside. */
export const surface = 'rounded-panel bg-raised text-text shadow-overlay forced-colors:outline-1 forced-colors:outline-solid'

/** A text field shows focus by its ring and the caret, never the sky outline; forced colours paint the hidden one. */
export const fieldFocus = 'focus-visible:outline-hidden focus-visible:shadow-field-focus focus-visible:transition-none'

/** A text field adds `fieldFocus`; anything else drawn as a field adds `focusRing`. */
export const field = cn(
  'h-8 w-full rounded-control border border-transparent bg-canvas px-2.5 py-0 text-ui text-text shadow-field transition-shadow hover:shadow-field-hover motion-reduce:transition-none coarse:h-11',
  'focus-visible:shadow-field-focus focus-visible:transition-none',
  'placeholder:text-icon-faint aria-[invalid=true]:shadow-field-invalid',
  'disabled:cursor-not-allowed disabled:opacity-muted disabled:shadow-field read-only:cursor-default',
)

/** A picker drawn as a ghost pill in a composer's tools row; like a field trigger it adds `focusRing`. */
export const pill = cn(
  'inline-flex h-7.5 max-w-64 min-w-0 items-center gap-1.5 rounded-control px-2 text-ui text-text transition-colors hover:bg-hover data-[state=open]:bg-hover motion-reduce:transition-none coarse:h-11',
  'disabled:cursor-not-allowed disabled:opacity-muted disabled:hover:bg-transparent [&_svg]:shrink-0',
)

/** A random id. crypto.randomUUID exists only in a secure context; a phone on plain HTTP lacks it. */
export function randomID(prefix: string): string {
  return typeof crypto !== 'undefined' && 'randomUUID' in crypto ? crypto.randomUUID() : `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2)}`
}
