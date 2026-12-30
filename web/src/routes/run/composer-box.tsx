import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type * as React from 'react'
import { DictationNotice } from '@/components/dictation/dictation-notice'
import { useDictationState } from '@/components/dictation/state'
import { ArrowUp, CornerUpRight, ListPlus, Lock, MessagesSquare, Play, Square } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout, CalloutRow } from '@/components/ui/callout'
import { Kbd } from '@/components/ui/kbd'
import { Textarea } from '@/components/ui/textarea'
import { Tooltip } from '@/components/ui/tooltip'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { isPress, shortcutLabel, useKeybindings } from '@/lib/keybindings'
import { cn } from '@/lib/utils'
import { sendFold, shelfFold, toolsFloor, toolSquare } from '@/routes/run/composer-fold'
import { pillHint, saveComposerDraft, type Pill } from '@/routes/run/composer-state'
import { shelfItem } from '@/routes/run/session-bars'
import { sessionColumn } from '@/routes/run/session-rows'

export function ComposerFrame({ docked, children }: { docked?: boolean; children: React.ReactNode }) {
  return (
    <div className={cn('shrink-0 pb-[max(0px,calc(var(--keyboard-inset,0px)-env(safe-area-inset-bottom)))]', docked && 'border-t border-seam bg-canvas')}>
      <div data-slot="composer-frame" className={cn('flex flex-col gap-2.5', docked ? 'px-4 pt-2 pb-3.5' : cn(sessionColumn, 'pb-3.5'))}>{children}</div>
    </div>
  )
}

/**
 * The shelf over the text box or the gate, and under the box the session's strip on the composer's own fill. The shelf
 * starts 20px in from the box's leading edge, clear of its corner, and reaches that edge once its items need the room.
 * It tucks 14px behind the box, so the box's corners sit on its fill.
 */
function Shell({ shelf, stop, tray, children }: { shelf?: React.ReactNode; stop?: React.ReactNode; tray?: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="@container/composer">
      <div
        data-slot="composer-shelf"
        className="ml-auto grid w-fit max-w-full min-w-[calc(100%_-_--spacing(5))] grid-cols-[minmax(0,auto)_minmax(0,auto)_max-content_minmax(0,1fr)_max-content_minmax(0,max-content)] items-center rounded-t-composer bg-soft px-1 pt-0.75 pb-4.25 -mb-3.5 ring-1 ring-seam empty:hidden"
      >
        {shelf}
        {stop}
      </div>
      <div data-slot="composer" className="relative rounded-composer has-[[data-slot=composer-tray]]:bg-soft has-[[data-slot=composer-tray]]:ring-1 has-[[data-slot=composer-tray]]:ring-seam">
        {children}
        {tray}
      </div>
    </div>
  )
}

export function ErrorLine({ children, onDismiss }: { children: React.ReactNode; onDismiss: () => void }) {
  return (
    <Callout role="alert" tone="failed" actions={<Button type="button" size="sm" variant="secondary" onClick={onDismiss}>Dismiss</Button>}>
      {children}
    </Callout>
  )
}

// useResumeRun's refusal: `Resume failed: <the server's words>`, or with Retry or Start again for the verb.
const resumeRefusal = /^(Resume|Retry|Start again) failed: ([\s\S]+)$/

/** The draft's refusal, kept until Dismiss or the next press; a refused resume gets the row a failed wake has. */
/** `compact` keeps the reason at four lines on a phone too, as above a terminal. */
export function DraftFailure({ runID, failure, compact = false, onDismiss = () => saveComposerDraft(runID, { error: undefined }) }: { runID: string; failure: string | undefined; compact?: boolean; onDismiss?: () => void }) {
  if (!failure) return null
  const [, verb, reason] = resumeRefusal.exec(failure) ?? []
  if (reason) {
    return (
      <div role="alert">
        <CalloutRow tone="failed" title={`${verb} failed`} inline={reason} actions={<Button size="sm" variant="secondary" onClick={onDismiss}>Dismiss</Button>}>
          <p className={cn('max-h-[4lh] overflow-y-auto break-words', !compact && 'max-sm:max-h-[12lh]')}>{reason}</p>
        </CalloutRow>
      </div>
    )
  }
  return <ErrorLine onDismiss={onDismiss}>{failure}</ErrorLine>
}

/** The box when it takes no message: why, and the one action that lifts it. */
export function Closed({ runID, reason, action, failure, shelf, tray }: { runID: string; reason: string; action?: React.ReactNode; failure?: string; shelf?: React.ReactNode; tray?: React.ReactNode }) {
  return (
    <>
      <DraftFailure runID={runID} failure={failure} />
      <Shell shelf={shelf} tray={tray}>
        <div className="flex min-h-12 min-w-0 items-center gap-2.5 rounded-composer bg-canvas px-2.25 py-2 shadow-composer forced-colors:outline-1 forced-colors:outline-solid">
          <Lock aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
          <p role="status" className="min-w-0 flex-1 text-ui-sm text-muted">{reason}</p>
          {action}
        </div>
      </Shell>
    </>
  )
}

