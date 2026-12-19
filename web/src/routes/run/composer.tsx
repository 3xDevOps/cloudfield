import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import type * as React from 'react'
import { flushSync } from 'react-dom'
import { Confirm } from '@/components/confirm'
import { DictationButton } from '@/components/dictation/dictation-button'
import { DictationNotice } from '@/components/dictation/dictation-notice'
import { useDictationState } from '@/components/dictation/state'
import { ArrowUp, CornerUpRight, ListPlus, MessagesSquare, Play, Square } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CalloutRow } from '@/components/ui/callout'
import { Textarea } from '@/components/ui/textarea'
import { Tooltip } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { isPress, shortcutLabel, useKeybindings } from '@/lib/keybindings'
import { message } from '@/lib/format'
import { agentNotRunning, keptCheckout } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import { useCanResume, useResumeRun } from '@/lib/resume'
import type { ConfigOption } from '@/lib/session-types'
import { notFinishedYet } from '@/lib/status'
import { useImplicitControl, type AgentTerminal } from '@/routes/run/agent-terminal'
import { AttachmentChips } from '@/routes/run/composer-attachments'
import { AttachButton, dropRoom, useComposerDrop, type ComposerDropStatus } from '@/routes/run/composer-dropzone'
import { hasImages, useComposerImages } from '@/routes/run/composer-images'
import { ContextWindow } from '@/routes/run/context-window'
import { usePromptHistory } from '@/routes/run/composer-history'
import { commandSuggestions, currentChoice, OptionPills, SuggestionList, triggerAt, useFileSuggestions, type Suggestion } from '@/routes/run/composer-menus'
import { beginDraftRequest, composerBlock, composerDraft, draftSendKey, endedHint, enhancedBlock, noSandboxHint, pillFor, pillHint, saveComposerDraft, sentDraft, startingHint, useComposerDraft, type ComposerDraft, type Pill } from '@/routes/run/composer-state'
import { TemplateInsert } from '@/routes/run/composer-templates'
import { assistantQuestionContext, btwCommand, sideQuestionOf, useSideQuestionMode } from '@/routes/run/side-questions'
import type { RunRoom } from '@/routes/run/room'
import { DraftNotice, TypingIndicator, typingWakes, useWakeOnTyping } from '@/routes/run/typing'
import { sessionColumn } from '@/routes/run/session-rows'
import { useStore } from '@/store'
import { assistantSwitchOn } from '@/store/assistant'
import { useCapability, useSelf } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import { useParks } from '@/store/parks'
import { isTerminal, type RunRecord } from '@/store/runs'
import { sessionLease } from '@/store/session-stream'
import { backgroundWait } from '@/store/sessions'
import { cn } from '@/lib/utils'

interface ComposerProps {
  run: RunRecord
  agent: AgentTerminal
  room: RunRoom
  textarea: React.RefObject<HTMLTextAreaElement | null>
  onFocusChange: (focused: boolean) => void
  /** The gate can keep the box unmounted, so focusing waits for it to mount. */
  autoFocus?: boolean
  /** One line with a send button, for a docked box nobody has opened. The field is the same one, so a press on it keeps its focus when the box opens. */
  collapsed?: boolean
  /** Under a view other than Chat: the frame spans its tile below a seam. */
  docked?: boolean
  dock?: React.ReactNode
  onEscape: () => void
  onDropStatus?: (status: ComposerDropStatus) => void
}

function ComposerFrame({ docked, children }: { docked?: boolean; children: React.ReactNode }) {
  return (
    <div className={cn('shrink-0 bg-canvas pb-[max(0px,calc(var(--keyboard-inset,0px)-env(safe-area-inset-bottom)))]', docked && 'border-t border-seam')}>
      <div className={cn('flex flex-col gap-2', docked ? 'px-4 pt-2 pb-4' : cn(sessionColumn, 'pb-4'))}>{children}</div>
    </div>
  )
}

