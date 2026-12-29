import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { flushSync } from 'react-dom'
import { DictationButton } from '@/components/dictation/dictation-button'
import { isHostedActive, useDictationState } from '@/components/dictation/state'
import { Reply, X } from '@/components/icons'
import { MentionTint } from '@/components/mentions/mention-tint'
import { useMentionMenu } from '@/components/mentions/use-mention-menu'
import { useMentionable } from '@/components/mentions/use-mentionable'
import { api } from '@/lib/api'
import { coarsePointer, useDelayed, useMediaQuery } from '@/lib/hooks'
import { shortcutLabel } from '@/lib/keybindings'
import { message } from '@/lib/format'
import { addMention, completeAtEnd, completeTyped, peopleAt, sentMessage, type DraftMention } from '@/lib/mentions'
import { agentNotRunning, keptCheckout } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import { useCanResume, useResumeRun } from '@/lib/resume'
import type { ConfigOption } from '@/lib/session-types'
import { notFinishedYet } from '@/lib/status'
import type { Member } from '@/lib/types'
import { cn } from '@/lib/utils'
import { reopenGraceMs, useImplicitControl, type AgentTerminal } from '@/routes/run/agent-terminal'
import { ChatSelection } from '@/routes/run/chat-selection'
import { AttachmentChips } from '@/routes/run/composer-attachments'
import { Button } from '@/components/ui/button'
import { useResumeAction } from '@/routes/run/resume-action'
import { Closed, ComposerBox, ComposerFrame, ComposerHint, DraftFailure, ErrorLine, pillLook, SendActions, StopButton } from '@/routes/run/composer-box'
import { AttachButton, dropRoom, useComposerDrop, type ComposerDropStatus } from '@/routes/run/composer-dropzone'
import { toolSquare } from '@/routes/run/composer-fold'
import { hasImages, useComposerImages } from '@/routes/run/composer-images'
import { ContextWindow } from '@/routes/run/context-window'
import { usePromptHistory } from '@/routes/run/composer-history'
import { commandSuggestions, currentChoice, namesFile, optionCategory, OptionPills, SuggestionList, triggerAt, useFileSuggestions, type Suggestion } from '@/routes/run/composer-menus'
import { beginDraftRequest, composerBlock, composerDraft, draftSendKey, endedHint, enhancedBlock, noSandboxHint, pillFor, pillHint, saveComposerDraft, sentDraft, startingHint, useComposerDraft, watchComposerText, type ComposerDraft, type Pill } from '@/routes/run/composer-state'
import { TemplateInsert } from '@/routes/run/composer-templates'
import { AssistantQuestionReview, btwCommand, postSideQuestion, sideQuestionOf, useSideQuestionMode } from '@/routes/run/side-questions'
import type { RunRoom } from '@/routes/run/room'
import { DraftNotice, TypingIndicator, typingWakes, useWakeOnTyping } from '@/routes/run/typing'
import { unwindCommand } from '@/routes/run/unwind'
import { useStore } from '@/store'
import { useCapability, useSelf } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import { useParks } from '@/store/parks'
import { isTerminal, type RunRecord } from '@/store/runs'
import { sessionLease } from '@/store/session-stream'
import { backgroundWait } from '@/store/sessions'

interface ComposerProps {
  run: RunRecord
  agent: AgentTerminal
  room: RunRoom
  textarea: React.RefObject<HTMLTextAreaElement | null>
  chat?: React.RefObject<HTMLDivElement | null>
  onFocusChange: (focused: boolean) => void
  /** The gate can keep the box unmounted, so focusing waits for it to mount. */
  autoFocus?: boolean
  /** One line with a send button, for a docked box nobody has opened. The field is the same one, so a press on it keeps its focus when the box opens. */
  collapsed?: boolean
  /** Under a view other than Chat: the frame spans its tile below a seam. */
  docked?: boolean
  dock?: React.ReactNode
  /** The session's to-dos, subagents and changed files, in the shelf over the box. */
  shelf?: React.ReactNode
  /** The session's branch, its sandbox's meters and Review, under the box. */
  tray?: React.ReactNode
  onEscape: () => void
  onDropStatus?: (status: ComposerDropStatus) => void
  /** Asks which earlier message to go back to; absent when the session cannot. */
  onUnwind?: () => void
}

const endedPlaceholder = 'Write a message to send when it resumes'

const noSandboxPlaceholder = 'Your message waits until the sandbox is up'

/** How many people a bare @ lists above the files. */
const firstPeople = 3
const noPeople: Member[] = []

const optionUnsent = 'This tab did not get control of the session, so the option was not changed.'
const messageUnsent = 'This tab did not get control of the session. Nothing was sent. Your draft was kept.'
const suggestionHint = 'Sends a suggestion. Delivers in 45 s unless the controller decides sooner.'
const claimingHint = 'Taking control… Your message will wait for this tab to get control.'

