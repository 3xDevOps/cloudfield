import { useEffect, useRef, useState, type RefObject } from 'react'
import { ArrowUp, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Popover, PopoverAnchor, PopoverContent } from '@/components/ui/popover'
import { Textarea } from '@/components/ui/textarea'
import { message } from '@/lib/format'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { isPress } from '@/lib/keybindings'
import { randomID } from '@/lib/random'
import { cn, surface } from '@/lib/utils'
import { composerDraft, saveComposerDraft, type ComposerDraft } from '@/routes/run/composer-state'
import { AssistantQuestionReview, postSideQuestion } from '@/routes/run/side-questions'
import type { RunRecord } from '@/store/runs'

interface Highlight {
  text: string
  range: Range
  log: Element
}

function useHighlight(viewport: RefObject<HTMLDivElement | null>, asking: boolean) {
  const [highlight, setHighlight] = useState<Highlight>()
  useEffect(() => {
    // Focusing the question box replaces the browser selection. Keep the excerpt it opened with.
    if (asking) return
    const log = viewport.current?.querySelector<HTMLElement>('[role="log"]')
    if (!log) return
    let dragging = false
    const read = () => {
      if (dragging) return
      const selection = window.getSelection()
      if (!selection || selection.isCollapsed || !log.contains(selection.anchorNode) || !log.contains(selection.focusNode)) {
        setHighlight(undefined)
        return
      }
      const text = selection.toString()
      setHighlight(text.trim() ? { text, range: selection.getRangeAt(0).cloneRange(), log } : undefined)
    }
    const start = (event: MouseEvent) => {
      dragging = event.button === 0
      if (dragging) setHighlight(undefined)
    }
    const end = () => {
      if (!dragging) return
      dragging = false
      read()
    }
    log.addEventListener('mousedown', start)
    document.addEventListener('mouseup', end)
    document.addEventListener('selectionchange', read)
    return () => {
      log.removeEventListener('mousedown', start)
      document.removeEventListener('mouseup', end)
      document.removeEventListener('selectionchange', read)
    }
  }, [asking, viewport])
  return { highlight, clear: () => setHighlight(undefined) }
}