/**
 * Interrupt, or Stop waiting: away from Send, so a second press on Send never stops a turn. `shelf`: at the trailing
 * end of the composer's shelf, as one of its items; otherwise the gate's own button.
 */
export function StopButton({ pill, label, disabled, shelf, onClick }: { pill: 'interrupt' | 'stop-waiting'; label?: string; disabled: boolean; shelf?: boolean; onClick: () => void }) {
  const interrupt = pill === 'interrupt'
  return (
    <Button
      size={shelf ? 'card' : 'sm'}
      variant={shelf ? 'ghost' : 'secondary'}
      aria-label={interrupt ? 'Interrupt the agent' : 'Stop waiting for background work'}
      hint={pillHint[pill]}
      disabled={disabled}
      className={cn('hover:not-aria-disabled:bg-state-failed-soft', shelf ? cn(shelfItem, 'col-start-6 font-medium text-text') : 'h-7.5 gap-1.75 pr-2.5 pl-2.75')}
      onClick={onClick}
    >
      <Square aria-hidden className="size-2.5 fill-current text-state-failed" />
      <span className={cn(shelf && `truncate ${shelfFold.stop}`)}>{label ?? (interrupt ? 'Interrupt' : 'Stop waiting')}</span>
    </Button>
  )
}

export function ComposerBox({ textarea, label = 'Message the agent', autoFocus, collapsed, value, onIntent, onChange, onComposition, onCaret, onFocusChange, onSend, onQueue, onEscape, placeholder, describedBy, menu, onKeyDown, combobox, onPaste, readOnly, required, askDisabled, uploading, images, tools, send, shelf, stop, tray }: {
  textarea: React.RefObject<HTMLTextAreaElement | null>
  label?: string
  autoFocus?: boolean
  collapsed?: boolean
  value: string
  onIntent?: () => void
  onChange: (value: string, caret: number, composing: boolean) => void
  /** An input method starts composing, or has made its text one edit; the changes between come as `composing`. */
  onComposition?: (ended: HTMLTextAreaElement | undefined) => void
  onCaret?: (caret: number) => void
  onFocusChange: (focused: boolean) => void
  onSend: () => void
  onQueue?: () => void
  onEscape: () => void
  placeholder: string
  describedBy: string
  menu?: React.ReactNode
  onKeyDown?: (event: React.KeyboardEvent<HTMLTextAreaElement>) => void
  combobox?: { expanded: boolean; controls: string; active?: string }
  onPaste?: (event: React.ClipboardEvent<HTMLTextAreaElement>) => void
  readOnly?: boolean
  required?: boolean
  askDisabled?: boolean
  /** The one-line box hides the attachment chips, so its Send shows the upload. */
  uploading?: boolean
  images?: React.ReactNode
  /** The row under the text: the tools that fold as it narrows, which take the room `send` leaves. */
  tools: React.ReactNode
  /** Dictate and the send slot, at the row's trailing end. */
  send: React.ReactNode
  /** The session's to-dos, subagents and changed files, in the shelf over the box. */
  shelf?: React.ReactNode
  /** Interrupt or Stop waiting, at the shelf's trailing end. */
  stop?: React.ReactNode
  tray?: React.ReactNode
}) {
  const coarse = useMediaQuery(coarsePointer)
  const [focused, setFocused] = useState(false)
  const caretPlaced = useRef(false)
  // Focus can be automatic. Only a click or the first edit asks; a refusal isn't retried on every key.
  const asked = useRef(false)
  const intent = () => {
    if (readOnly || !onIntent) return
    asked.current = true
    onIntent()
  }
  const dictating = useDictationState(textarea).active
  const more = value.trimEnd().split('\n').length - 1
  useEffect(() => {
    if (autoFocus) textarea.current?.focus()
  }, [autoFocus, textarea])
  // A draft shows its first line.
  useLayoutEffect(() => {
    if (collapsed) textarea.current?.scrollTo(0, 0)
  }, [collapsed, textarea])
  // The box opens with its tools where the one line was pressed: for 400ms or until the pointer moves the tools take no press, or a double-click would open a menu.
  const [was, setWas] = useState(collapsed)
  const [opening, setOpening] = useState(false)
  if (was !== collapsed) {
    setWas(collapsed)
    setOpening(!collapsed)
  }
  useEffect(() => {
    if (!opening) return
    const done = () => setOpening(false)
    const timer = setTimeout(done, 400)
    window.addEventListener('pointermove', done, { once: true })
    return () => {
      clearTimeout(timer)
      window.removeEventListener('pointermove', done)
    }
  }, [opening])
  // The table stands plain keys down inside a field, so the textarea answers
  // Enter itself; this registration keeps Send listed in the shortcuts reference.
  useKeybindings('composer', focused && !coarse && !dictating ? {
    'composer-send': (event) => {
      event.preventDefault()
      onSend()
    },
    ...(onQueue ? {
      'composer-queue': (event: KeyboardEvent) => {
        event.preventDefault()
        onQueue()
      },
    } : {}),
  } : {})
  return (
    <div className="relative">
      <DictationNotice textarea={textarea} className="mb-2" />
      {menu}
      <Shell shelf={collapsed ? undefined : shelf} stop={collapsed ? undefined : stop} tray={collapsed ? undefined : tray}>
        <div
          className={cn(
            'relative rounded-composer bg-canvas transition-shadow duration-hover ease-hover motion-reduce:transition-none forced-colors:outline-1 forced-colors:outline-solid',
            focused ? 'shadow-composer-focus' : 'shadow-composer',
            collapsed ? 'flex items-center py-1 pr-1 pl-2.5' : 'px-2.5 pt-2.75 pb-2',
          )}
          onMouseDown={(event) => {
            if (opening && event.target === event.currentTarget) event.preventDefault()
          }}
        >
          {!collapsed && images}
          <Textarea
            variant="embedded"
            ref={textarea}
            aria-label={label}
            aria-describedby={describedBy}
            role={combobox ? 'combobox' : undefined}
            aria-expanded={combobox?.expanded}
            aria-controls={combobox?.expanded ? combobox.controls : undefined}
            aria-activedescendant={combobox?.active}
            aria-autocomplete={combobox ? 'list' : undefined}
            rows={collapsed ? 1 : 2}
            value={value}
            readOnly={readOnly}
            required={required}
            onPaste={onPaste}
            placeholder={collapsed ? 'Message the agent' : placeholder}
            className={cn(
              'resize-none px-1.5 py-px text-prose',
              collapsed ? 'my-1 h-5.5 min-h-0 flex-1 overflow-hidden py-0 whitespace-pre [mask-image:linear-gradient(to_right,black_calc(100%-1.5rem),transparent)] coarse:h-5.5' : 'min-h-11 [field-sizing:content] max-md:[--composer-lines:7.5rem]',
            )}
            style={{ maxHeight: 'var(--composer-lines, 180px)' }}
            onFocus={(event) => {
              // A textarea that mounts with a draft starts its caret before the text.
              if (!caretPlaced.current) {
                caretPlaced.current = true
                event.target.setSelectionRange(value.length, value.length)
                onCaret?.(value.length)
              }
              setFocused(true)
              onFocusChange(true)
            }}
            onClick={intent}
            onSelect={(event) => onCaret?.(event.currentTarget.selectionStart)}
            onBlur={() => {
              asked.current = false
              setFocused(false)
              onFocusChange(false)
            }}
            onChange={(event) => {
              if (!asked.current) intent()
              onChange(event.target.value, event.target.selectionStart, (event.nativeEvent as InputEvent).isComposing)
            }}
            onCompositionStart={() => onComposition?.(undefined)}
            onCompositionEnd={(event) => onComposition?.(event.currentTarget)}
            onKeyDown={(event) => {
              onKeyDown?.(event)
              if (event.defaultPrevented || event.nativeEvent.isComposing) return
              if (!coarse && isPress(event.nativeEvent, 'composer-send')) {
                event.preventDefault()
                if (!dictating) onSend()
              } else if (event.key === 'Escape' && !value.trim()) {
                event.preventDefault()
                onEscape()
              }
            }}
          />
          {collapsed ? (
            <>
              {more > 0 && <span className="shrink-0 px-1 text-ui-sm text-muted">+{more} {more === 1 ? 'line' : 'lines'}</span>}
              <Button variant="ghost" size="icon-sm" label="Send" busy={uploading} disabled={!value.trim() || readOnly || askDisabled} onClick={onSend}>
                <ArrowUp />
              </Button>
            </>
          ) : (
            <div data-slot="composer-tools" className={cn('mt-1.5 flex min-w-0 items-center gap-0.5', opening && 'pointer-events-none')}>
              <div className={cn('@container/tools flex flex-1 items-center gap-0.5', toolsFloor)}>{tools}</div>
              {send}
            </div>
          )}
        </div>
      </Shell>
    </div>
  )
}