function useComposerControl(run: RunRecord, agent: AgentTerminal) {
  const control = useImplicitControl(run, agent)
  // A send pressed during a claim belongs to that attempt, never to the suggestion path.
  const dispatch = (act: () => void) => {
    if (agent.localControl || (!control.canAct && !control.claiming)) return act()
    const draft = composerDraft(run.id)
    const unchanged = () => {
      const latest = composerDraft(run.id)
      return latest.body === draft.body && latest.mentions === draft.mentions && latest.images === draft.images
    }
    control.withControl(() => {
      if (unchanged()) act()
      else saveComposerDraft(run.id, { error: 'The draft changed while waiting for control. Review it before sending.' })
    }, () => {
      if (unchanged()) saveComposerDraft(run.id, { error: messageUnsent })
    })
  }
  const hint = control.claiming ? claimingHint : control.waits ? suggestionHint : undefined
  return { ...control, hint, dispatch }
}

/** Runs a call other than a send under the draft's busy mark; its refusal stays on the draft. */
async function draftAttempt(runID: string, action: () => Promise<unknown>): Promise<boolean> {
  if (composerDraft(runID).busy) return false
  const request = beginDraftRequest(runID, 'busy', { error: undefined, busyPrompt: false })
  try {
    await action()
    request.settle()
    return true
  } catch (err) {
    request.settle({ error: message(err) })
    return false
  }
}

/** The shared Resume under the draft's busy mark, which answers whether the server took it; a refusal stays on the draft. */
function useDraftResume(run: RunRecord): () => Promise<boolean> {
  const resume = useResumeRun({ onFailed: (error) => saveComposerDraft(run.id, { error }) })
  return async () => {
    let resumed = false
    await draftAttempt(run.id, () => resume(run, async () => {
      resumed = true
    }))
    return resumed
  }
}

// Asked beside the conversation: no control, no moderation, and nothing reaches the agent's turn.
async function sendSideQuestion(runID: string, latest: ComposerDraft, question: string, assistant?: 'tui' | 'acp') {
  const idempotency = draftSendKey(latest, question, [])
  const request = beginDraftRequest(runID, 'busy', { idempotency, error: undefined, busyPrompt: true })
  try {
    await postSideQuestion(runID, question, idempotency.key, assistant)
    request.settle(sentDraft)
  } catch (err) {
    request.settle({ error: message(err) })
    // Confirm keeps the refusal visible and requires another explicit press to retry.
    if (assistant) throw err
  }
}

// Don't wake a sleeping agent while the member is still spelling /btw.
function typingSideQuestion(body: string) {
  return '/btw'.startsWith(body.trimStart()) || sideQuestionOf(body) !== null
}

function useSideQuestionDraft(run: RunRecord, draft: ComposerDraft) {
  const mode = useSideQuestionMode(run.mode)
  const assistant = mode === 'assistant'
  const reserved = mode !== 'unsupported'
  const sideQuestions = assistant || mode === 'native'
  const side = reserved ? sideQuestionOf(draft.body) : null
  const askDisabled = side !== null && !sideQuestions
  // Control and resume can finish after both the draft and the catalogue have changed.
  const currentMode = useRef(mode)
  useLayoutEffect(() => { currentMode.current = mode }, [mode])
  const holdSideQuestion = () => {
    const body = composerDraft(run.id).body
    return sideQuestionOf(body) !== null && (body !== draft.body || currentMode.current !== 'unsupported')
  }
  const [review, setReview] = useState<{ body: string; harness: string; mode: string }>()
  const reviewing = review && assistant && review.body === draft.body && review.harness === run.harness && review.mode === run.mode && !draft.images.length
  useEffect(() => {
    if (review && !reviewing) setReview(undefined)
  }, [review, reviewing])
  const ask = () => {
    const latest = composerDraft(run.id)
    if (!sideQuestions || side === null || latest.body !== draft.body || latest.busy || latest.uploading || review) return
    if (!side) {
      saveComposerDraft(run.id, { body: '', error: undefined })
      useStore.getState().openSideQuestions(run.id)
    } else if (latest.images.length) {
      saveComposerDraft(run.id, { error: 'A side question takes no attached files. Remove them to ask it.' })
    } else if (assistant) {
      setReview({ body: latest.body, harness: run.harness, mode: run.mode })
    } else {
      void sendSideQuestion(run.id, latest, side)
    }
  }
  const confirmation = reviewing && side ? (
    <AssistantQuestionReview
      run={run}
      question={side}
      onClose={() => setReview(undefined)}
      onAsk={async () => {
        const latest = composerDraft(run.id)
        if (currentMode.current !== 'assistant') throw new Error('Side questions are unavailable right now.')
        if (latest.body !== draft.body || latest.images.length || latest.busy || latest.uploading) {
          throw new Error('The draft changed. Review it before asking again.')
        }
        await sendSideQuestion(run.id, latest, side, run.mode === 'acp' ? 'acp' : 'tui')
      }}
    />
  ) : null
  const hint = askDisabled ? 'Side questions are unavailable right now. Your draft won’t be sent to the agent.'
    : side === '' ? 'Opens Side questions without asking a question.'
    : assistant ? 'Review what to share with your Claude Code Assistant before asking.'
    : run.mode === 'tui' ? 'Uses the model the session started with, not changes made in the terminal.'
    : pillHint.ask
  // Shown above the box: a disabled Ask's tooltip never reaches touch or the keyboard.
  const notice = askDisabled ? <p className="px-3 text-ui-sm text-muted">{hint}</p> : null
  return { sideQuestions, reserved, side, askDisabled, holdSideQuestion, ask, confirmation, hint, notice, assistant }
}