// useResumeRun's refusal: `Resume failed: <the server's words>`, or `Retry failed: ...` after a failed start.
const resumeRefusal = /^(Resume|Retry) failed: ([\s\S]+)$/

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
  return (
    <div role="alert" className="flex items-start gap-2 text-ui-sm text-state-failed">
      <span className="min-w-0 flex-1 break-words">{failure}</span>
      <Button size="sm" variant="ghost" onClick={onDismiss}>Dismiss</Button>
    </div>
  )
}

function Closed({ runID, reason, action, failure }: { runID: string; reason: string; action?: React.ReactNode; failure?: string }) {
  return (
    <>
      <DraftFailure runID={runID} failure={failure} />
      <div className="flex min-h-14 min-w-0 items-center gap-2 rounded-composer border border-seam bg-chrome py-2 pl-4 pr-2">
        <p role="status" className="min-w-0 flex-1 text-ui-sm text-muted">{reason}</p>
        {action}
      </div>
    </>
  )
}

const endedPlaceholder = 'Write a message to send when it resumes'

// Only a person's Resume starts a sandbox after one is removed at its disk limit, and Resume and send is one.
const noSandboxPlaceholder = (run: RunRecord) => (run.sandbox?.released_for === 'disk' ? 'Message the agent - sending resumes the session' : 'Your message waits until the sandbox is up')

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
      return latest.body === draft.body && latest.images === draft.images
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

const pillLook: Record<Pill, { label: string; Icon: typeof ArrowUp; variant: 'primary' | 'danger' }> = {
  send: { label: 'Send', Icon: ArrowUp, variant: 'primary' },
  steer: { label: 'Steer', Icon: CornerUpRight, variant: 'primary' },
  queue: { label: 'Queue', Icon: ListPlus, variant: 'primary' },
  interrupt: { label: 'Interrupt', Icon: Square, variant: 'danger' },
  'stop-waiting': { label: 'Stop waiting', Icon: Square, variant: 'danger' },
  resume: { label: 'Resume', Icon: Play, variant: 'primary' },
  'resume-send': { label: 'Resume and send', Icon: Play, variant: 'primary' },
  ask: { label: 'Ask', Icon: MessagesSquare, variant: 'primary' },
}

function ComposerBox({ textarea, autoFocus, collapsed, value, onIntent, onChange, onCaret, onFocusChange, onSend, onQueue, onEscape, placeholder, describedBy, menu, onKeyDown, combobox, onPaste, readOnly, askDisabled, images, footer }: {
  textarea: React.RefObject<HTMLTextAreaElement | null>
  autoFocus?: boolean
  collapsed?: boolean
  value: string
  onIntent?: () => void
  onChange: (value: string, caret: number) => void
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
  askDisabled?: boolean
  images?: React.ReactNode
  footer: React.ReactNode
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
  // The box opens with its footer where the one line was pressed: for 400ms or until the pointer moves the footer takes no press, or a double-click would open a menu.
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
      <div
        className={cn('@container relative overflow-hidden rounded-composer border border-seam bg-chrome', focused && 'border-control', collapsed && 'flex items-center pr-1')}
        onMouseDown={(event) => {
          if (opening && event.target === event.currentTarget) event.preventDefault()
        }}
      >
      {!collapsed && images}
      <Textarea
        variant="embedded"
        ref={textarea}
        aria-label="Message the agent"
        aria-describedby={describedBy}
        role={combobox ? 'combobox' : undefined}
        aria-expanded={combobox?.expanded}
        aria-controls={combobox?.expanded ? combobox.controls : undefined}
        aria-activedescendant={combobox?.active}
        aria-autocomplete={combobox ? 'list' : undefined}
        rows={collapsed ? 1 : 2}
        value={value}
        readOnly={readOnly}
        onPaste={onPaste}
        placeholder={collapsed ? 'Message the agent' : placeholder}
        className={cn('resize-none', collapsed ? 'my-2 h-5 min-h-0 flex-1 overflow-hidden py-0 whitespace-pre [mask-image:linear-gradient(to_right,black_calc(100%-1.5rem),transparent)] coarse:h-5' : '[field-sizing:content] max-md:[--composer-lines:7.5rem]')}
        style={{ maxHeight: 'var(--composer-lines, 12rem)' }}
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
          onChange(event.target.value, event.target.selectionStart)
        }}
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
          <Button variant="ghost" size="icon-sm" label="Send" disabled={!value.trim() || readOnly || askDisabled} onClick={onSend}>
            <ArrowUp />
          </Button>
        </>
      ) : (
        <div className={cn('wrap-from-end min-w-0 items-center gap-1 px-2 pb-2', opening && 'pointer-events-none')}>{footer}</div>
      )}
      </div>
    </div>
  )
}