/** Screen-reader only: a line under the box would move it. The send slot's tooltip says the same. */
export function ComposerHint({ id, uploading, description }: { id: string; uploading: boolean; description: string }) {
  return uploading
    ? <p id={id} role="status" className="sr-only">Uploading…</p>
    : <p id={id} className="sr-only">{description}</p>
}

export const pillLook: Record<Pill, { label: string; Icon: typeof ArrowUp }> = {
  send: { label: 'Send', Icon: ArrowUp },
  steer: { label: 'Steer', Icon: CornerUpRight },
  queue: { label: 'Queue', Icon: ListPlus },
  interrupt: { label: 'Interrupt', Icon: Square },
  'stop-waiting': { label: 'Stop waiting', Icon: Square },
  resume: { label: 'Resume', Icon: Play },
  'resume-send': { label: 'Resume and send', Icon: Play },
  ask: { label: 'Ask', Icon: MessagesSquare },
}

// A tooltip on a wrapper, so a disabled button still says what it does.
export function Tip({ content, className, children }: { content: string; className?: string; children: React.ReactNode }) {
  return (
    <Tooltip content={content}>
      <span className={cn('inline-flex', className)}>{children}</span>
    </Tooltip>
  )
}

const enterCap = <Kbd aria-hidden className={cn('coarse:hidden', sendFold.keycap)}>{shortcutLabel('composer-send')}</Kbd>