function useComposerPreview(runID: string, { body, mentions }: ComposerDraft) {
  const [view, setView] = useState<{ revision: symbol; body: string }>()
  const activeRevision = useRef<symbol | undefined>(undefined)
  const showing = useRef(false)
  const [edit, setEdit] = useState(0)
  const hostedPreview = useMemo(() => {
    const revision = Symbol()
    return {
      revision,
      isCurrent: () => {
        const current = composerDraft(runID)
        return activeRevision.current === revision && current.body === body && current.mentions === mentions
      },
      show: (text?: string) => {
        showing.current = text !== undefined
        setView(text === undefined ? undefined : { revision, body: text })
      },
    }
  }, [runID, body, mentions, edit])
  useLayoutEffect(() => {
    activeRevision.current = hostedPreview.revision
    const stop = watchComposerText(runID, () => {
      if (!showing.current || activeRevision.current !== hostedPreview.revision) return
      activeRevision.current = undefined
      setEdit(n => n + 1)
    })
    return () => {
      stop()
      activeRevision.current = undefined
    }
  }, [runID, hostedPreview])
  return { hostedPreview, preview: view?.revision === hostedPreview.revision ? view.body : undefined }
}

function StandardComposer({ run, agent, room, textarea, autoFocus, shelf, tray, onFocusChange, onEscape, onDropStatus }: ComposerProps) {
  const self = useSelf(run.workspace_id)
  const cap = useCapability()
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const coarse = useMediaQuery(coarsePointer)
  const draft = useComposerDraft(run.id)
  const { body } = draft
  const { hostedPreview, preview } = useComposerPreview(run.id, draft)
  const busy = Boolean(draft.busy)
  const late = usePastDeadline(busy)
  const dictating = useDictationState(textarea).active
  const hintID = useId()
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const wakeOnTyping = useWakeOnTyping(run, maySteer)
  const block = composerBlock(run, maySteer, useCanResume(run))
  const ended = isTerminal(run.status)
  const { sideQuestions, reserved, side, askDisabled, holdSideQuestion, ask, confirmation, hint: askHint, notice: askNotice, assistant } = useSideQuestionDraft(run, draft)
  // An ended session has no sandbox to take a file until it resumes.
  const images = useComposerImages(run.id, !block && !ended && side === null && cap.hasMethod('terminal.file'))
  const attachOff = busy || ended || side !== null || !cap.hasMethod('terminal.file')
  const drop = dropRoom(images, Boolean(block) || attachOff)
  useEffect(() => onDropStatus?.({ ...drop, upload: images.upload }), [drop.blocked, drop.limit, images.upload, onDropStatus])
  const { uploading, uploadError } = images
  const control = useComposerControl(run, agent)
  const paused = useStore((s) => s.pausedRuns[run.id] ?? run.paused ?? false)
  const parks = useParks(run)
  const noSandbox = ended || run.sandbox?.state === 'none' || run.sandbox?.state === 'releasing'
  const startFailed = !ended && run.sandbox?.state === 'none' && Boolean(run.sandbox.error)
  const kept = keptCheckout(run)
  const pill: Pill = side !== null ? 'ask' : noSandbox && body.trim() ? 'resume-send' : noSandbox && !startFailed && !ended && !kept ? 'resume' : 'send'
  const hint = side !== null ? askHint : ended ? endedHint(run, parks) : noSandbox
    ? pill === 'resume' ? noSandboxHint(run, typingWakes(run, paused) !== undefined, parks) : pillHint['resume-send']
    : control.hint ?? (agentNotRunning(run)
      ? 'The agent is not running, so the message waits until it starts.'
      : 'Sends to the agent’s terminal.')
  const error = uploadError ?? draft.error ?? (room.errorFromComposer ? room.error : undefined)

  const resume = useDraftResume(run)
  const send = () => {
    if (side !== null) {
      if (room.errorFromComposer) room.clearError()
      ask()
      return
    }
    if (!body.trim() || busy || !images.isReady()) return
    const post = async () => {
      if (noSandbox && (holdSideQuestion() || !(await resume()))) return
      if (holdSideQuestion()) return
      const latest = composerDraft(run.id)
      const text = latest.body.trim()
      const attachments = images.getPaths()
      if (!text || latest.busy || !images.isReady()) return
      const idempotency = draftSendKey(latest, text, attachments)
      const request = beginDraftRequest(run.id, 'busy', { idempotency, error: undefined })
      const posted = await room.post({ kind: 'steer_request', body: text, attachments, key: idempotency.key })
      request.settle(posted ? sentDraft : {})
    }
    control.dispatch(() => void post())
  }

  if (block) return <ComposerFrame><Closed runID={run.id} reason={block} shelf={shelf} tray={tray} /></ComposerFrame>

  return (
    <ComposerFrame>
      {confirmation}
      <DraftFailure runID={run.id} failure={error} onDismiss={() => {
        images.clearError()
        saveComposerDraft(run.id, { error: undefined })
        if (room.errorFromComposer) room.clearError()
      }} />
      <DraftNotice runID={run.id} side={side !== null} />
      {askNotice}
      <ComposerBox
        textarea={textarea}
        autoFocus={autoFocus}
        value={preview ?? body}
        readOnly={Boolean(draft.busy)}
        onIntent={control.claimIfFree}
        onChange={(next) => {
          if (preview !== undefined) return
          saveComposerDraft(run.id, { body: next })
          if (!reserved || !typingSideQuestion(next)) wakeOnTyping(next)
        }}
        onFocusChange={onFocusChange}
        onSend={send}
        onEscape={onEscape}
        onQueue={side !== null ? send : undefined}
        placeholder={ended ? endedPlaceholder : noSandbox ? noSandboxPlaceholder : agentNotRunning(run) ? 'Your message waits until the agent runs again' : notFinishedYet(run) ? 'Say what is left to do' : assistant ? 'Message the agent, /btw to ask your Assistant' : sideQuestions ? 'Message the agent, /btw for a side question' : 'Message the agent'}
        describedBy={hintID}
        onPaste={images.onPaste}
        images={<AttachmentChips images={images} disabled={busy} />}
        shelf={shelf}
        tray={tray}
        tools={(
          <>
            <AttachButton images={images} disabled={attachOff} textarea={textarea} />
            <TemplateInsert run={run} textarea={textarea} disabled={busy} />
          </>
        )}
        send={(
          <>
            <DictationButton hostedPreview={hostedPreview} textarea={textarea} onInsert={(next) => saveComposerDraft(run.id, { body: next })} className={cn(toolSquare, 'rounded-control')} />
            <SendActions
              pill={pill}
              plain={noSandbox && pill === 'resume'}
              label={late ? stillWaiting : busy ? (pill === 'resume' ? 'Resuming…' : 'Sending…') : pillLook[pill].label}
              hint={coarse ? undefined : shortcutLabel('composer-send')}
              description={hint}
              disabled={busy || askDisabled || (pill !== 'resume' && (!body.trim() || !images.ready || dictating))}
              onAct={pill === 'resume' ? () => void resume() : send}
              onCancel={late ? () => saveComposerDraft(run.id, { busy: undefined }) : undefined}
            />
          </>
        )}
      />
      <ComposerHint id={hintID} uploading={uploading} description={hint} />
    </ComposerFrame>
  )
}