function ComposerHint({ id, uploading, shown, description }: { id: string; uploading: boolean; shown?: boolean; description: string }) {
  return uploading
    ? <p id={id} role="status" className="line-clamp-2 px-4 text-ui-sm text-muted">Uploading…</p>
    : <p id={id} className={shown ? 'px-4 text-ui-sm text-muted' : 'sr-only'}>{description}</p>
}

function SendActions({ pill, plain, label, hint, description, disabled, onClick, onCancel, dictation }: {
  pill: Pill
  /** The header holds the filled button for this state. */
  plain?: boolean
  label: string
  hint?: string
  description: string
  disabled: boolean
  onClick: () => void
  onCancel?: () => void
  dictation: React.ReactNode
}) {
  const look = pillLook[pill]
  const variant = plain ? 'secondary' : look.variant
  const tip = [hint ? `${look.label} (${hint})` : look.label, description].filter(Boolean).join('. ')
  const stop = pill === 'interrupt' ? 'Interrupt the agent' : pill === 'stop-waiting' ? 'Stop waiting for background work' : undefined
  const icon = <look.Icon className={cn(stop && 'size-3 fill-current coarse:size-4')} />
  return (
    <div className="ml-auto flex shrink-0 items-center gap-1">
      {dictation}
      {onCancel && <Button size="sm" variant="ghost" onClick={onCancel}>Cancel</Button>}
      <Tooltip content={tip}>
        <span className="inline-flex">
          {(pill === 'send' || stop) && label === look.label ? (
            <Button size="round" variant={variant} label={stop ?? look.label} hint={false} disabled={disabled} onClick={onClick}>
              {icon}
            </Button>
          ) : (
            <Button
              size="pill"
              variant={variant}
              hint={false}
              aria-label={stop}
              disabled={disabled}
              onClick={onClick}
            >
              {icon}
              {label}
            </Button>
          )}
        </span>
      </Tooltip>
    </div>
  )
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
    const result = assistant
      ? await api.runSideAsk(runID, question, idempotency.key, assistant)
      : await api.runSideAsk(runID, question, idempotency.key)
    useStore.getState().upsertSideQuestion(result)
    useStore.getState().openSideQuestions(runID)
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
  const ready = useStore((s) => reviewing && (!s.assistantStatus?.agent || s.assistantStatus.agent === 'claude') && s.assistantStatus?.agents.some((agent) => agent.name === 'claude' && agent.ready))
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
    <Confirm
      title="Ask your Claude Code Assistant?"
      description={(
        <>
          <span className="block">Claude Code receives your question and earlier side questions and answers. It also receives {assistantQuestionContext(run.mode === 'tui')}. No terminal captures. It can’t run tools.</span>
          <span className="mt-2 block">Usage is charged to your own Claude Code sign-in. Everyone with access to this session can see the question and answer.</span>
        </>
      )}
      action={ready ? 'Ask my Assistant' : 'Open Assistant settings'}
      pending={ready ? 'Asking…' : 'Opening…'}
      onClose={() => setReview(undefined)}
      onConfirm={async () => {
        const latest = composerDraft(run.id)
        if (currentMode.current !== 'assistant' || !assistantSwitchOn(useStore.getState())) throw new Error('Side questions are unavailable right now.')
        if (latest.body !== draft.body || latest.images.length || latest.busy || latest.uploading) {
          throw new Error('The draft changed. Review it before asking again.')
        }
        if (!ready) {
          useStore.getState().navigate('settings', { section: 'assistant' })
          return
        }
        await sendSideQuestion(run.id, latest, side, run.mode === 'acp' ? 'acp' : 'tui')
      }}
    >
      <blockquote className="max-h-32 overflow-y-auto rounded-md bg-chrome p-3 text-ui-sm break-words whitespace-pre-wrap">{side}</blockquote>
      {!ready && <p className="text-ui-sm text-muted">Set up Claude Code for your Assistant first. Your draft stays here.</p>}
    </Confirm>
  ) : null
  const hint = askDisabled ? 'Side questions are unavailable right now. Your draft won’t be sent to the agent.'
    : side === '' ? 'Opens Side questions without asking a question.'
    : assistant ? 'Review what to share with your Claude Code Assistant before asking.'
    : run.mode === 'tui' ? 'Uses the model the session started with, not changes made in the terminal.'
    : pillHint.ask
  return { sideQuestions, reserved, side, askDisabled, holdSideQuestion, ask, confirmation, hint, assistant }
}