/**
 * The send slot. Send is an ink square; while a turn runs and the box holds text, Queue and Steer take its place, the
 * one Enter does in ink. An empty box during a turn shows the square, disabled, named for what Enter will do. In a
 * narrow box a button keeps its icon and its name.
 */
export function SendActions({ pill, plain, steering, label, hint, description, disabled, onAct, onCancel }: {
  pill: Pill
  /** The header holds the filled button for this state. */
  plain?: boolean
  /** The agent takes a message into its running turn. */
  steering?: boolean
  label: string
  hint?: string
  description: string
  disabled: boolean
  onAct: (pill: Pill) => void
  onCancel?: () => void
}) {
  const look = pillLook[pill]
  const idle = label === look.label
  const tip = (name: string, keys: string | undefined, why: string) => [keys ? `${name} / ${keys}` : name, why].filter(Boolean).join('. ')
  let slot: React.ReactNode
  if (idle && steering && (pill === 'steer' || pill === 'queue')) {
    slot = (
      <>
        <Tip content={tip('Queue', shortcutLabel('composer-queue'), pillHint.queue)}>
          <Button size="sm" variant={pill === 'queue' ? 'primary' : 'ghost'} aria-label="Queue" hint={false} disabled={disabled} className="ml-1 h-7.5 px-2 coarse:px-2.75" onClick={() => onAct('queue')}>
            <ListPlus />
            <span className={sendFold.queue}>Queue</span>
          </Button>
        </Tip>
        <Tip content={tip('Steer', shortcutLabel('composer-send'), pillHint.steer)}>
          <Button size="sm" variant={pill === 'steer' ? 'primary' : 'ghost'} aria-label="Steer" hint={false} disabled={disabled} className={cn('ml-0.5 h-7.5 pl-2.5', sendFold.capped)} onClick={() => onAct('steer')}>
            <CornerUpRight />
            <span className={sendFold.word}>Steer</span>
            {pill === 'steer' && enterCap}
          </Button>
        </Tip>
      </>
    )
  } else if (idle && (pill === 'send' || pill === 'interrupt' || pill === 'stop-waiting')) {
    // During a turn an empty box sends nothing; once it holds text, Enter steers or queues.
    const next: Pill = pill === 'interrupt' ? (steering ? 'steer' : 'queue') : 'send'
    const name = pillLook[next].label
    slot = (
      <Tip content={tip(name, hint, pill === 'send' ? description : pillHint[next])}>
        <Button size="icon" variant="primary" label={name} hint={false} disabled={disabled} className={cn(toolSquare, "ml-1 [&_svg:not([class*='size-'])]:size-4")} onClick={() => onAct(pill)}>
          <ArrowUp />
        </Button>
      </Tip>
    )
  } else {
    slot = (
      <Tip content={tip(look.label, hint, description)} className="min-w-0">
        <Button size="sm" variant={plain ? 'secondary' : 'primary'} aria-label={label} hint={false} disabled={disabled} className={cn('ml-1 h-7.5 min-w-0 shrink', idle && pill === 'queue' ? sendFold.capped : sendFold.bare)} onClick={() => onAct(pill)}>
          <look.Icon />
          <span className={cn('truncate', sendFold.word)}>{label}</span>
          {idle && pill === 'queue' && enterCap}
        </Button>
      </Tip>
    )
  }
  return (
    <>
      {onCancel && <Button size="sm" variant="ghost" className="h-7.5" onClick={onCancel}>Cancel</Button>}
      {slot}
    </>
  )
}