function useQueueHeld(active: boolean): boolean {
  const [held, setHeld] = useState(false)
  useEffect(() => {
    if (!active) {
      setHeld(false)
      return
    }
    const update = (event: KeyboardEvent) => setHeld((event.metaKey || event.ctrlKey) && event.shiftKey)
    const clear = () => setHeld(false)
    window.addEventListener('keydown', update)
    window.addEventListener('keyup', update)
    window.addEventListener('blur', clear)
    return () => {
      window.removeEventListener('keydown', update)
      window.removeEventListener('keyup', update)
      window.removeEventListener('blur', clear)
    }
  }, [active])
  return held
}

function EnhancedComposer({ run, agent, textarea, chat, autoFocus, collapsed, docked, onFocusChange, dock, shelf, tray, onEscape, onDropStatus, onUnwind }: ComposerProps) {
  const self = useSelf(run.workspace_id)
  const cap = useCapability()
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const session = useStore((s) => s.acpSessions[run.id])
  const paused = useStore((s) => s.pausedRuns[run.id] ?? run.paused ?? false)
  const parks = useParks(run)
  const control = useComposerControl(run, agent)
  const coarse = useMediaQuery(coarsePointer)
  const draft = useComposerDraft(run.id)
  const { body, mentions, error } = draft
  const { hostedPreview, preview } = useComposerPreview(run.id, draft)
  const busy = Boolean(draft.busy)
  const late = usePastDeadline(busy)
  const { active: dictating, hostedActive } = useDictationState(textarea)
  const setBody = (next: string) => saveComposerDraft(run.id, { body: next })
  const [caret, setCaret] = useState(0)
  const [focused, setFocused] = useState(false)
  const hintID = useId()
  const listID = useId()
  const queueHeld = useQueueHeld(focused)

  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const { people } = useMentionable(run, maySteer)
  // A docked composer unmounts while a wake resubscribes the agent stream, which would take the field from under the member.
  const wakeOnTyping = useWakeOnTyping(run, maySteer && !docked)
  const state = session?.state
  const stream = session?.stream
  const down = stream !== 'live' && stream !== 'refused'
  const reconnecting = stream === 'reconnecting' || stream === 'offline'
  // The first connect's look waits out a blip, so a session opened again keeps its look while its stream reopens.
  // A press before the stream is back and holds control again says why nothing happens, at once.
  const early = down || agent.reopening
  const [pressedEarly, setPressedEarly] = useState(false)
  useEffect(() => {
    if (!early) setPressedEarly(false)
  }, [early])
  const opening = useDelayed(down && !reconnecting, reopenGraceMs) || (pressedEarly && early && !reconnecting)
  const connecting = reconnecting ? 'Reconnecting to the agent…' : opening ? 'Connecting to the agent…' : undefined
  // Control and the background wait read as off while the stream is down: the composer keeps its last live shape.
  const lastLive = useRef<{ canAct: boolean; waiting: boolean }>(undefined)
  if (stream === 'live' || agent.reopening) lastLive.current = { canAct: control.canAct, waiting: backgroundWait(run, session) !== null }
  const shape = lastLive.current
  const ended = isTerminal(run.status)
  const noSandbox = ended || run.sandbox?.state === 'none' || run.sandbox?.state === 'releasing'
  const startFailed = !ended && run.sandbox?.state === 'none' && Boolean(run.sandbox.error)
  const kept = keptCheckout(run)
  const starting = session?.starting || run.sandbox?.state === 'starting'
  const resume = useDraftResume(run)
  const restart = useResumeAction(run).action
  const gate = enhancedBlock({
    run,
    maySteer,
    canResume: useCanResume(run),
    refused: stream === 'refused' ? session?.streamError ?? 'The agent stream was refused.' : undefined,
    pending: session?.pending.length ?? 0,
    hasLease: shape?.canAct ?? true,
  })
  const moderated = !shape?.canAct
  const turnRunning = state?.turn_in_flight ?? false
  const waiting = shape?.waiting ?? false
  const blocked = Boolean(gate || connecting)
  // Only a live agent has reported its prompt types; the server refuses the rest.
  const supportsImages = !state || state.prompt_images === true || starting
  const { sideQuestions, reserved, side, askDisabled, holdSideQuestion, ask, confirmation, hint: askHint, notice: askNotice, assistant } = useSideQuestionDraft(run, draft)
  const images = useComposerImages(run.id, !blocked && !ended && side === null && cap.hasMethod('terminal.file'))
  const attachOff = busy || blocked || ended || side !== null || !cap.hasMethod('terminal.file')
  const drop = dropRoom(images, attachOff)
  useEffect(() => onDropStatus?.({ ...drop, upload: images.upload }), [drop.blocked, drop.limit, images.upload, onDropStatus])
  const refusedImages = !supportsImages && hasImages(images.previews)
  const hasContent = Boolean(body.trim()) || images.previews.length > 0
  const pill = side !== null ? 'ask' : moderated && !noSandbox ? 'send' : pillFor({ paused, noSandbox, startFailed: startFailed || ended || !!kept, turnRunning, backgroundWait: waiting, steering: state?.steering ?? false, queueHeld, empty: !hasContent })

  const [dismissed, setDismissed] = useState(false)
  const listing = focused && !dismissed && !hostedActive
  const typed = listing ? triggerAt(body, caret) : null
  const trigger = mentions.some((mention) => mention.start === typed?.start) ? null : typed
  const files = useFileSuggestions(run.workspace_id, run.id, trigger?.kind === '@' ? trigger.query : null)
  // A side question cannot mention anyone.
  const mentionable = side === null ? people : noPeople
  /** The "@" whose list Escape closed: it offers and completes nobody, while its files are listed again on the next key. */
  const [closed, setClosed] = useState<number>()
  if (closed !== undefined && body[closed] !== '@') setClosed(undefined)
  const named = hostedActive ? null : peopleAt(body, caret, mentionable, mentions)
  const shut = named !== null && named.start === closed
  const word = listing && !shut ? named : null
  const matches = !word || /[/.]/.test(word.query) ? noPeople : word.query ? word.people : word.people.slice(0, firstPeople)
  const btw = assistant ? { ...btwCommand, description: 'Ask your Claude Code Assistant after review' } : btwCommand
  const agentCommands = state?.commands ?? []
  const own = [...(sideQuestions ? [btw] : []), ...(onUnwind ? [unwindCommand] : [])]
  const commands = [...own, ...agentCommands.filter(({ name }) => !(reserved && name === btw.name) && !(onUnwind && name === unwindCommand.name))]
  const suggestions: Suggestion[] = trigger?.kind === '/' ? commandSuggestions(commands, trigger.query) : trigger?.kind === '@' ? files : []
  const recall = usePromptHistory(run.id, draft, (next) => {
    saveComposerDraft(run.id, next)
    setDismissed(true)
  })

  const write = (next: { body: string; mentions?: DraftMention[]; caret: number }) => {
    const { caret: at, ...text } = next
    // A key can arrive before the next frame. Place the caret as soon
    // as React writes the inserted text, before that key moves it.
    flushSync(() => {
      saveComposerDraft(run.id, text, at)
      setCaret(at)
    })
    textarea.current?.setSelectionRange(at, at)
  }
  const finishMention = (draft: ComposerDraft) => {
    const last = peopleAt(draft.body, draft.body.length, mentionable, draft.mentions)
    if (!last || last.start === closed) return
    return completeAtEnd(draft.body, mentionable, draft.mentions, taken)
  }
  const [quote, setQuote] = useState<{ at: number; inserted: string }>()
  const quoted = quote && body.startsWith(quote.inserted, quote.at)
  if (quote && !quoted) setQuote(undefined)
  const appendQuote = (text: string) => {
    const latest = composerDraft(run.id)
    if (latest.busy) return
    const before = finishMention(latest) ?? latest
    const at = before.body.length
    const inserted = `${at && !before.body.endsWith('\n') ? '\n' : ''}“${text}”\n`
    setQuote({ at, inserted })
    write({ body: before.body + inserted, mentions: before.mentions, caret: at + inserted.length })
    textarea.current?.focus()
  }
  const removeQuote = quote && quoted && !busy && !dictating ? () => {
    const after = body.slice(quote.at + quote.inserted.length)
    const before = body.slice(0, quote.at)
    const next = before + (before && after && !before.endsWith('\n') ? '\n' : '') + after
    write({ body: next, caret: next.length })
    textarea.current?.focus()
  } : undefined
  /** Whether the words name something else too: a file, or a member who cannot open the session. */
  const taken = (words: string) => {
    const s = useStore.getState()
    const typed = `${words} `.toLowerCase()
    return namesFile(run, words) || Object.values(s.members).some((member) =>
      member.id !== s.info?.member.id && !people.includes(member) && `${member.display_name} `.toLowerCase().startsWith(typed))
  }
  /** The box as the input method's composition under way found it: its text is one edit, made when it ends. */
  const composed = useRef<{ body: string; mentions: DraftMention[]; shut: boolean }>(undefined)
  const change = (value: string, at: number, composing: boolean) => {
    if (preview !== undefined) return
    const from = composed.current ?? { body, mentions, shut }
    if (!composing) composed.current = undefined
    const completed = composing || from.shut ? undefined : completeTyped(from.body, value, at, mentionable, from.mentions, (words) => taken(words) || (value[at - 1] === '.' && namesFile(run, `${words}.`)))
    if (completed) write(completed)
    else {
      const shift = value.length - body.length
      if (closed !== undefined && at - shift <= closed) setClosed(closed + shift)
      saveComposerDraft(run.id, { body: value }, at)
      setCaret(at)
    }
    if (!reserved || !typingSideQuestion(value)) wakeOnTyping(value)
    setDismissed(false)
  }
  const pick = (item: Suggestion) => {
    if (isHostedActive(textarea) || composerDraft(run.id).busy || !trigger) return
    if (onUnwind && trigger.kind === '/' && item.id === unwindCommand.name) {
      setBody(body.slice(0, trigger.start) + body.slice(caret))
      onUnwind()
      return
    }
    write({ body: body.slice(0, trigger.start) + item.insert + body.slice(caret), caret: trigger.start + item.insert.length })
  }
  const mention = (person: Member) => {
    if (isHostedActive(textarea) || composerDraft(run.id).busy || !word) return
    write(addMention(body, word.start, caret, person.id, person.display_name, mentions))
  }
  const menu = useMentionMenu({
    id: listID,
    query: listing ? body.slice(trigger?.start ?? word?.start ?? caret, caret) : undefined,
    rows: [...matches.map((person) => person.id), ...suggestions.map((item) => item.id)],
    onPick: (index) => (index < matches.length ? mention(matches[index]!) : pick(suggestions[index - matches.length]!)),
    onClose: () => {
      setDismissed(true)
      setClosed(named?.start)
    },
  })

  const options = state?.config_options ?? []
  const optionsOff = busy || moderated || Boolean(connecting)
  const modelOption = options.find((option) => optionCategory(option) === 'model' && option.type === 'select')
  const modelName = (modelOption && currentChoice(modelOption)?.name) ?? run.model
  const canCompact = state?.commands?.some((command) => command.name === 'compact') ?? false
  const compactBlock = connecting ?? (moderated
    ? 'Take control of the conversation to compact it.'
    : busy || hasContent
      ? 'Clear the message box first, so nothing you typed is replaced.'
      : undefined)
  const compact = () => {
    if (isHostedActive(textarea)) return
    setBody('/compact ')
    setCaret(9)
    requestAnimationFrame(() => {
      textarea.current?.focus()
      textarea.current?.setSelectionRange(9, 9)
    })
  }

  const deliver = async (steer: boolean) => {
    if (holdSideQuestion()) return
    const attachments = images.getPaths()
    const lease = sessionLease(useStore, run.id)
    const typed = composerDraft(run.id)
    const completed = typed.busy ? undefined : finishMention(typed)
    if (completed) saveComposerDraft(run.id, { body: completed.body, mentions: completed.mentions })
    const latest = composerDraft(run.id)
    const { body: text, mentions } = sentMessage(latest.body, latest.mentions)
    if ((!text && !attachments.length) || latest.busy || !images.isReady()) return
    if (!lease && (!moderated || control.claiming)) {
      saveComposerDraft(run.id, { error: messageUnsent })
      return
    }
    if (!supportsImages && hasImages(latest.images)) {
      saveComposerDraft(run.id, { error: 'This agent does not support image prompts.' })
      return
    }
    const idempotency = draftSendKey(latest, text, attachments, mentions)
    const request = beginDraftRequest(run.id, 'busy', { idempotency, error: undefined, busyPrompt: true })
    // After Cancel a failure still shows on the draft it was sent from; a success stays silent.
    const settle = (settled: Partial<ComposerDraft>) => {
      const draft = composerDraft(run.id)
      if (request.current()) request.settle(settled)
      else if (settled.error && !draft.busy && draft.idempotency?.key === idempotency.key) saveComposerDraft(run.id, settled)
    }
    try {
      const result = await api.runInject(run.id, text, idempotency.key, { steer, lease, attachments, mentions })
      useStore.getState().upsertRoomMessage(result.message)
      const delivery = result.receipt === 'not_sent' || result.receipt === 'uncertain' ? result.receipt : result.message.state
      if (delivery === 'sent' || delivery === 'queued') settle(sentDraft)
      else if (delivery === 'uncertain') settle({ error: result.message.failure?.message ?? 'Delivery is uncertain. Your draft was kept; check the conversation before retrying.' })
      else settle({ error: result.message.failure?.message ?? 'The message was not sent. Your draft was kept.', idempotency: undefined })
    } catch (err) {
      settle({ error: message(err) })
    }
  }

  const act = (chosen: Pill) => {
    if (onUnwind && composerDraft(run.id).body.trim() === `/${unwindCommand.name}`) {
      setBody('')
      onUnwind()
      return
    }
    if (early) {
      setPressedEarly(true)
      return
    }
    if (composerDraft(run.id).busy || images.isUploading()) return
    if (chosen === 'ask') ask()
    else control.dispatch(() => perform(chosen))
  }
  const perform = (chosen: Pill) => {
    if (composerDraft(run.id).busy || images.isUploading()) return
    const lease = sessionLease(useStore, run.id)
    switch (chosen) {
      case 'resume':
        if (!holdSideQuestion()) void resume()
        return
      case 'resume-send':
        if (holdSideQuestion()) return
        void resume().then(async (resumed) => {
          if (resumed) await deliver(false)
        })
        return
      case 'interrupt':
      case 'stop-waiting':
        if (lease) void draftAttempt(run.id, () => api.runACPCancel(run.id, lease))
        return
      default:
        void deliver(chosen === 'steer')
    }
  }

  const setOption = (option: ConfigOption, value: string) => new Promise<boolean>((resolve) => {
    control.withControl(() => {
      const lease = sessionLease(useStore, run.id)
      return draftAttempt(run.id, () => lease ? api.runACPSetOption(run.id, option.id, value, lease) : Promise.reject(new Error(optionUnsent))).then(resolve)
    }, () => void draftAttempt(run.id, () => Promise.reject(new Error(optionUnsent))).then(resolve))
  })

  if (docked && (gate || reconnecting)) return null
  if (gate) {
    return (
      <ComposerFrame>
        {dock}
        <Closed
          runID={run.id}
          reason={gate.reason}
          failure={gate.interrupt || gate.restart ? error : undefined}
          shelf={shelf}
          tray={tray}
          action={gate.restart ? restart && <Button size="sm" busy={restart.disabled} onClick={restart.act}>{restart.label}</Button> : gate.interrupt && turnRunning && <StopButton pill="interrupt" label={late && !draft.busyPrompt ? stillWaiting : undefined} disabled={busy || Boolean(connecting)} onClick={() => act('interrupt')} />}
        />
        {gate.interrupt && <p role="status" className="sr-only">{connecting}</p>}
      </ComposerFrame>
    )
  }

  // Stopping does not depend on the draft, so it stays in reach while the box holds text.
  const stop = moderated || noSandbox || paused ? null : turnRunning ? 'interrupt' : waiting ? 'stop-waiting' : null
  const pillDisabled = busy || askDisabled || Boolean(connecting) || images.uploading || (pill !== 'resume' && (!images.ready || !hasContent || refusedImages || dictating))
  // The box describes what Enter does; Interrupt and Stop waiting carry their own hint.
  const enter: Pill = pill === 'interrupt' ? (state?.steering ? 'steer' : 'queue') : pill === 'stop-waiting' ? 'send' : pill
  const hintText = connecting ?? (pill === 'ask' ? askHint : ended ? endedHint(run, parks) : noSandbox ? (pill === 'resume' ? noSandboxHint(run, !docked && typingWakes(run, paused) !== undefined, parks) : pillHint['resume-send']) : control.hint ?? (moderated ? '' : turnRunning || pill === 'stop-waiting' || pill === 'resume' ? pillHint[enter] : starting ? startingHint : ''))
  const keyHint = coarse ? undefined : shortcutLabel(pill === 'queue' && state?.steering ? 'composer-queue' : 'composer-send')

  return (
    <ComposerFrame docked={docked}>
      {dock}
      {chat && (
        <ChatSelection
          key={`${run.harness}:${run.mode}`}
          run={run}
          viewport={chat}
          draft={draft.selectionQuestion}
          canAsk={sideQuestions}
          assistant={assistant}
          canQuote={!busy && !dictating}
          onQuote={appendQuote}
        />
      )}
      {confirmation}
      {images.uploadError && <ErrorLine onDismiss={images.clearError}>{images.uploadError}</ErrorLine>}
      <DraftFailure runID={run.id} failure={error} />
      {docked && <TypingIndicator runID={run.id} />}
      <DraftNotice runID={run.id} side={side !== null} />
      {askNotice}
      <ComposerBox
        textarea={textarea}
        autoFocus={autoFocus}
        collapsed={collapsed}
        askDisabled={askDisabled}
        uploading={images.uploading}
        value={preview ?? body}
        readOnly={busy}
        onIntent={control.claimIfFree}
        onPaste={images.onPaste}
        images={(
          <>
            <AttachmentChips images={images} disabled={busy} />
            {removeQuote && (
              <div className="mb-2 flex items-center gap-1.5 rounded-control bg-soft pl-2 text-ui-sm text-muted">
                <Reply aria-hidden className="size-3.5" />
                <span className="min-w-0 flex-1 truncate">Quote from Chat</span>
                <Button variant="ghost" size="sm" className="text-ui-sm" onClick={removeQuote}>Remove quote<X /></Button>
              </div>
            )}
          </>
        )}
        shelf={shelf}
        stop={stop && <StopButton shelf pill={stop} label={late && !draft.busyPrompt ? stillWaiting : undefined} disabled={busy || Boolean(connecting) || images.uploading} onClick={() => act(stop)} />}
        tray={tray}
        tools={(
          <>
            <AttachButton
              images={images}
              disabled={attachOff}
              textarea={textarea}
              unsupported={refusedImages ? 'This agent does not support image prompts.' : undefined}
            />
            <TemplateInsert run={run} textarea={textarea} disabled={busy} />
            <OptionPills options={options.filter((option) => optionCategory(option) === 'mode')} harness={run.harness} disabled={optionsOff} onSet={setOption} />
            <div className="ml-auto flex min-w-0 items-center gap-0.5">
              <OptionPills options={options.filter((option) => optionCategory(option) !== 'mode')} harness={run.harness} disabled={optionsOff} onSet={setOption} />
              {state?.usage && state.usage.size > 0 && (
                <ContextWindow
                  runID={run.id}
                  harness={run.harness}
                  usage={state.usage}
                  model={modelName}
                  compact={canCompact && !hostedActive ? { onCompact: compact, blocked: compactBlock } : undefined}
                />
              )}
            </div>
          </>
        )}
        send={(
          <>
            <DictationButton hostedPreview={hostedPreview} textarea={textarea} onInsert={setBody} className={cn(toolSquare, 'rounded-control')} />
            <SendActions
              pill={pill}
              plain={noSandbox && pill === 'resume'}
              steering={state?.steering}
              label={late && (draft.busyPrompt || !stop) ? stillWaiting : busy && draft.busyPrompt ? 'Sending…' : pillLook[pill].label}
              hint={keyHint}
              description={hintText}
              disabled={pillDisabled}
              onAct={act}
              onCancel={late && draft.busyPrompt ? () => saveComposerDraft(run.id, { busy: undefined }) : undefined}
            />
          </>
        )}
        onChange={change}
        onComposition={(ended) => {
          if (ended) change(ended.value, ended.selectionStart, false)
          else composed.current = { body, mentions, shut }
        }}
        onCaret={preview === undefined ? setCaret : undefined}
        onFocusChange={(next) => {
          setFocused(next)
          onFocusChange(next)
        }}
        onSend={() => {
          if (hasContent) act(pill)
        }}
        onQueue={() => {
          if (hasContent) act(side !== null ? 'ask' : turnRunning ? 'queue' : 'send')
        }}
        onEscape={onEscape}
        placeholder={connecting ?? (ended ? endedPlaceholder : noSandbox ? noSandboxPlaceholder : run.conversation_error ? 'Your message waits until a conversation opens' : starting ? 'Message the agent while it starts' : turnRunning || waiting ? 'Message the agent while it works' : notFinishedYet(run) ? (people.length > 0 ? 'Say what is left to do, @ for people and files' : 'Say what is left to do, / for commands, @ for files') : people.length > 0 ? 'Message, / commands, @ people and files' : 'Message the agent, / for commands, @ for files')}
        describedBy={hintID}
        combobox={menu.combobox}
        menu={<SuggestionList id={listID} people={matches} items={suggestions} active={menu.active} onPerson={mention} onPick={pick} />}
        onKeyDown={(event) => {
          if (!busy && !isHostedActive(textarea) && !menu.onKeyDown(event) && !menu.combobox.expanded) recall(event)
        }}
      />
      {preview === undefined && <MentionTint textarea={textarea} body={body} mentions={side === null ? mentions : []} />}
      <ComposerHint id={hintID} uploading={images.uploading} description={hintText} />
      <p role="status" className="sr-only">{connecting}</p>
    </ComposerFrame>
  )
}

export function Composer(props: ComposerProps) {
  const { run } = props
  const drop = useComposerDrop(props.docked)
  const onDropStatus = props.onDropStatus ?? drop.reportStatus
  const ModeComposer = run.acp ? EnhancedComposer : StandardComposer
  const composer = <ModeComposer key={run.id} {...props} onDropStatus={onDropStatus} />
  if (props.onDropStatus) return composer
  return (
    <div className="relative shrink-0" {...drop.handlers}>
      {composer}
      {drop.overlay}
    </div>
  )
}