export function ChatSelection({ run, viewport, draft, canAsk, assistant, canQuote, onQuote }: {
  run: RunRecord
  viewport: RefObject<HTMLDivElement | null>
  draft: ComposerDraft['selectionQuestion']
  canAsk: boolean
  assistant: boolean
  canQuote: boolean
  onQuote: (text: string) => void
}) {
  const asking = !!draft
  const { highlight, clear } = useHighlight(viewport, asking)
  const [review, setReview] = useState(false)
  const coarse = useMediaQuery(coarsePointer)
  const actions = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!highlight || asking) return
    const tab = (event: KeyboardEvent) => {
      if (event.key !== 'Tab' || event.shiftKey || actions.current?.contains(event.target as Node)) return
      const first = actions.current?.querySelector<HTMLButtonElement>('button:enabled')
      if (!first) return
      first.focus()
      if (document.activeElement === first) event.preventDefault()
    }
    document.addEventListener('keydown', tab)
    return () => document.removeEventListener('keydown', tab)
  }, [highlight, asking])
  useEffect(() => {
    if (!assistant) setReview(false)
  }, [assistant])

  if (!highlight && !draft) return null
  const save = (selectionQuestion: ComposerDraft['selectionQuestion']) => saveComposerDraft(run.id, { selectionQuestion })
  const close = () => {
    clear()
    setReview(false)
    if (draft) save(undefined)
  }
  const busy = draft?.busy
  const disabled = !canAsk || !draft?.body.trim() || busy
  const question = draft ? `“${draft.text}”\n\n${draft.body.trim()}` : ''
  const send = async () => {
    if (!draft || disabled || composerDraft(run.id).selectionQuestion !== draft) return
    const pending = { ...draft, key: draft.key ?? randomID('side-question'), busy: true, error: undefined }
    save(pending)
    try {
      await postSideQuestion(run.id, { question: draft.body.trim(), selection: draft.text }, pending.key, assistant ? 'acp' : undefined)
      if (composerDraft(run.id).selectionQuestion === pending) close()
    } catch (err) {
      if (composerDraft(run.id).selectionQuestion === pending) save({ ...pending, busy: false, error: message(err) })
      if (assistant) throw err
    }
  }
  const ask = () => {
    if (disabled || review) return
    if (assistant) setReview(true)
    else void send()
  }
  const form = draft && (
    <>
      <div className="flex items-center gap-2 pl-1">
        <span className="font-code text-ui-sm">/btw</span>
        <blockquote className="min-w-0 flex-1 truncate border-l-2 border-seam pl-2 text-ui-sm text-muted">{draft.text}</blockquote>
        <Button variant="ghost" size="icon-sm" label="Cancel side question" disabled={busy} onClick={close}><X /></Button>
      </div>
      <div className="flex items-end gap-1">
        <Textarea
          autoFocus={!!highlight}
          variant="embedded"
          aria-label="Side question"
          rows={1}
          placeholder="Ask a side question"
          className="max-h-32 min-h-7 resize-none px-1 py-1 text-prose field-sizing-content"
          value={draft.body}
          readOnly={busy || review}
          onChange={(event) => save({ text: draft.text, body: event.target.value })}
          onKeyDown={(event) => {
            if (event.nativeEvent.isComposing) return
            if (!highlight && event.key === 'Escape' && !busy) {
              event.preventDefault()
              close()
            } else if (!coarse && (isPress(event.nativeEvent, 'composer-send') || isPress(event.nativeEvent, 'composer-queue'))) {
              event.preventDefault()
              ask()
            }
          }}
        />
        <Button size="icon" label="Ask" disabled={disabled} busy={busy} onClick={ask}><ArrowUp /></Button>
      </div>
      {!canAsk && <p className="text-ui-sm text-muted">Side questions are unavailable right now.</p>}
      {draft.error && !review && <Callout tone="failed" role="alert">{draft.error}</Callout>}
      {assistant && review && <AssistantQuestionReview run={run} question={question} onClose={() => setReview(false)} onAsk={send} />}
    </>
  )
  // The question can return after a permission request or Settings, without a selection or the keyboard.
  if (!highlight) return <div role="group" aria-label="Ask in /btw" className={cn(surface, 'p-2')}>{form}</div>

  const { log, range, text } = highlight
  const anchor = {
    // Floating UI follows scrollable ancestors of the context element, not the element itself.
    contextElement: log.firstElementChild ?? log,
    getBoundingClientRect: () => {
      const rect = range.getBoundingClientRect()
      // A selection taller than Chat can leave the popover no room on either side.
      if (rect.height <= log.clientHeight / 2) return rect
      const top = Math.max(rect.top, log.getBoundingClientRect().top)
      return top >= rect.bottom ? rect : new DOMRect(rect.left, top, rect.width, 1)
    },
  }
  const inset = log.clientWidth > 560 ? 28 : 14
  return (
    <Popover open onOpenChange={(open) => { if (!open && !review && !busy) close() }}>
      <PopoverAnchor virtualRef={{ current: anchor }} />
      <PopoverContent
        ref={actions}
        side="top"
        align="center"
        aria-label={asking ? 'Ask in /btw' : 'Chat selection'}
        collisionBoundary={log}
        collisionPadding={{ left: inset, right: inset }}
        sticky="always"
        hideWhenDetached={!asking}
        onEscapeKeyDown={() => { if (!asking) window.getSelection()?.removeAllRanges() }}
        className={asking ? 'w-[min(22rem,var(--radix-popover-content-available-width))] p-2 ring-1 ring-text/20 max-md:w-(--radix-popover-content-available-width)' : 'flex w-auto items-center rounded-control p-1 ring-1 ring-text/20 select-none'}
        onOpenAutoFocus={(event) => event.preventDefault()}
        onCloseAutoFocus={(event) => event.preventDefault()}
        onMouseDown={(event) => { if (!asking) event.preventDefault() }}
        onInteractOutside={(event) => {
          if (!asking && log.contains(event.target as Node)) event.preventDefault()
        }}
      >
        {form ?? (
          <>
            {canAsk && (
              <>
                <Button variant="ghost" size="sm" className="text-text" onClick={() => save({ text, body: '' })}>Ask in /btw</Button>
                <span className="h-4 w-px bg-seam" />
              </>
            )}
            <Button variant="ghost" size="sm" className="text-text" disabled={!canQuote} onClick={() => {
              close()
              window.getSelection()?.removeAllRanges()
              onQuote(text)
            }}>Quote</Button>
          </>
        )}
      </PopoverContent>
    </Popover>
  )
}
