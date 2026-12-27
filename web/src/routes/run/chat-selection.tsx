import { useEffect, useRef, useState, type RefObject } from 'react'
import { ArrowUp, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Popover, PopoverAnchor, PopoverContent } from '@/components/ui/popover'
import { Textarea } from '@/components/ui/textarea'
import { message } from '@/lib/format'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { isPress } from '@/lib/keybindings'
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
    const start = (event: MouseEvent) => { dragging = event.button === 0 }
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

export function ChatSelection({ run, viewport, canAsk, assistant, canQuote, onQuote }: {
  run: RunRecord
  viewport: RefObject<HTMLDivElement | null>
  canAsk: boolean
  assistant: boolean
  canQuote: boolean
  onQuote: (text: string) => void
}) {
  const [body, setBody] = useState<string>()
  const asking = body !== undefined
  const { highlight, clear } = useHighlight(viewport, asking)
  const [review, setReview] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const last = useRef<{ question: string; key: string }>(undefined)
  const coarse = useMediaQuery(coarsePointer)
  const actions = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!highlight || asking) return
    const tab = (event: KeyboardEvent) => {
      if (event.key !== 'Tab' || event.shiftKey || actions.current?.contains(event.target as Node)) return
      const first = actions.current?.querySelector<HTMLButtonElement>('button:enabled')
      if (!first) return
      event.preventDefault()
      first.focus()
    }
    document.addEventListener('keydown', tab)
    return () => document.removeEventListener('keydown', tab)
  }, [highlight, asking])
  useEffect(() => {
    if (!assistant) setReview(false)
  }, [assistant])

  if (!highlight) return null
  const close = () => {
    clear()
    setBody(undefined)
    setReview(false)
    setError(undefined)
    last.current = undefined
  }
  const { text, range, log } = highlight
  const anchor = { current: {
    contextElement: log,
    getBoundingClientRect: () => {
      const rect = range.getBoundingClientRect()
      // A selection taller than Chat can leave the popover no room on either side.
      if (rect.height <= log.clientHeight / 2) return rect
      const top = Math.max(rect.top, log.getBoundingClientRect().top)
      return top >= rect.bottom ? rect : new DOMRect(rect.left, top, rect.width, 1)
    },
  } }
  const inset = coarse ? 14 : 28
  const disabled = !canAsk || !body?.trim() || busy
  const question = asking ? `“${text}”\n\n${body.trim()}` : ''
  const send = async () => {
    if (disabled) return
    if (last.current?.question !== question) last.current = { question, key: crypto.randomUUID() }
    setBusy(true)
    setError(undefined)
    try {
      await postSideQuestion(run.id, question, last.current.key, assistant ? 'acp' : undefined)
      close()
    } catch (err) {
      setError(message(err))
      if (assistant) throw err
    } finally {
      setBusy(false)
    }
  }
  const ask = () => {
    if (disabled || review) return
    if (assistant) setReview(true)
    else void send()
  }
  return (
    <Popover open onOpenChange={(open) => { if (!open && !review && !busy) close() }}>
      <PopoverAnchor virtualRef={anchor} />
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
      >
        {asking ? (
          <>
            <div className="flex items-center gap-2 pl-1">
              <span className="font-code text-ui-sm">/btw</span>
              <blockquote className="min-w-0 flex-1 truncate border-l-2 border-seam pl-2 text-ui-sm text-muted">{text}</blockquote>
              <Button variant="ghost" size="icon-sm" label="Cancel side question" disabled={busy} onClick={close}><X /></Button>
            </div>
            <div className="flex items-end gap-1">
              <Textarea
                autoFocus
                variant="embedded"
                aria-label="Side question"
                rows={1}
                placeholder="Ask a side question"
                className="max-h-32 min-h-7 resize-none px-1 py-1 text-prose field-sizing-content"
                value={body}
                readOnly={busy || review}
                onChange={(event) => setBody(event.target.value)}
                onKeyDown={(event) => {
                  if (!coarse && !event.nativeEvent.isComposing && (isPress(event.nativeEvent, 'composer-send') || isPress(event.nativeEvent, 'composer-queue'))) {
                    event.preventDefault()
                    ask()
                  }
                }}
              />
              <Button size="icon" label="Ask" disabled={disabled} busy={busy} onClick={ask}><ArrowUp /></Button>
            </div>
            {!canAsk && <p className="text-ui-sm text-muted">Side questions are unavailable right now.</p>}
            {error && !review && <Callout tone="failed" role="alert">{error}</Callout>}
            {assistant && review && <AssistantQuestionReview run={run} question={question} onClose={() => setReview(false)} onAsk={send} />}
          </>
        ) : (
          <>
            {canAsk && (
              <>
                <Button variant="ghost" size="sm" className="text-text" onClick={() => setBody('')}>Ask in /btw</Button>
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
