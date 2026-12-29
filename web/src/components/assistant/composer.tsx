import { useEffect, useMemo, useState } from 'react'
import type * as React from 'react'
import { conflictChoiceID, ContextChips } from '@/components/assistant/context-chips'
import { DictationButton } from '@/components/dictation/dictation-button'
import { DictationNotice } from '@/components/dictation/dictation-notice'
import { useDictationState } from '@/components/dictation/state'
import { ArrowUp, ListPlus, Square } from '@/components/icons'
import { TemporaryBanner } from '@/components/assistant/temporary'
import { desktopBridge } from '@/components/shell/window-bar'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { noteTextOnlyPaste } from '@/lib/clipboard'
import { message } from '@/lib/format'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { shortcutLabel, useKeybindings } from '@/lib/keybindings'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { promptKey, settlePromptKey } from '@/store/assistant'
import { dismissSetup } from '@/store/assistant-setup'
import { assistantShareView, draftConflict, draftViewContext, flushViewSync, unsharedPart, viewContextKey } from '@/store/view-context'

/** How long Stop waits on assistant.cancel before it gives the button back. */
export const stopTimeout = 10_000
/** How long Send waits on assistant.prompt, which may first start the assistant's agent; a retry reuses the key. */
const promptTimeout = 60_000

function timedOut(err: unknown, method: string, ms: number): string {
  return err instanceof DOMException && err.name === 'TimeoutError' ? `${method} got no answer within ${ms / 1000} seconds` : message(err)
}

/**
 * Sends `text` as a prompt of its own, as Send does but leaving the draft and its chips alone; the server queues it
 * while a turn runs, and with `askAgain` marks that daily card asked again. Undefined once the server took it, else
 * the failure, which shows as the composer's error.
 */
export async function sendPrompt(text: string, askAgain?: string): Promise<unknown> {
  const state = useStore.getState()
  const generation = state.assistantGeneration
  const key = await promptKey(JSON.stringify([state.identityKey, text, null, askAgain ?? null]))
  try {
    await api.assistantPrompt(text, key, undefined, door(), AbortSignal.timeout(promptTimeout), askAgain)
    return undefined
  } catch (err) {
    if (useStore.getState().assistantGeneration === generation) useStore.getState().setAssistantError(timedOut(err, 'assistant.prompt', promptTimeout))
    return err
  } finally {
    settlePromptKey(key)
  }
}

/** The Cloudfield client the dashboard runs in, for the prompt's origin chip: the desktop app, or the Android app's WebView. It decides nothing. */
function door(): 'desktop' | 'phone' | undefined {
  if (desktopBridge()) return 'desktop'
  return /Android/.test(navigator.userAgent) && /; wv\)/.test(navigator.userAgent) ? 'phone' : undefined
}