function StandardComposer({ run, agent, room, textarea, autoFocus, onFocusChange, onEscape, onDropStatus }: ComposerProps) {
  const self = useSelf(run.workspace_id)
  const cap = useCapability()
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const coarse = useMediaQuery(coarsePointer)
  const draft = useComposerDraft(run.id)
  const { body } = draft
  const busy = Boolean(draft.busy)
  const late = usePastDeadline(busy)
  const dictating = useDictationState(textarea).active
  const hintID = useId()
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const wakeOnTyping = useWakeOnTyping(run, maySteer)
  const block = composerBlock(run, maySteer, useCanResume(run))
  const ended = isTerminal(run.status)
  const { sideQuestions, reserved, side, askDisabled, holdSideQuestion, ask, confirmation, hint: askHint, assistant } = useSideQuestionDraft(run, draft)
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

  if (block) return <ComposerFrame><Closed runID={run.id} reason={block} /></ComposerFrame>

  return (
    <ComposerFrame>
      {confirmation}
      <DraftFailure runID={run.id} failure={error} onDismiss={() => {
        images.clearError()
        saveComposerDraft(run.id, { error: undefined })
        if (room.errorFromComposer) room.clearError()
      }} />
      <ComposerBox
        textarea={textarea}
        autoFocus={autoFocus}
        value={body}
        readOnly={Boolean(draft.busy)}
        onIntent={control.claimIfFree}
        onChange={(next) => {
          saveComposerDraft(run.id, { body: next })
          if (!reserved || !typingSideQuestion(next)) wakeOnTyping(next)
        }}
        onFocusChange={onFocusChange}
        onSend={send}
        onEscape={onEscape}
        onQueue={side !== null ? send : undefined}
        placeholder={ended ? endedPlaceholder : noSandbox ? noSandboxPlaceholder(run) : agentNotRunning(run) ? 'Your message waits until the agent runs again' : notFinishedYet(run) ? 'Say what is left to do' : assistant ? 'Message the agent, /btw to ask your Assistant' : sideQuestions ? 'Message the agent, /btw for a side question' : 'Message the agent'}
        describedBy={hintID}
        onPaste={images.onPaste}
        images={<AttachmentChips images={images} disabled={busy} />}
        footer={(
          <>
            <div className="flex items-center gap-1">
              <AttachButton images={images} disabled={attachOff} textarea={textarea} />
              <TemplateInsert run={run} textarea={textarea} disabled={busy} />
            </div>
            <SendActions
              pill={pill}
              plain={noSandbox && pill === 'resume'}
              label={late ? stillWaiting : busy ? (pill === 'resume' ? 'Resuming…' : 'Sending…') : pillLook[pill].label}
              hint={coarse ? undefined : shortcutLabel('composer-send')}
              description={hint}
              disabled={busy || askDisabled || (pill !== 'resume' && (!body.trim() || !images.ready || dictating))}
              onClick={pill === 'resume' ? () => void resume() : send}
              onCancel={late ? () => saveComposerDraft(run.id, { busy: undefined }) : undefined}
              dictation={<DictationButton textarea={textarea} onInsert={(next) => saveComposerDraft(run.id, { body: next })} />}
            />
          </>
        )}
      />
      <DraftNotice runID={run.id} side={side !== null} />
      <ComposerHint id={hintID} uploading={uploading} shown={side !== null || (noSandbox ? !startFailed && !kept : Boolean(control.hint))} description={hint} />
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

function EnhancedComposer({ run, agent, textarea, autoFocus, collapsed, docked, onFocusChange, dock, onEscape, onDropStatus }: ComposerProps) {
  const mobile = useIsMobile()
  const self = useSelf(run.workspace_id)
  const cap = useCapability()
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const session = useStore((s) => s.acpSessions[run.id])
  const paused = useStore((s) => s.pausedRuns[run.id] ?? run.paused ?? false)
  const parks = useParks(run)
  const control = useComposerControl(run, agent)
  const coarse = useMediaQuery(coarsePointer)
  const draft = useComposerDraft(run.id)
  const { body, error } = draft
  const busy = Boolean(draft.busy)
  const late = usePastDeadline(busy)
  const dictating = useDictationState(textarea).active
  const setBody = (next: string) => saveComposerDraft(run.id, { body: next })
  const [caret, setCaret] = useState(0)
  const [focused, setFocused] = useState(false)
  const [active, setActive] = useState(0)
  const hintID = useId()
  const listID = useId()
  const queueHeld = useQueueHeld(focused)

  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  // A docked composer unmounts while a wake resubscribes the agent stream, which would take the field from under the member.
  const wakeOnTyping = useWakeOnTyping(run, maySteer && !docked)
  const state = session?.state
  const stream = session?.stream
  const connecting = stream === 'live' || stream === 'refused' ? undefined : stream === 'reconnecting' || stream === 'offline' ? 'Reconnecting to the agent…' : 'Connecting to the agent…'
  // Control and the background wait read as off while the stream is down: the composer keeps its last live shape.
  const lastLive = useRef<{ canAct: boolean; waiting: boolean }>(undefined)
  if (stream === 'live') lastLive.current = { canAct: control.canAct, waiting: backgroundWait(run, session) !== null }
  const shape = lastLive.current
  const ended = isTerminal(run.status)
  const noSandbox = ended || run.sandbox?.state === 'none' || run.sandbox?.state === 'releasing'
  const startFailed = !ended && run.sandbox?.state === 'none' && Boolean(run.sandbox.error)
  const kept = keptCheckout(run)
  const starting = session?.starting || run.sandbox?.state === 'starting'
  const resume = useDraftResume(run)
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
  const { sideQuestions, reserved, side, askDisabled, holdSideQuestion, ask, confirmation, hint: askHint, assistant } = useSideQuestionDraft(run, draft)
  const images = useComposerImages(run.id, !blocked && !ended && side === null && cap.hasMethod('terminal.file'))
  const attachOff = busy || blocked || ended || side !== null || !cap.hasMethod('terminal.file')
  const drop = dropRoom(images, attachOff)
  useEffect(() => onDropStatus?.({ ...drop, upload: images.upload }), [drop.blocked, drop.limit, images.upload, onDropStatus])
  const refusedImages = !supportsImages && hasImages(images.previews)
  const hasContent = Boolean(body.trim()) || images.previews.length > 0
  const pill = side !== null ? 'ask' : moderated && !noSandbox ? 'send' : pillFor({ paused, noSandbox, startFailed: startFailed || ended || !!kept, turnRunning, backgroundWait: waiting, steering: state?.steering ?? false, queueHeld, empty: !hasContent })

  const [dismissed, setDismissed] = useState(false)
  const trigger = focused && !dismissed ? triggerAt(body, caret) : null
  const files = useFileSuggestions(run.workspace_id, run.id, trigger?.kind === '@' ? trigger.query : null)
  const btw = assistant ? { ...btwCommand, description: 'Ask your Claude Code Assistant after review' } : btwCommand
  const agentCommands = state?.commands ?? []
  const commands = !reserved ? agentCommands : [
    ...(sideQuestions ? [btw] : []),
    ...agentCommands.filter((command) => command.name !== btw.name),
  ]
  const suggestions: Suggestion[] = trigger?.kind === '/' ? commandSuggestions(commands, trigger.query) : trigger?.kind === '@' ? files : []
  const current = Math.min(active, Math.max(0, suggestions.length - 1))
  const recall = usePromptHistory(run.id, body, (next) => {
    setBody(next)
    setDismissed(true)
  })

  const pick = (item: Suggestion) => {
    if (composerDraft(run.id).busy) return
    if (!trigger) return
    const next = body.slice(0, trigger.start) + item.insert + body.slice(caret)
    const at = trigger.start + item.insert.length
    // A key can arrive before the next frame. Place the caret as soon
    // as React writes the inserted text, before that key moves it.
    flushSync(() => {
      setBody(next)
      setCaret(at)
      setActive(0)
    })
    textarea.current?.setSelectionRange(at, at)
  }

  const modelOption = state?.config_options?.find((option) => option.category === 'model' && option.type === 'select')
  const modelName = (modelOption && currentChoice(modelOption)?.name) ?? run.model
  const canCompact = state?.commands?.some((command) => command.name === 'compact') ?? false
  const compactBlock = connecting ?? (moderated
    ? 'Take control of the conversation to compact it.'
    : busy || hasContent
      ? 'Clear the message box first, so nothing you typed is replaced.'
      : undefined)
  const compact = () => {
    setBody('/compact ')
    setCaret(9)
    requestAnimationFrame(() => {
      textarea.current?.focus()
      textarea.current?.setSelectionRange(9, 9)
    })
  }

  const deliver = async (steer: boolean) => {
    if (holdSideQuestion()) return
    const latest = composerDraft(run.id)
    const text = latest.body.trim()
    const attachments = images.getPaths()
    const lease = sessionLease(useStore, run.id)
    if ((!text && !attachments.length) || latest.busy || !images.isReady()) return
    if (!lease && (!moderated || control.claiming)) {
      saveComposerDraft(run.id, { error: messageUnsent })
      return
    }
    if (!supportsImages && hasImages(latest.images)) {
      saveComposerDraft(run.id, { error: 'This agent does not support image prompts.' })
      return
    }
    const idempotency = draftSendKey(latest, text, attachments)
    const request = beginDraftRequest(run.id, 'busy', { idempotency, error: undefined, busyPrompt: true })
    // After Cancel a failure still shows on the draft it was sent from; a success stays silent.
    const settle = (settled: Partial<ComposerDraft>) => {
      const draft = composerDraft(run.id)
      if (request.current()) request.settle(settled)
      else if (settled.error && !draft.busy && draft.idempotency?.key === idempotency.key) saveComposerDraft(run.id, settled)
    }
    try {
      const result = await api.runInject(run.id, text, idempotency.key, { steer, lease, attachments })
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
    if (connecting || composerDraft(run.id).busy || images.isUploading()) return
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

  if (docked && blocked) return null
  if (gate) {
    return (
      <ComposerFrame>
        {dock}
        <Closed
          runID={run.id}
          reason={gate.reason}
          failure={gate.interrupt ? error : undefined}
          action={gate.interrupt && turnRunning && (
            <Button size="sm" variant={mobile ? 'secondary' : 'danger'} aria-label="Interrupt the agent" hint={pillHint.interrupt} disabled={busy || Boolean(connecting)} onClick={() => act('interrupt')}>
              <Square className="fill-current" />
              Interrupt
            </Button>
          )}
        />
        {gate.interrupt && <p role="status" className="sr-only">{connecting}</p>}
      </ComposerFrame>
    )
  }

  const stops = pill === 'interrupt' || pill === 'stop-waiting'
  const pillDisabled = busy || askDisabled || Boolean(connecting) || images.uploading || (!stops && pill !== 'resume' && (!images.ready || !hasContent || refusedImages || dictating))
  const hintText = connecting ?? (pill === 'ask' ? askHint : ended ? endedHint(run, parks) : noSandbox ? (pill === 'resume' ? noSandboxHint(run, !docked && typingWakes(run, paused) !== undefined, parks) : pillHint['resume-send']) : control.hint ?? (moderated ? '' : turnRunning || pill === 'stop-waiting' || pill === 'resume' ? pillHint[pill] : starting ? startingHint : ''))
  const showHint = connecting ? hasContent : pill === 'ask' ? askDisabled : noSandbox ? !startFailed && !kept && !docked : !collapsed && Boolean(control.hint)
  const keyHint = coarse || stops ? undefined : pill === 'steer' ? `${shortcutLabel('composer-send')}; ${shortcutLabel('composer-queue')} queues` : shortcutLabel(pill === 'queue' && state?.steering ? 'composer-queue' : 'composer-send')

  return (
    <ComposerFrame docked={docked}>
      {dock}
      {confirmation}
      {images.uploadError && (
        <div role="alert" className="flex items-start gap-2 text-ui-sm text-state-failed">
          <span className="min-w-0 flex-1 break-words">{images.uploadError}</span>
          <Button size="sm" variant="ghost" onClick={images.clearError}>Dismiss</Button>
        </div>
      )}
      <DraftFailure runID={run.id} failure={error} />
      {docked && <TypingIndicator runID={run.id} />}
      <ComposerBox
        textarea={textarea}
        autoFocus={autoFocus}
        collapsed={collapsed}
        askDisabled={askDisabled}
        value={body}
        readOnly={busy}
        onIntent={control.claimIfFree}
        onPaste={images.onPaste}
        images={<AttachmentChips images={images} disabled={busy} />}
        footer={(
          <>
            <div className="flex items-center gap-1">
              <AttachButton
                images={images}
                disabled={attachOff}
                textarea={textarea}
                unsupported={refusedImages ? 'This agent does not support image prompts.' : undefined}
              />
              <TemplateInsert run={run} textarea={textarea} disabled={busy} />
            </div>
            <OptionPills options={state?.config_options ?? []} disabled={busy || moderated || Boolean(connecting)} onSet={setOption} />
            {state?.usage && state.usage.size > 0 && (
              <ContextWindow
                runID={run.id}
                harness={run.harness}
                usage={state.usage}
                model={modelName}
                compact={canCompact ? { onCompact: compact, blocked: compactBlock } : undefined}
              />
            )}
            <SendActions
              pill={pill}
              plain={noSandbox && pill === 'resume'}
              label={late ? stillWaiting : busy && draft.busyPrompt ? 'Sending…' : pillLook[pill].label}
              hint={keyHint}
              description={hintText}
              disabled={pillDisabled}
              onClick={() => act(pill)}
              onCancel={late && draft.busyPrompt ? () => saveComposerDraft(run.id, { busy: undefined }) : undefined}
              dictation={<DictationButton textarea={textarea} onInsert={setBody} />}
            />
          </>
        )}
        onChange={(value, at) => {
          setBody(value)
          if (!reserved || !typingSideQuestion(value)) wakeOnTyping(value)
          setCaret(at)
          setActive(0)
          setDismissed(false)
        }}
        onCaret={setCaret}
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
        placeholder={connecting ?? (ended ? endedPlaceholder : noSandbox ? noSandboxPlaceholder(run) : run.conversation_error ? 'Your message waits until a conversation opens' : starting ? 'Message the agent while it starts' : turnRunning || waiting ? 'Message the agent while it works' : notFinishedYet(run) ? 'Say what is left to do, / for commands, @ for files' : 'Message the agent, / for commands, @ for files')}
        describedBy={hintID}
        combobox={{ expanded: suggestions.length > 0, controls: listID, active: suggestions.length ? `${listID}-${current}` : undefined }}
        menu={<SuggestionList id={listID} items={suggestions} active={current} onPick={pick} />}
        onKeyDown={(event) => {
          if (busy) return
          if (suggestions.length === 0) {
            recall(event)
            return
          }
          if (event.nativeEvent.isComposing) return
          if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault()
            setActive((current + (event.key === 'ArrowDown' ? 1 : -1) + suggestions.length) % suggestions.length)
          } else if ((event.key === 'Enter' && !event.metaKey && !event.ctrlKey) || event.key === 'Tab') {
            event.preventDefault()
            pick(suggestions[current]!)
          } else if (event.key === 'Escape') {
            event.preventDefault()
            setDismissed(true)
          }
        }}
      />
      <DraftNotice runID={run.id} side={side !== null} />
      <ComposerHint id={hintID} uploading={images.uploading} shown={showHint} description={hintText} />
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
