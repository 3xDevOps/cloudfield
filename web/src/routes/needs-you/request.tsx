import { useEffect, useId, useRef, useState } from 'react'
import { toast } from 'sonner'
import { DecisionButtons, type DecisionAnswers } from '@/components/decision-buttons'
import { deliveryLabel } from '@/components/palette/inject-dialog'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Code, CodeBlock } from '@/components/ui/code'
import { IconTile } from '@/components/ui/icon-tile'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped, listedRequest, RequestCard } from '@/components/ui/request-card'
import { AnswerRows, listedFooter, RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { RequestSection } from '@/components/ui/request-section'
import { StateBadge, type Mark, type Tone } from '@/components/ui/status-dot'
import { Textarea } from '@/components/ui/textarea'
import { checkoutSize, KeptCheckouts, KeptReason, measured, useMayDiscard } from '@/components/unpublished-branches'
import { type Always, api } from '@/lib/api'
import { message } from '@/lib/format'
import { useCanResume } from '@/lib/resume'
import { memberName } from '@/lib/member-name'
import { needsYouConditions, openAction, plainNeedsInputAction, replyAnswers, replyRefused, stallInReason, stallOf, type PrimaryAction } from '@/lib/needs-you'
import type { AttentionItem, RoomPostResult, RunInputRespondResult } from '@/lib/types'
import { noLongerAnswers, ResumeIfAllowed, targetRoute, useRowResume } from '@/routes/board/card-action'
import { freshAttention, refreshAttention } from '@/routes/needs-you/attention'
import { leadLine } from '@/routes/needs-you/lead-line'
import { Held, Outcome, useQueued } from '@/routes/needs-you/queue'
import { useAgentAction, useMaySteer } from '@/routes/run/agent-callout'
import { alwaysOffer, pageAnswerableKinds, toolRequest } from '@/routes/run/auto-allow'
import { AlwaysAllowChoices, type AlwaysRead, readAfterAlways, useAutoAllowSupported } from '@/routes/run/auto-allow-status'
import { runRoute } from '@/routes/run/views'
import { FormFields, missingRequired } from '@/routes/run/session-form'
import { useStore } from '@/store'
import { useStale } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'

/** The answer inside a card: `held` lets digits pick it, `later` ends its last row. */
interface AnswerProps {
  item: AttentionItem
  onError: (error?: string) => void
  held: boolean
  later: React.ReactNode
}

/** What a card's badge says: what is asked, or the state of a session that asks nothing in words. */
function badgeOf(item: AttentionItem, stalled: boolean, reply: boolean): { tone: Tone; mark?: Mark; word: string } {
  switch (item.kind) {
    case 'permission':
      return { tone: 'needs-you', word: item.request?.carry_kind === 'unconfined_start' ? 'Start request' : 'Permission' }
    case 'question':
    case 'room-question':
      return { tone: 'needs-you', word: 'Question' }
    case 'queued-message':
      return { tone: 'needs-you', word: 'Message' }
    case 'needs-input':
      return stalled ? { tone: 'waiting', mark: 'stall', word: 'Stalled' } : { tone: 'needs-you', word: reply ? 'Reply' : 'Needs you' }
    case 'conversation':
      return { tone: 'disconnected', word: item.reason.startsWith('Agent not running') ? 'Agent not running' : 'Disconnected' }
    case 'disconnected':
      return { tone: 'disconnected', word: 'Disconnected' }
    case 'blocked':
      return { tone: 'needs-you', word: 'Blocked' }
    case 'failed':
      return { tone: 'failed', word: 'Failed' }
    case 'ended':
      return { tone: 'interrupted', word: 'Interrupted' }
    case 'checkout-kept':
      return { tone: 'needs-you', word: 'Checkout kept' }
    case 'checkout-refused':
      return { tone: 'needs-you', word: 'Diff not current' }
  }
  return { tone: 'needs-you', word: 'Needs you' }
}

function useOpen(item: AttentionItem, run: RunRecord | undefined) {
  const navigate = useStore((s) => s.navigate)
  return () => {
    const route = targetRoute(run ?? { id: item.run_id }, needsYouConditions.find((c) => c.id === item.kind)?.target(run))
    navigate(route.name, route.params, { remember: false })
  }
}

function settle(result: RunInputRespondResult) {
  if (result.status === 'already_answered') toast.info('Already answered: an earlier answer won')
  void refreshAttention()
}

/**
 * Whether the server took the reply. A refused one keeps its draft under a fresh key so a resend
 * tries again; an uncertain one keeps its key so a resend cannot deliver it twice.
 */
function settleMessage(result: RoomPostResult): { outcome: 'taken' | 'refused' | 'uncertain'; label: string } {
  const reason = result.message.failure?.message
  const label = `Reply ${deliveryLabel(result).toLowerCase()}${reason ? `: ${reason}` : ''}`
  void refreshAttention()
  if (result.receipt === 'uncertain' || result.message.state === 'uncertain') return { outcome: 'uncertain', label }
  if (result.receipt === 'not_sent' || result.message.state === 'not_sent' || result.message.state === 'denied') return { outcome: 'refused', label }
  toast.success(label)
  return { outcome: 'taken', label }
}

/** Approve and Deny answer this request by id, so a tap that lands after it changed decides nothing else. */
const decisionOptions = (item: AttentionItem) => {
  const options = item.request?.options ?? []
  // An id another option shares would answer with that option too: such a request is answered in the session.
  const only = (kind: string) => {
    const option = options.find((o) => o.kind === kind)
    return option && options.filter((o) => o.id === option.id).length === 1 ? option : undefined
  }
  const allow = only('allow_once')
  const deny = only('reject_once')
  return allow && deny ? { allow, deny } : undefined
}

/** The request's own text the card shows under its reason; none when the reason already says it. */
function shownDetail(item: AttentionItem, reason = item.reason): string | undefined {
  const raw = item.kind === 'permission' ? item.request?.title : item.message?.body ?? item.request?.title
  return raw?.trim() && !reason.includes(raw) ? raw : undefined
}

/** A start request's question, why the session cannot start carried, and the error of the start allowed before. */
function StartParts({ request }: { request: NonNullable<AttentionItem['request']> }) {
  return (
    <>
      <p className="mt-1.5 break-words text-text">{request.carry_question}</p>
      <p className="mt-1 break-words text-text">{request.carry_reason}</p>
      {request.carry_failed && (
        <>
          <p className="mt-1.5 text-muted">The start you allowed before failed:</p>
          <CodeBlock className="mt-1 break-words whitespace-pre-wrap">{request.carry_failed}</CodeBlock>
        </>
      )}
    </>
  )
}

/** The title the server gives a permission request whose tool call has none (internal/acphost/conn.go). */
const untitled = 'Permission requested'

/**
 * What the toast says after an always answer: only what the reads after it verified. `sessionOn` is undefined when the
 * session's record could not be read, and `verified.setting` when the launch defaults could not.
 */
function alwaysReceipt(always: Always, verified: AlwaysRead, sessionOn: boolean | undefined): { on: boolean; text: string } {
  const session = sessionOn === undefined
    ? " Check the session's Details to see whether Always allow is on in it."
    : sessionOn ? (always === 'session' ? ' Always allow is on in this session.' : '') : ' This session still asks; its Details say why.'
  if (always === 'session') return { on: sessionOn === true, text: `Answered.${session}` }
  const setting = verified.setting === 'allow'
    ? ' Your Always allow setting is on for the sessions you launch.'
    : ' Check Settings > Launch to see whether your Always allow setting is on.'
  return { on: verified.setting === 'allow' && sessionOn === true, text: `Answered.${setting}${sessionOn === true ? '' : session}` }
}

/**
 * An agent's request to use a tool: its own allow and reject, then Cloudfield's Always allow choices when the session
 * can take them, worded as on the session's own card. Review opens that card, with the tool call's whole preview.
 */
function ToolDecision({ item, allow, deny, onReview, onError, onAnswered, held, later }: Omit<AnswerProps, 'onError'> & {
  allow: { id: string; label: string }
  deny: { id: string; label: string }
  onReview: () => void
  onError: (error?: string) => void
  onAnswered: () => void
}) {
  const request = item.request!
  const run = useStore((s) => s.runs[item.run_id])
  const viewer = useStore((s) => s.info?.member.id)
  const supported = useAutoAllowSupported()
  const offer = run && alwaysOffer(request, run, viewer, supported)
  const [busy, setBusy] = useState<string | null>(null)
  // After a failed always answer the request may be answered already: nothing is sent until a list read that started after it succeeds.
  const [locked, setLocked] = useState(false)
  const late = usePastDeadline(busy !== null)
  // A painted snapshot may be minutes old: the request could be answered already.
  const stale = useStale()
  const unlock = async () => {
    setBusy('read')
    setLocked(!(await freshAttention()))
    setBusy(null)
  }
  const answer = async (optionID: string, always?: Always) => {
    if (busy !== null || locked || stale) return
    setBusy(always ? `always:${always}` : optionID)
    onError(undefined)
    try {
      const result = await api.runInputRespond(item.run_id, request.id, optionID, undefined, always)
      if (!always) {
        settle(result)
        onAnswered()
        return
      }
      onAnswered()
      void refreshAttention()
      // When another answer won, `always` changed nothing.
      if (result.status === 'already_answered') {
        toast.info('Already answered: an earlier answer won, so Always allow was not turned on')
        return
      }
      const verified = await readAfterAlways(item.run_id, always)
      const said = alwaysReceipt(always, verified, verified.run ? !!useStore.getState().runs[item.run_id]?.auto_allow : undefined)
      if (said.on) toast.success(said.text)
      else toast.info(said.text)
    } catch (err) {
      onError(message(err))
      if (always) {
        setLocked(true)
        const [, fresh] = await Promise.all([readAfterAlways(item.run_id, always, err), freshAttention()])
        setLocked(!fresh)
      }
    } finally {
      setBusy(null)
    }
  }
  const label = (key: string, text: string) => (busy === key && !stale ? (late ? stillWaiting : 'Sending…') : text)
  const waits = busy !== null || locked
  return (
    <>
      <AnswerRows
        label={`Answers to ${item.title}`}
        keys={held}
        answers={[allow, deny].map((option) => ({ key: option.id, label: label(option.id, option.label), disabled: waits, onPick: () => void answer(option.id) }))}
      />
      {locked && busy === null && (
        <p className="text-ui-sm text-muted">
          The answer may have gone through, and the list could not be read again.{' '}
          <Button size="sm" variant="link" onClick={() => void unlock()}>Read again</Button>
        </p>
      )}
      {offer && (
        <AlwaysAllowChoices
          offer={offer}
          stacked
          className="rounded-panel p-3 ring-1 ring-seam ring-inset"
          label={(scope, text) => label(`always:${scope}`, text)}
          disabled={waits || stale}
          onAnswer={(scope) => void answer(offer.optionID, scope)}
        />
      )}
      <div className="flex min-w-0 items-center gap-3">
        <Button size="sm" variant="link" onClick={onReview}>Review in session</Button>
        {later}
      </div>
    </>
  )
}

function Decision({ item, onError, held, later }: AnswerProps) {
  const [answered, setAnswered] = useState(false)
  const { allow, deny } = decisionOptions(item)!
  const request = item.request!
  const navigate = useStore((s) => s.navigate)
  // The server's own dashboard has no signed-in device, which starting a carried session's held start needs.
  const noDevice = useStore((s) => s.capabilities?.gateway === 'server')
  const whyID = useId()
  // The permission's preview is in the session view, whatever tab the session last showed.
  const review = () => {
    const route = runRoute(item.run_id, 'session')
    navigate(route.name, { ...route.params, request: request.id }, { remember: false })
  }
  const decide = async (approve: boolean) => {
    onError(undefined)
    try {
      settle(await api.runInputRespond(item.run_id, request.id, approve ? allow.id : deny.id))
      setAnswered(true)
    } catch (err) {
      onError(message(err))
    }
  }
  if (answered) return <Outcome>Answered</Outcome>
  const rows = { label: `Answers to ${item.title}`, keys: held }
  // A carried session's request names in its title all its answer acts on: the server's own labels answer it here.
  if (request.carry) {
    const start = request.carry_kind === 'unconfined_start'
    const blocked = start && noDevice
    const answers: DecisionAnswers = {
      approve: [allow.label, `${allow.label}…`], deny: [deny.label, `${deny.label}…`],
      approveBlockedBy: blocked ? whyID : undefined,
    }
    return (
      <>
        <DecisionButtons decide={decide} answers={answers} rows={rows} />
        {blocked && <p id={whyID} className="text-ui-sm text-muted">Starting it needs the Cloudfield app or CLI on a signed-in device.</p>}
        {later && <div className="flex">{later}</div>}
      </>
    )
  }
  // Yes is offered only where the card shows the whole action: never allow a call the person cannot see.
  if (toolRequest(request) === allow.id && pageAnswerableKinds.has(request.tool_kind ?? '') && shownDetail(item) && request.title !== untitled) {
    return <ToolDecision item={item} allow={allow} deny={deny} onReview={review} onError={onError} onAnswered={() => setAnswered(true)} held={held} later={later} />
  }
  return (
    <>
      {/* The card carries only a sudo command in full; a plan or other change of mode is reviewed where its preview is. */}
      {request.id.startsWith('sudo-')
        ? <DecisionButtons decide={decide} rows={rows} />
        : (
          <AnswerRows
            label={rows.label}
            keys={held}
            answers={[
              { key: 'review', label: 'Review', note: 'Opens it in the session, beside its preview.', onPick: review },
              { key: 'deny', label: 'Deny', onPick: () => void decide(false) },
            ]}
          />
        )}
      {later && <div className="flex">{later}</div>}
    </>
  )
}

function Question({ item, onError, held, later }: AnswerProps) {
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [busy, setBusy] = useState<string | null>(null)
  const [answered, setAnswered] = useState(false)
  const late = usePastDeadline(busy !== null)
  const request = item.request!
  const answer = async (optionID: string) => {
    setBusy(optionID)
    onError(undefined)
    try {
      settle(await api.runInputRespond(item.run_id, request.id, optionID, optionID === 'accept' ? values : undefined))
      setAnswered(true)
    } catch (err) {
      onError(message(err))
    } finally {
      setBusy(null)
    }
  }
  if (answered) return <Outcome>Answered</Outcome>
  return (
    <>
      {request.schema !== undefined && <FormFields schema={request.schema} values={values} onChange={setValues} />}
      <AnswerRows
        label={`Answers to ${item.title}`}
        keys={held}
        answers={(request.options ?? []).map((option) => ({
          key: option.id,
          label: busy === option.id ? (late ? stillWaiting : 'Sending…') : option.label,
          disabled: busy !== null || (option.id === 'accept' && missingRequired(request.schema, values)),
          onPick: () => void answer(option.id),
        }))}
      />
      {later && <div className="flex">{later}</div>}
    </>
  )
}

// The field stays above the soft keyboard: iOS reports it only as --keyboard-inset, and the list pads for it.
function keepInView(element: HTMLElement | null) {
  requestAnimationFrame(() => element?.scrollIntoView({ block: 'nearest' }))
}

/**
 * A reply in words, its field always open. `refused`: the row's need turned to one a message does not answer; a typed
 * draft stays in sight, unsendable, and the card offers Open instead.
 */
function Reply({ item, onError, later, refused = false, onOpen, extra, note }: AnswerProps & { refused?: boolean; onOpen?: () => void; extra?: React.ReactNode; note?: React.ReactNode }) {
  const [body, setBody] = useState('')
  const [sent, setSent] = useState<{ text: string; key: string } | null>(null)
  const [sending, setSending] = useState(false)
  const late = usePastDeadline(sending)
  const form = useRef<HTMLFormElement>(null)
  useEffect(() => {
    const viewport = window.visualViewport
    if (!viewport) return
    const follow = () => {
      if (form.current?.contains(document.activeElement)) keepInView(form.current)
    }
    viewport.addEventListener('resize', follow)
    return () => viewport.removeEventListener('resize', follow)
  }, [])
  const send = async () => {
    const text = body.trim()
    if (!text || sending || refused) return
    // A retry of the same text reuses its key, so the server sends it once.
    const key = sent?.text === text ? sent.key : crypto.randomUUID()
    setSent({ text, key })
    setSending(true)
    onError(undefined)
    try {
      const { outcome, label } = settleMessage(item.message
        ? await api.runRoomPost({ workspace_id: item.workspace_id, run_id: item.run_id, kind: 'reply', body: text, correlation_id: item.message.id, idempotency_key: key })
        : await api.runInject(item.run_id, text, key))
      // On the card, not a toast: the keyboard stays up over a toast while the field keeps focus.
      if (outcome !== 'taken') onError(label)
      if (outcome !== 'uncertain') setSent(null)
      if (outcome === 'taken') setBody((current) => (current.trim() === text ? '' : current))
    } catch (err) {
      onError(`Send failed: ${message(err)}`)
    } finally {
      setSending(false)
    }
  }
  const actions = (refused || later) && (
    <RequestActions extras={note}>
      {extra}
      {refused && <RequestAction label="Open" onClick={onOpen} />}
      {later}
    </RequestActions>
  )
  if (refused && !body) return actions
  return (
    <form
      ref={form}
      className="flex flex-col gap-2"
      onSubmit={(event) => {
        event.preventDefault()
        void send()
      }}
    >
      <div className="flex min-w-0 items-end gap-2">
        <Textarea
          rows={1}
          aria-label={`Reply to ${item.title}`}
          placeholder="Reply to the agent…"
          value={body}
          className="flex-1"
          onFocus={() => keepInView(form.current)}
          onChange={(event) => setBody(event.target.value)}
          onKeyDown={(event) => {
            if (!event.nativeEvent.isComposing && (event.metaKey || event.ctrlKey) && event.key === 'Enter') {
              event.preventDefault()
              void send()
            }
          }}
        />
        <RequestAction type="submit" label={sending ? (late ? stillWaiting : 'Sending…') : 'Send'} variant="secondary" className="h-10 coarse:h-11" disabled={refused || sending || !body.trim()} />
      </div>
      {refused && <p role="status" className="text-ui-sm text-muted">{noLongerAnswers}</p>}
      {actions}
    </form>
  )
}

function inline(item: AttentionItem, replies: boolean) {
  if (item.kind === 'permission') return decisionOptions(item) ? Decision : undefined
  if (item.kind === 'question') return item.request?.options?.length && !item.request.url ? Question : undefined
  if (item.kind === 'room-question') return item.message ? Reply : undefined
  if (item.kind === 'needs-input') return replies ? Reply : undefined
  return undefined
}

/** One request's answer and its refusal, keyed by the request: a late failure of one never shows on, or clears, the next. */
function InlineAnswer({ children }: { children: (onError: (error?: string) => void) => React.ReactNode }) {
  const [error, setError] = useState<string>()
  return (
    <>
      {children(setError)}
      {error && <p role="alert" className="text-ui-sm break-words text-state-failed">{error}</p>}
    </>
  )
}

/**
 * A stalled row's action follows its item, as its words do: its `stalled`, else the rule its reason names
 * by what to do. An item read before the session was known to be held where a message does not help
 * offers no reply either. The mode comes from the session; the server never holds a Background session
 * for owed-wake (failure-handling.md#stalled).
 */
function stalledAction(rule: string, run: RunRecord | undefined): PrimaryAction {
  if (run?.mode === 'headless' || !replyAnswers(rule) || (run && replyRefused(run))) return openAction
  return run || rule === 'owed-wake' ? { kind: 'reply', label: 'Reply' } : openAction
}

/** Resume where the session's header offers it, on Terminal, where the start shows; otherwise the row's own action. */
function ConversationAction({ run, label, onOpen }: { run: RunRecord; label: string; onOpen: () => void }) {
  const navigate = useStore((s) => s.navigate)
  const start = useAgentAction(run)
  if (start?.label !== 'Resume') return <RequestAction label={label} onClick={onOpen} />
  return (
    <RequestAction
      label="Resume"
      disabled={start.disabled}
      onClick={() => {
        const route = runRoute(run.id, 'terminal')
        navigate(route.name, route.params, { remember: false })
        start.act()
      }}
    />
  )
}

/** Resume where the session's rows offer it, in place of a plain Open: the card's title opens the session. */
function OpenOrResume({ run, label, onOpen }: { run: RunRecord; label: string; onOpen: () => void }) {
  const resumes = useCanResume(run)
  const resume = useRowResume(run)
  const opens = !resumes || label !== openAction.label
  return (
    <>
      {resumes && <RequestAction label={resume.label} disabled={resume.busy} onClick={resume.act} />}
      {opens && <RequestAction label={label} onClick={onOpen} />}
    </>
  )
}

/** The composer's Interrupt for a turn that messages wait behind, for whoever may steer the session while no other member controls it. */
function InterruptTurn({ run, held, note, onError }: { run: RunRecord; held: boolean; note: string; onError: (error?: string) => void }) {
  const maySteer = useMaySteer(run)
  const [state, setState] = useState<'idle' | 'busy' | 'done'>('idle')
  if (!maySteer) return null
  const interrupt = async () => {
    setState('busy')
    onError(undefined)
    try {
      await api.runInterrupt(run.id)
      setState('done')
    } catch (err) {
      onError(`Interrupt failed: ${message(err)}`)
      setState('idle')
    }
  }
  return <RequestAction label={state === 'busy' ? 'Interrupting…' : 'Interrupt'} variant="danger" aria-describedby={note} disabled={held || state !== 'idle'} onClick={() => void interrupt()} />
}

/** A kept checkout's Discard, which asks first in the same dialog as the session's own Discard. */
function DiscardKept({ run, title }: { run: RunRecord; title?: string }) {
  const may = useMayDiscard(run)
  return may ? <RequestAction label="Discard…" aria-label={title && `Discard… ${title}`} onClick={() => useStore.getState().openPaletteDialog('discard', run.id)} /> : null
}

type Kept = NonNullable<AttentionItem['kept']>[number]

/** One session's kept checkouts, with the Resume and Discard that act on that session once its record loads. */
function KeptRow({ runID, title, own = false, checkouts }: { runID: string; title: string; own?: boolean; checkouts: Pick<Kept, 'branch' | 'reason' | 'repository' | 'bytes'>[] }) {
  const run = useStore((s) => s.runs[runID])
  const navigate = useStore((s) => s.navigate)
  return (
    <InsetListItem aria-label={own ? undefined : title} className="flex-col items-stretch gap-2.5 @min-[34rem]:flex-row @min-[34rem]:items-start">
      <div className="flex min-w-0 flex-1 flex-col gap-1.5">
        {!own && (
          <Button variant="quiet" onClick={() => navigate('run', { runId: runID })} className="max-w-full self-start coarse:min-h-11 text-left font-medium whitespace-normal text-text">
            <span className="line-clamp-2 wrap-anywhere">{title}</span>
          </Button>
        )}
        {checkouts.map(({ branch, reason, repository, bytes }, index) => (
          <KeptReason key={index} reason={reason}>
            <p className="text-ui-sm wrap-anywhere text-muted"><Code>{branch}</Code>{repository && ` in ${repository}`} ({checkoutSize(bytes)})</p>
          </KeptReason>
        ))}
      </div>
      {run && (
        <div className="flex shrink-0 gap-2 coarse:gap-3 max-md:[&>*]:flex-1">
          <ResumeIfAllowed run={run} title={title} />
          <DiscardKept run={run} title={title} />
        </div>
      )}
    </InsetListItem>
  )
}

const keptSection = 'md:@min-[21rem]:pl-14.5'
const keptShown = 5

/** The checkouts kept for an ended session's subsessions, one row a subsession, after its own. */
function KeptGroup({ kept, own, runID, title }: { kept: Kept[]; own: Pick<Kept, 'branch' | 'reason' | 'bytes'>[]; runID: string; title: string }) {
  const [all, setAll] = useState(false)
  const subsessions = new Map<string, Kept[]>()
  for (const entry of kept) subsessions.set(entry.run_id, [...(subsessions.get(entry.run_id) ?? []), entry])
  return (
    <>
      {own.length > 0 && (
        <RequestSection label="This session" className={keptSection}>
          <InsetList><KeptRow runID={runID} title={title} own checkouts={own} /></InsetList>
        </RequestSection>
      )}
      <RequestSection label="Subsessions" count={subsessions.size} className={keptSection}>
        <InsetList>
          {Array.from(subsessions).slice(0, all ? undefined : keptShown).map(([id, checkouts]) => <KeptRow key={id} runID={id} title={checkouts[0]!.title} checkouts={checkouts} />)}
        </InsetList>
        {subsessions.size > keptShown && (
          <Button variant="quiet" size="sm" className="self-start" aria-expanded={all} onClick={() => setAll(!all)}>
            {all ? 'Show less' : `Show ${subsessions.size - keptShown} more`}
          </Button>
        )}
      </RequestSection>
    </>
  )
}

/** The list's key for an item: a carried request is its own, every other request is its session's. */
export const attentionKey = (item: AttentionItem) => (item.request?.carry ? item.request.id : item.run_id)

/** `focus` is the route that links to the card: each navigation to it, the same request again included, brings it into view and focus. */
export function AttentionCard({ item, focus }: { item: AttentionItem; focus?: object }) {
  const ref = useRef<HTMLLIElement>(null)
  useEffect(() => {
    if (!focus) return
    ref.current?.scrollIntoView?.({ block: 'center' })
    ref.current?.focus({ preventScroll: true })
  }, [focus])
  const navigate = useStore((s) => s.navigate)
  const run = useStore((s) => s.runs[item.run_id])
  const openAction = useOpen(item, run)
  const queued = useQueued(attentionKey(item))
  const ask = item.request?.id ?? item.message?.id ?? item.kind
  const condition = needsYouConditions.find((c) => c.id === item.kind)
  const rule = item.kind === 'needs-input' ? item.stalled ?? stallInReason(item.reason) : undefined
  // An item that names no stall is newer than the session's last status for its own words: they choose, as before stalls.
  const action = rule ? stalledAction(rule, run) : item.kind === 'needs-input' ? run && plainNeedsInputAction(run) : run && condition?.action(run)
  // A stalled row that offers Open neither says to reply nor sends one.
  const refused = rule !== undefined && action?.kind === 'open'
  const reason = refused ? item.reason.replace(/ · reply to continue$/, '') : item.reason
  const viewer = useStore((s) => s.info?.member.id)
  // run.input.respond refuses while another member holds control: the request is theirs.
  // A sudo request is answered by the owner or an admin, and a carry request by the member it is for, whoever holds control.
  const anyController = item.request?.id.startsWith('sudo-') === true || item.request?.carry === true
  const holder = !anyController && run?.controller_member_id && run.controller_member_id !== viewer ? run.controller_member_id : undefined
  const holderName = useStore((s) => (holder ? memberName(s, holder) : undefined))
  const answers = item.kind === 'permission' || item.kind === 'question'
  // run.interrupt refuses while another member holds control, as run.input.respond does. It stops the turn running
  // now, so it is offered only while the loaded session itself still shows the stall.
  const interrupts = refused && rule === 'message-behind-turn' && run?.state === 'needs-you' && stallOf(run) === rule
  const Inline = holder && answers ? undefined : refused ? undefined : inline(item, action?.kind === 'reply')
  const opens = action && action.kind === 'open' ? action.label : 'Open'
  const detail = shownDetail(item, reason)
  const checkouts = item.kind === 'checkout-kept' ? run?.publish_refusals?.filter((r) => r.outcome === 'checkout-kept').map((r) => ({ ...r, bytes: measured(r) })) : undefined
  // A deleted parent's item is named by one of the subsessions it lists.
  const listsItself = item.kept?.some((entry) => entry.run_id === item.run_id)
  const own = item.kept && !listsItself ? (checkouts ?? []).filter((r) => r.kept).map((r) => ({ branch: r.branch, reason: r.error || r.note, bytes: measured(r) })) : []
  const noteID = useId()
  // A carried session's start request is its owner's to answer, not an agent's permission: it is labelled as one, and
  // says in full why it waits and since when.
  const start = item.request?.carry_kind === 'unconfined_start'
  const badge = badgeOf(item, rule !== undefined, action?.kind === 'reply')
  return (
    <li ref={ref} tabIndex={-1} className="rounded-card outline-none focus-visible:ring-2 focus-visible:ring-accent" {...queued.item}>
      <RequestCard
        aria-label={item.title}
        tone={badge.tone}
        className={listedRequest(queued.held)}
        avatar={<IconTile aria-hidden className="size-8"><AgentGlyph agent={item.harness} colored className="size-4" /></IconTile>}
        title={(
          <Button variant="quiet" onClick={() => navigate('run', { runId: item.run_id })} className="text-left font-medium whitespace-normal text-text">
            <span className="line-clamp-2">{item.title}</span>
          </Button>
        )}
        lineage={item.kept ? undefined : leadLine(run)}
        source={item.since && (start ? <span>Waiting <RelativeTime at={item.since} compact /></span> : <RelativeTime at={item.since} />)}
        badge={<StateBadge tone={badge.tone} mark={badge.mark}>{badge.word}</StateBadge>}
        description={item.kept ? (
          <>
            {!run && <p>{reason}</p>}
            <p>Resume opens that session in a new sandbox. Discard deletes all its kept checkouts and any work saved only there.</p>
          </>
        ) : start ? (
          item.request?.carry_question ? <StartParts request={item.request} /> : detail && <p className="break-words text-text">{detail}</p>
        ) : (
          <>
            {item.kind === 'checkout-kept' ? (
              <KeptCheckouts checkouts={checkouts?.length ? checkouts : [{ branch: '', error: reason.replace(/^Checkout kept for branch [^:]+: /, ''), note: '' }]} />
            ) : (
              <span>
                {/* A browser breaks lines after hyphens: a git command a reason names stays on one line, so it reads and copies whole. */}
                {reason.split(/(git [a-z-]+(?: -[^\s,]+)+)/).map((part, i) => (i % 2 ? <span key={i} className="whitespace-nowrap">{part}</span> : part))}
              </span>
            )}
            {detail && (item.kind === 'permission'
              ? <Clamped className="mt-2 max-h-[5lh]"><CodeBlock className="whitespace-pre-wrap">{detail}</CodeBlock></Clamped>
              : <Clamped className="mt-1.5 max-h-[8lh]"><p className="text-ui break-words text-text">{detail}</p></Clamped>)}
          </>
        )}
        footer={(
          <RequestFooter className={listedFooter}>
            {holder && answers && <Held>{holderName} controls this session, so the request is theirs to answer.</Held>}
            {refused ? <InlineAnswer key={item.kind}>{(onError) => (
              <Reply
                item={item}
                onError={onError}
                held={queued.held}
                later={queued.later}
                refused
                onOpen={openAction}
                extra={interrupts && run && <InterruptTurn run={run} held={Boolean(holder)} note={noteID} onError={onError} />}
                note={interrupts && (
                  <div id={noteID} className="min-w-0 flex-1 text-ui-sm text-muted max-md:basis-full">
                    <p>Interrupting the turn also stops the subagents it started.</p>
                    {holder && <p>{holderName} controls this session, so its turn is theirs to interrupt.</p>}
                  </div>
                )}
              />
            )}</InlineAnswer>
              : Inline ? <InlineAnswer key={ask}>{(onError) => <Inline item={item} onError={onError} held={queued.held} later={queued.later} />}</InlineAnswer> : (
              <RequestActions>
                {run && item.kind === 'conversation'
                  ? <ConversationAction run={run} label={action?.label ?? 'Open'} onOpen={openAction} />
                  : run && !item.kept ? <OpenOrResume run={run} label={opens} onOpen={openAction} />
                    : <RequestAction label={opens} onClick={openAction} />}
                {run && item.kind === 'checkout-kept' && !item.kept && <DiscardKept run={run} />}
                {queued.later}
              </RequestActions>
            )}
          </RequestFooter>
        )}
      >
        {item.kept && <KeptGroup kept={item.kept} own={own} runID={item.run_id} title={item.title} />}
      </RequestCard>
    </li>
  )
}