export function AssistantComposer({ textarea, running, dock }: {
  textarea: React.RefObject<HTMLTextAreaElement | null>
  running: boolean
  dock?: React.ReactNode
}) {
  const draft = useStore((s) => s.assistantDraft)
  const setDraft = useStore((s) => s.setAssistantDraft)
  const identity = useStore((s) => s.identityKey)
  const generation = useStore((s) => s.assistantGeneration)
  const [view, setView] = useState<{ identity: string | null; generation: number; draft: string; body: string }>()
  const hostedPreview = useMemo(() => {
    const readDraft = () => {
      const state = useStore.getState()
      if (state.identityKey === identity && state.assistantGeneration === generation) return state.assistantDraft
    }
    return {
      readDraft,
      isCurrent: () => readDraft() === draft,
      show: (body?: string) => setView(body === undefined ? undefined : { identity, generation, draft, body }),
    }
  }, [identity, generation, draft])
  const preview = view?.draft === draft && view.identity === identity && view.generation === generation ? view.body : undefined
  const coarse = useMediaQuery(coarsePointer)
  const [focused, setFocused] = useState(false)
  const busy = useStore((s) => s.assistantSending)
  const stopping = useStore((s) => s.assistantStopping)
  const error = useStore((s) => s.assistantError)
  const focus = useStore((s) => s.assistantFocus)
  const dictating = useDictationState(textarea).active

  useEffect(() => {
    if (!focus) return
    // A frame later, so a menu that opened the panel has finished returning focus.
    const frame = requestAnimationFrame(() => {
      const box = textarea.current
      box?.focus()
      box?.setSelectionRange(box.value.length, box.value.length)
      useStore.getState().takeAssistantFocus()
    })
    return () => cancelAnimationFrame(frame)
  }, [focus, textarea])

  const send = async () => {
    const state = useStore.getState()
    const text = state.assistantDraft.trim()
    if (!text || state.assistantSending || dictating) return
    if (draftConflict(state)) {
      document.getElementById(conflictChoiceID)?.focus()
      return
    }
    const generation = state.assistantGeneration
    dismissSetup()
    state.setAssistantSending(true)
    state.setAssistantError(null)
    try {
      // A retry of the same text and context reuses its key and context, so a lost reply cannot send it twice.
      let attempt = state.assistantAttempt?.text === text ? state.assistantAttempt : null
      if (!attempt) {
        const viewContext = draftViewContext(state)
        const fingerprint = viewContext && viewContextKey(viewContext)
        attempt = { text, viewContext, attachments: state.assistantAttachments, key: await promptKey(JSON.stringify([state.identityKey, text, fingerprint])) }
        const now = useStore.getState()
        const next = draftViewContext(now)
        const changed = now.assistantDraft.trim() !== text || (next && viewContextKey(next)) !== fingerprint
        // The member edited the draft or a chip while the key was made: send nothing they no longer see.
        if (now.assistantGeneration !== generation || changed || draftConflict(now)) {
          settlePromptKey(attempt.key)
          return
        }
        now.setAssistantAttempt(attempt)
      }
      // The prompt keeps the held page; only the sync forgets one the member removed.
      if (useStore.getState().assistantPageRemoved) {
        await flushViewSync(useStore)
        // A chip or the text changed while it waited drops the attempt: send nothing the member no longer sees.
        if (useStore.getState().assistantGeneration !== generation || useStore.getState().assistantAttempt !== attempt) {
          settlePromptKey(attempt.key)
          return
        }
      }
      try {
        const context = assistantShareView(useStore.getState()) ? attempt.viewContext : unsharedPart(attempt.viewContext)
        await api.assistantPrompt(text, attempt.key, context, door(), AbortSignal.timeout(promptTimeout))
      } finally {
        settlePromptKey(attempt.key)
      }
      if (useStore.getState().assistantGeneration === generation) useStore.getState().settleAssistantSend(attempt)
    } catch (err) {
      if (useStore.getState().assistantGeneration === generation) useStore.getState().setAssistantError(timedOut(err, 'assistant.prompt', promptTimeout))
    } finally {
      if (useStore.getState().assistantGeneration === generation) useStore.getState().setAssistantSending(false)
    }
  }
  // Blocks a second press only while assistant.cancel is in flight: an agent that ignores it can be stopped again.
  const stop = async () => {
    const state = useStore.getState()
    if (state.assistantStopping) return
    const generation = state.assistantGeneration
    state.setAssistantStopping(true)
    state.setAssistantError(null)
    try {
      await api.assistantCancel(AbortSignal.timeout(stopTimeout))
    } catch (err) {
      if (useStore.getState().assistantGeneration === generation) useStore.getState().setAssistantError(timedOut(err, 'assistant.cancel', stopTimeout))
    } finally {
      if (useStore.getState().assistantGeneration === generation) useStore.getState().setAssistantStopping(false)
    }
  }

  useKeybindings('composer', focused && !coarse ? {
    'composer-send': (event) => {
      event.preventDefault()
      void send()
    },
  } : {})

  const keys = shortcutLabel('composer-send')
  const sendLabel = busy ? 'Sending…' : running ? 'Queue' : 'Send'
  return (
    <div className="shrink-0 bg-canvas pb-[var(--keyboard-inset,0px)]">
      <div className="flex flex-col gap-2 px-3 pt-2 pb-3">
        {dock}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <DictationNotice textarea={textarea} />
        <TemporaryBanner />
        <div
          className={cn(
            'flex min-w-0 flex-col gap-1.5 rounded-composer bg-canvas px-2.5 pt-2.5 pb-2 shadow-card transition-shadow duration-hover ease-hover motion-reduce:transition-none forced-colors:outline-1 forced-colors:outline-solid',
            focused && 'ring-1 ring-text/(--field-focus-ring)',
          )}
        >
          <ContextChips textarea={textarea} />
          <Textarea
            variant="embedded"
            ref={textarea}
            aria-label="Message the assistant"
            rows={2}
            value={preview ?? draft}
            readOnly={busy}
            placeholder={running ? 'Queue a prompt for after this turn' : 'Ask Cloudfield'}
            className="min-h-11 resize-none px-1.5 pt-0.5 pb-0 text-prose [field-sizing:content] max-md:[--composer-lines:6.5rem]"
            style={{ maxHeight: 'var(--composer-lines, 10rem)' }}
            onFocus={() => setFocused(true)}
            onBlur={() => setFocused(false)}
            onChange={(event) => {
              if (preview === undefined) setDraft(event.target.value)
            }}
            onPaste={(event) => noteTextOnlyPaste(event, "The Assistant takes text only. Paste images into a session's message box.")}
            onKeyDown={(event) => {
              if (event.key !== 'Enter' || event.shiftKey || event.metaKey || event.ctrlKey || event.nativeEvent.isComposing || coarse) return
              event.preventDefault()
              void send()
            }}
          />
          <div className="wrap-from-end min-w-0 items-center justify-start gap-0.5">
            <DictationButton hostedPreview={hostedPreview} textarea={textarea} onInsert={setDraft} />
            {running && (
              <Button size="sm" variant="secondary" className="mx-1" disabled={stopping} onClick={() => void stop()}>
                <Square className="fill-current text-state-failed" />
                {stopping ? 'Stopping…' : 'Stop'}
              </Button>
            )}
            <Button
              size="icon"
              label={sendLabel}
              hint={coarse ? undefined : `${sendLabel} / ${keys === 'Enter' ? keys : `${keys} or Enter`}`}
              busy={busy}
              disabled={busy || !draft.trim() || dictating}
              className="size-7.5"
              onClick={() => void send()}
            >
              {running && !busy ? <ListPlus /> : <ArrowUp />}
            </Button>
          </div>
        </div>
      </div>
    </div>
  )
}
