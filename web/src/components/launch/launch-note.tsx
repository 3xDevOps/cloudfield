import { Fragment, useId, useImperativeHandle, useRef, useState, type ReactNode, type Ref } from 'react'
import { ChevronRight, CircleCheck, CircleX, Info, TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent } from '@/components/ui/collapsible'
import { chevronTurn, cn } from '@/lib/utils'

export type NoteTone = 'failed' | 'done' | 'warning' | 'neutral'

const signs: Record<NoteTone, ReactNode> = {
  failed: <CircleX className="text-state-failed" />,
  done: <CircleCheck className="text-state-done" />,
  warning: <TriangleAlert className="text-state-warning" />,
  neutral: <Info className="text-icon-faint" />,
}

// Most urgent first; a freed sandbox keeps the place of the launch failure it answers.
const urgency: Record<NoteTone, number> = { failed: 0, done: 0, warning: 1, neutral: 2 }

type NoteProps = { tone: NoteTone; title: string; action?: ReactNode; children?: ReactNode }

/** One of New session's notes: `title` is its first short sentence, `quick` its likeliest action in a word or two. */
export type Note = { key: string; tone: NoteTone; title: string; quick?: ReactNode; full: ReactNode }

/**
 * One note in full: the tone's sign, the sentence, `children` as the detail under it, and the one action at the
 * trailing end.
 */
export function LaunchNote({ tone, title, action, children }: NoteProps) {
  return (
    <div role={tone === 'failed' ? 'alert' : 'status'} data-tone={tone} className="flex min-w-0 items-start gap-2 text-ui-sm">
      <span aria-hidden className="grid h-6.5 w-4 shrink-0 place-items-center [&_svg]:size-3.5">{signs[tone]}</span>
      <div className="min-w-0 flex-1 py-1 break-words">
        <p className="text-text">{title}</p>
        {children && <div className="mt-0.5 text-muted">{children}</div>}
      </div>
      {action && <div className="flex shrink-0 flex-wrap items-center justify-end gap-2">{action}</div>}
    </div>
  )
}

export function note(key: string, { quick, ...props }: NoteProps & { quick?: ReactNode }): Note {
  return { key, tone: props.tone, title: props.title, quick, full: <LaunchNote {...props} /> }
}

/** A note's action on the drawer's closed line: a word or two, with the action's whole name as its name and tooltip. */
export function quickAction(word: string, name: string, onClick: () => void) {
  return <Button type="button" size="card" variant="secondary" aria-label={name} hint={name} onClick={onClick}>{word}</Button>
}

/**
 * New session's notes as a drawer under the options. Closed, one line: the most urgent note's sign, its title cut at a
 * word, its quick action, how many more wait, and the chevron; the line is the toggle. Open, every note in full, most
 * urgent first. `openOn` opens it, without the glide, each time it turns to a new value. `ref` closes it and says
 * whether it was open, so the page's Escape closes it before it leaves.
 */
export function NotesDrawer({ notes, ...props }: DrawerProps) {
  return notes.length ? <Drawer notes={[...notes].sort((a, b) => urgency[a.tone] - urgency[b.tone])} {...props} /> : null
}

type DrawerProps = { notes: Note[]; openOn?: string | null; ref?: Ref<() => boolean> }

function Drawer({ notes, openOn, ref }: DrawerProps) {
  const id = useId()
  const root = useRef<HTMLDivElement>(null)
  const toggle = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState<'pressed' | 'opened' | false>(openOn ? 'opened' : false)
  const [opener, setOpener] = useState(openOn)
  if (opener !== openOn) {
    setOpener(openOn)
    if (openOn) setOpen('opened')
  }
  const [top] = notes as [Note]
  const failed = notes.filter((item) => item.tone === 'failed')
  useImperativeHandle(ref, () => () => {
    if (!open) return false
    if (root.current?.contains(document.activeElement)) toggle.current?.focus()
    setOpen(false)
    return true
  }, [open])
  return (
    <Collapsible ref={root} data-slot="launch-notes" open={!!open} className="px-2 pb-2 text-ui-sm">
      <div className="relative flex h-7.5 items-center gap-2 px-1 coarse:h-11">
        <Button
          ref={toggle}
          type="button"
          variant="ghost"
          aria-label={`Notes: ${notes.length}`}
          aria-expanded={!!open}
          aria-controls={id}
          className="absolute inset-0 size-auto pointer-fine:active:not-aria-disabled:scale-100"
          onClick={() => setOpen(open ? false : 'pressed')}
        />
        <span aria-hidden className="pointer-events-none relative grid w-4 shrink-0 place-items-center [&_svg]:size-3.5">{!open && signs[top.tone]}</span>
        {open ? <span className="pointer-events-none relative min-w-0 flex-1 truncate text-muted">{notes.length === 1 ? '1 note' : `${notes.length} notes`}</span> : (
          // Each word is one box, so the line ends at a whole word before its ellipsis.
          <span aria-hidden={top.tone === 'failed' || undefined} data-slot="notes-title" className={cn('pointer-events-none relative min-w-0 flex-1 truncate', top.tone === 'neutral' ? 'text-muted' : 'text-text')}>
            {top.title.split(' ').map((word, at) => <span key={at} className="inline-block whitespace-pre">{at ? ` ${word}` : word}</span>)}
          </span>
        )}
        {!open && top.quick && <span className="relative flex shrink-0">{top.quick}</span>}
        {!open && notes.length > 1 && <span aria-hidden className="pointer-events-none relative shrink-0 text-muted tabular-nums">+{notes.length - 1}</span>}
        <ChevronRight aria-hidden className={cn('pointer-events-none relative size-3.5 shrink-0 text-muted', chevronTurn, open && 'rotate-90')} />
      </div>
      {/* Closed, the notes are not in the page, so a failure still announces itself here. */}
      {!open && failed.length > 0 && <div className="sr-only">{failed.map((item) => <p key={item.key} role="alert">{item.title}</p>)}</div>}
      <CollapsibleContent id={id} className={cn('overflow-hidden', open === 'opened' && 'motion-safe:data-[state=open]:animate-none')}>
        <div className="flex flex-col gap-1 px-1 pt-0.5">{notes.map((item) => <Fragment key={item.key}>{item.full}</Fragment>)}</div>
      </CollapsibleContent>
    </Collapsible>
  )
}
