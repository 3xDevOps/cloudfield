import { useEffect, useId, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { toast } from 'sonner'
import { DecisionButtons, type DecisionAnswers } from '@/components/decision-buttons'
import { SysboxNudge } from '@/components/sysbox-nudge'
import { deliveryLabel } from '@/components/palette/inject-dialog'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CodeBlock } from '@/components/ui/code'
import { EmptyState } from '@/components/ui/empty-state'
import { IconTile } from '@/components/ui/icon-tile'
import { ListRow } from '@/components/ui/list-row'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped, RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { useMarkAllComplete } from '@/components/mark-all-complete'
import { SectionLabel } from '@/components/ui/section-label'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusDot, type Tone } from '@/components/ui/status-dot'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { KeptCheckouts, useMayDiscard } from '@/components/unpublished-branches'
import { Textarea } from '@/components/ui/textarea'
import { ViewHeader } from '@/components/view-header'
import { type Always, api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { message } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import { redirectRoute } from '@/lib/url-state'
import { useCanResume } from '@/lib/resume'
import { memberName } from '@/lib/member-name'
import { needsYouConditions, openAction, outcomeHeld, plainNeedsInputAction, replyAnswers, replyRefused, stallInReason, stallOf, type PrimaryAction } from '@/lib/needs-you'
import { groupOf, presentRun } from '@/lib/status'
import type { AttentionItem, RoomPostResult, RunInputRespondResult } from '@/lib/types'
import { cn } from '@/lib/utils'
import { noLongerAnswers, ResumeButton, targetRoute, useRowResume } from '@/routes/board/card-action'
import { runRoute } from '@/routes/run/views'
import { ProposalsReadError } from '@/routes/members/sign-ins'
import { LeadLine } from '@/routes/needs-you/lead-line'
import { asking, finished, freshAttention, refreshAttention, useAccountNeeds, useAttention, useAttentionFeed, useAttentionSupported, useEdgeNeed, useLastLooked, useMarkLooked, wentAhead } from '@/routes/needs-you/attention'
import { pinnedActions } from '@/components/focus/decision'
import { decisionGroupOf, decisionGroups, isDecision, type DecisionGroup } from '@/components/focus/decisions'
import { DecisionGroupCard, OpenDecision, useAnsweredGroups, useSentNote } from '@/components/focus/group'
import { AnswerRefusals, answeredHere, AskCard } from '@/routes/needs-you/ask-card'
import { AssistantCardRow } from '@/routes/needs-you/assistant-card-row'
import { History } from '@/routes/needs-you/history'
import { MergeProposalCard } from '@/routes/board/merge-card'
import { registerRoute } from '@/routes/registry'
import { EdgeNoticeCard } from '@/routes/settings/remote-access-notice'
import { useAgentAction, useMaySteer } from '@/routes/run/agent-callout'
import { alwaysOffer, pageAnswerableKinds, toolRequest } from '@/routes/run/auto-allow'
import { AlwaysAllowChoices, type AlwaysRead, readAfterAlways, useAutoAllowSupported } from '@/routes/run/auto-allow-status'
import { choicePlan } from '@/routes/run/request-options'
import { FormFields, missingRequired } from '@/routes/run/session-form'
import { useStore } from '@/store'
import { loadEdge } from '@/store/edge'
import { useCapability, useIsSuperAdmin, useStale } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import { stateContextOf } from '@/store/selectors'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import { useHeldRuns } from '@/store/run-history'

const tones: Partial<Record<AttentionItem['kind'], Tone>> = { failed: 'failed', conversation: 'disconnected', disconnected: 'disconnected', ready: 'review', ended: 'interrupted' }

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

/** Shown once the server took an answer, until the list drops the request; a second tap could only be refused. */
function Answered() {
  return <p role="status" className="text-ui-sm text-muted">Answered</p>
}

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
 * An agent's request to use a tool: No and Yes, then Cloudfield's Always allow choices when the session can take them,
 * worded as on the session's own card. Review opens that card, with the tool call's whole preview.
 */
function ToolDecision({ item, allow, deny, onReview, onError, onAnswered }: {
  item: AttentionItem
  allow: string
  deny: string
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
  const held = busy !== null || locked
  return (
    <>
      <RequestActions extras={<Button size="sm" variant="link" onClick={onReview}>Review in session</Button>}>
        <RequestAction label={label(deny, 'No')} disabled={held} onClick={() => void answer(deny)} />
        <RequestAction label={label(allow, 'Yes')} variant="primary" disabled={held} onClick={() => void answer(allow)} />
      </RequestActions>
      {locked && busy === null && (
        <p className="text-ui-sm text-muted">
          The answer may have gone through, and the list could not be read again.{' '}
          <Button size="sm" variant="link" className="h-auto p-0" onClick={() => void unlock()}>Read again</Button>
        </p>
      )}
      {offer && (
        <AlwaysAllowChoices
          offer={offer}
          stacked
          className="-mx-4 border-t border-seam px-4 pt-3"
          label={(scope, text) => label(`always:${scope}`, text)}
          disabled={held || stale}
          onAnswer={(scope) => void answer(offer.optionID, scope)}
        />
      )}
    </>
  )
}

function Decision({ item, onError }: { item: AttentionItem; onError: (error?: string) => void }) {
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
  if (answered) return <Answered />
  // A carried session's request names in its title all its answer acts on: the server's own labels answer it here.
  if (request.carry) {
    const start = request.carry_kind === 'unconfined_start'
    const blocked = start && noDevice
    const answers: DecisionAnswers = {
      approve: [allow.label, `${allow.label}…`], deny: [deny.label, `${deny.label}…`], denyVariant: 'secondary',
      approveVariant: blocked ? 'secondary' : start ? 'primary' : undefined, approveBlockedBy: blocked ? whyID : undefined,
    }
    return (
      <div className="grid gap-2 coarse:gap-3 md:grid-cols-2">
        <DecisionButtons decide={decide} answers={answers} />
        {blocked && <p id={whyID} className="text-ui-sm text-muted md:col-start-2">Starting it needs the Cloudfield app or CLI on a signed-in device.</p>}
      </div>
    )
  }
  // Yes is offered only where the card shows the whole action: never allow a call the person cannot see.
  if (toolRequest(request) === allow.id && pageAnswerableKinds.has(request.tool_kind ?? '') && shownDetail(item) && request.title !== untitled) return <ToolDecision item={item} allow={allow.id} deny={deny.id} onReview={review} onError={onError} onAnswered={() => setAnswered(true)} />
  // The card carries only a sudo command in full; a plan or other change of mode is reviewed where its preview is.
  if (!request.id.startsWith('sudo-')) {
    return (
      <div className="grid grid-cols-2 gap-2">
        <RequestAction label="Deny" onClick={() => void decide(false)} />
        <RequestAction label="Review" variant="primary" onClick={review} />
      </div>
    )
  }
  return <div className="grid grid-cols-2 gap-2"><DecisionButtons decide={decide} /></div>
}

function Question({ item, onError }: { item: AttentionItem; onError: (error?: string) => void }) {
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [busy, setBusy] = useState<string | null>(null)
  const [answered, setAnswered] = useState(false)
  const late = usePastDeadline(busy !== null)
  const request = item.request!
  // Only a permission with a tool call is drawn as pills.
  const plan = choicePlan({
    id: request.id,
    kind: 'question',
    title: request.title ?? '',
    options: request.options?.map((o) => ({ id: o.id, name: o.label, kind: o.kind })),
    schema: request.schema,
    status: 'pending',
  }, undefined) as Extract<ReturnType<typeof choicePlan>, { kind: 'buttons' }>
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
  if (answered) return <Answered />
  return (
    <>
      {request.schema !== undefined && <FormFields schema={request.schema} values={values} onChange={setValues} />}
      <RequestActions>
        {plan.choices.map(({ option, primary }) => (
          <RequestAction
            key={option.id}
            label={busy === option.id ? (late ? stillWaiting : 'Sending…') : option.name}
            variant={primary ? 'primary' : 'secondary'}
            disabled={busy !== null || (option.id === 'accept' && missingRequired(request.schema, values))}
            onClick={() => void answer(option.id)}
          />
        ))}
      </RequestActions>
    </>
  )
}

// The field stays above the soft keyboard: iOS reports it only as --keyboard-inset, and the list pads for it.
function keepInView(element: HTMLElement | null) {
  requestAnimationFrame(() => element?.scrollIntoView({ block: 'nearest' }))
}

/** `refused`: the row's need turned to one a message does not answer; a typed draft stays in sight, unsendable. */
function Reply({ item, onError, refused = false, onOpen, extra, note }: { item: AttentionItem; onError: (error?: string) => void; refused?: boolean; onOpen?: () => void; extra?: React.ReactNode; note?: React.ReactNode }) {
  const [open, setOpen] = useState(false)
  const [body, setBody] = useState('')
  const [sent, setSent] = useState<{ text: string; key: string } | null>(null)
  const [sending, setSending] = useState(false)
  const late = usePastDeadline(sending)
  const form = useRef<HTMLFormElement>(null)
  useEffect(() => {
    const viewport = window.visualViewport
    if (!open || !viewport) return
    const follow = () => {
      if (form.current?.contains(document.activeElement)) keepInView(form.current)
    }
    viewport.addEventListener('resize', follow)
    return () => viewport.removeEventListener('resize', follow)
  }, [open])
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
  if (!open) {
    return (
      <RequestActions extras={refused && note}>
        {refused && extra}
        {refused ? <RequestAction label="Open" onClick={onOpen} /> : <RequestAction label="Reply…" onClick={() => setOpen(true)} />}
      </RequestActions>
    )
  }
  return (
    <form
      ref={form}
      className="flex flex-col gap-2"
      onSubmit={(event) => {
        event.preventDefault()
        void send()
      }}
    >
      <Textarea
        autoFocus
        rows={2}
        aria-label={`Reply to ${item.title}`}
        placeholder="Reply to the agent…"
        value={body}
        onFocus={() => keepInView(form.current)}
        onChange={(event) => setBody(event.target.value)}
        onKeyDown={(event) => {
          if (!event.nativeEvent.isComposing && (event.metaKey || event.ctrlKey) && event.key === 'Enter') {
            event.preventDefault()
            void send()
          }
        }}
      />
      {refused && <p role="status" className="text-ui-sm text-muted">{noLongerAnswers}</p>}
      <div className="grid grid-cols-2 gap-2">
        <RequestAction type="button" label="Cancel" disabled={sending} onClick={() => setOpen(false)} />
        <RequestAction type="submit" label={sending ? (late ? stillWaiting : 'Sending…') : 'Send'} variant="primary" disabled={refused || sending || !body.trim()} />
      </div>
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
function DiscardKept({ run }: { run: RunRecord }) {
  const may = useMayDiscard(run)
  return may ? <RequestAction label="Discard…" onClick={() => useStore.getState().openPaletteDialog('discard', run.id)} /> : null
}

/** `focus` is the route that links to the card: each navigation to it, the same request again included, brings it into view and focus. */
function AttentionCard({ item, focus }: { item: AttentionItem; focus?: object }) {
  const ref = useRef<HTMLLIElement>(null)
  useEffect(() => {
    if (!focus) return
    ref.current?.scrollIntoView?.({ block: 'center' })
    ref.current?.focus({ preventScroll: true })
  }, [focus])
  const navigate = useStore((s) => s.navigate)
  const run = useStore((s) => s.runs[item.run_id])
  const openAction = useOpen(item, run)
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
  const checkouts = item.kind === 'checkout-kept' ? run?.publish_refusals?.filter((r) => r.outcome === 'checkout-kept') : undefined
  const noteID = useId()
  // A carried session's start request is its owner's to answer, not an agent's permission: it is labelled as one, and
  // says in full why it waits and since when.
  const start = item.request?.carry_kind === 'unconfined_start'
  return (
    <li ref={ref} tabIndex={-1} className="rounded-panel outline-none focus-visible:ring-2 focus-visible:ring-accent">
      <RequestCard
        aria-label={item.title}
        tone={tones[item.kind] ?? 'needs-you'}
        avatar={<IconTile aria-hidden><AgentGlyph agent={item.harness} className="size-4" /></IconTile>}
        title={(
          <Button variant="quiet" onClick={() => navigate('run', { runId: item.run_id })} className="text-left font-medium whitespace-normal text-text">
            <span className="line-clamp-2">{item.title}</span>
          </Button>
        )}
        meta={!start && item.since && <RelativeTime at={item.since} compact />}
        description={start ? (
          <>
            <LeadLine run={run} />
            <span className="text-text">Start request</span>
            {item.since && <span className="text-muted"> · Waiting <RelativeTime at={item.since} compact /></span>}
            {item.request?.carry_question ? <StartParts request={item.request} /> : detail && <p className="mt-1.5 break-words text-text">{detail}</p>}
          </>
        ) : (
          <>
            <LeadLine run={run} />
            {item.kind === 'checkout-kept' ? (
              <KeptCheckouts checkouts={checkouts?.length ? checkouts : [{ branch: '', error: reason.replace(/^Checkout kept for branch [^:]+: /, ''), note: '' }]} />
            ) : (
              <span className="text-text">
                {/* A browser breaks lines after hyphens: a git command a reason names stays on one line, so it reads and copies whole. */}
                {reason.split(/(git [a-z-]+(?: -[^\s,]+)+)/).map((part, i) => (i % 2 ? <span key={i} className="whitespace-nowrap">{part}</span> : part))}
              </span>
            )}
            {detail && (
              <Clamped className="mt-1.5 max-h-[5lh]"><CodeBlock className="whitespace-pre-wrap">{detail}</CodeBlock></Clamped>
            )}
          </>
        )}
        footer={(
          <RequestFooter className="static">
            {holder && answers && <p className="text-ui-sm text-muted">{holderName} controls this session, so the request is theirs to answer.</p>}
            {refused ? <InlineAnswer key={item.kind}>{(onError) => (
              <Reply
                item={item}
                onError={onError}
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
              : Inline ? <InlineAnswer key={ask}>{(onError) => <Inline item={item} onError={onError} />}</InlineAnswer> : (
              <RequestActions>
                {run && item.kind === 'conversation'
                  ? <ConversationAction run={run} label={action?.label ?? 'Open'} onOpen={openAction} />
                  : run ? <OpenOrResume run={run} label={opens} onOpen={openAction} />
                    : <RequestAction label={opens} onClick={openAction} />}
                {run && item.kind === 'checkout-kept' && <DiscardKept run={run} />}
              </RequestActions>
            )}
          </RequestFooter>
        )}
      />
    </li>
  )
}

function FinishedRow({ item, action }: { item: AttentionItem; action?: React.ReactNode }) {
  const navigate = useStore((s) => s.navigate)
  return (
    <li>
      <ListRow
        leading={<StatusDot tone="review" />}
        trailing={item.since && <RelativeTime at={item.since} compact className="text-ui-sm text-muted" />}
        action={action}
        onClick={() => navigate('run', { runId: item.run_id })}
      >
        {item.title}
      </ListRow>
    </li>
  )
}

function HeldFinishedRow({ item, run }: { item: AttentionItem; run: RunRecord }) {
  return <FinishedRow item={item} action={useCanResume(run) && <ResumeButton run={run} />} />
}

/** A finished session the store holds shows Resume where its other rows do. */
function FinishedItem({ item }: { item: AttentionItem }) {
  const run = useStore((s) => s.runs[item.run_id])
  return run ? <HeldFinishedRow item={item} run={run} /> : <FinishedRow item={item} />
}

/** While the page shows a saved snapshot, the sessions it says need you; answering waits for the server. */
function SavedNeeds() {
  const runs = useStore(useShallow((s) => {
    const ctx = stateContextOf(s, Date.now())
    return Object.values(s.runs).filter((run) => groupOf(presentRun(run, ctx)) === 'needs-you')
  }))
  const navigate = useStore((s) => s.navigate)
  if (runs.length === 0) return null
  return (
    <section aria-label="Saved: needs you" className="mb-3">
      <p className="mb-2 text-ui-sm text-muted">Saved before the connection dropped. Reconnect to answer.</p>
      <ul>
        {runs.map((run) => (
          <li key={run.id}>
            <ListRow
              leading={<StatusDot tone="needs-you" />}
              onClick={() => {
                const route = runRoute(run.id)
                navigate(route.name, route.params)
              }}
            >
              {run.title || run.task}
            </ListRow>
          </li>
        ))}
      </ul>
    </section>
  )
}

/** A question that went ahead on its default, with what an answer sent from Focus did to it. */
function WentAhead(props: React.ComponentProps<typeof AskCard>) {
  const sent = useSentNote(props.item.question!.id)
  return <AskCard {...props} sent={sent} />
}

function DecisionCard({ group }: { group: DecisionGroup }) {
  const navigate = useStore((s) => s.navigate)
  const run = useStore((s) => s.runs[group.item.run_id])
  return <DecisionGroupCard group={group} onOpen={(question) => navigate('needs-you', { question })} description={run && outcomeHeld(run) && <LeadLine run={run} />} />
}

/** A phone's shell keeps the list in step; a wider window reached by link does it here. */
function Feed() {
  useAttentionFeed()
  return null
}

function NeedsYou() {
  const mobile = useIsMobile()
  const supported = useAttentionSupported()
  const hydrated = useStore((s) => s.hydrated)
  useEffect(() => {
    if (!supported) {
      if (hydrated) redirectRoute(useStore, { name: 'board', params: {} })
      return
    }
    void refreshAttention()
    void loadEdge(useStore, api).catch(() => undefined)
  }, [supported, hydrated])
  const items = useAttention((s) => s.items)
  const error = useAttention((s) => s.error)
  const asks = items ? asking(items) : []
  const done = items ? finished(items) : []
  // The group lists each reported success awaiting review, not those put off for later.
  const markAll = useMarkAllComplete({ readyOnly: true })
  const member = useStore((s) => s.info?.member.id)
  const looked = useLastLooked(member)
  const defaulted = useAttention((s) => s.defaulted)
  const went = wentAhead(defaulted, looked)
  const focus = useStore((s) => (s.route.name === 'needs-you' ? s.route.params.question : undefined))
  // A start request's push links to it here, where it is answered.
  const linked = useStore((s) => (s.route.name === 'needs-you' && s.route.params.request ? s.route : undefined))
  const { merges } = useAccountNeeds()
  const edge = useEdgeNeed()
  const edgeError = useStore((s) => s.edgeError)
  const superAdmin = useIsSuperAdmin()
  const mergeError = useStore((s) => s.mergeProposalsError)
  const stale = useStore((s) => s.staleSince !== null)
  // While saved data shows, the banner's own error already says the server is unreachable.
  const bannerError = useStore((s) => s.staleSince !== null && s.hydrationError !== null)
  const loading = useDelayed(items === null && !error && !stale)
  const history = useCapability().hasMethod('question.history')
  // A link to a question opens it where it waits.
  const tab = useStore((s) => (s.route.name === 'needs-you' && s.route.params.tab === 'history' && !s.route.params.question ? 'history' : 'waiting'))
  const identity = useStore((s) => s.identityKey)
  const navigate = useStore((s) => s.navigate)
  const decisions = decisionGroups(asks)
  // A decision that took its default is answered again in Focus, where its pictures are reviewed first.
  const opened = decisionGroupOf(decisions, focus) ?? decisionGroupOf(decisionGroups(went.filter((item) => item.question?.answers === true)), focus)
  // Read only while the list shows: Past questions or a decision open in Focus hides what went ahead since the last look.
  useMarkLooked(opened || tab !== 'waiting' ? undefined : member, looked)
  const listed = [...asks, ...went].flatMap((item) => (item.question ? [item.question.id] : []))
  // A load leaves out finished subsessions, whose questions still list here with their lead named.
  useHeldRuns([...asks, ...went].flatMap((item) => (item.question ? [item.run_id] : [])))
  const link = focus && !opened ? (items === null ? (error ? 'failed' : 'loading') : !listed.includes(focus) && !answeredHere.has(focus) ? 'closed' : undefined) : undefined
  const answeredGroups = useAnsweredGroups(decisions)
  const readError = link === 'failed' ? (
    <Callout
      tone="failed"
      role="alert"
      title="Could not load this decision"
      className="mb-3"
      actions={<Button size="sm" variant="secondary" onClick={() => void refreshAttention()}>Retry</Button>}
    >
      {error}
    </Callout>
  ) : error && !bannerError && (
    <Callout
      tone="failed"
      role="alert"
      title="Could not read what needs you"
      className="mb-3"
      actions={<Button size="sm" variant="secondary" onClick={() => void refreshAttention()}>Retry</Button>}
    >
      {error}
    </Callout>
  )
  // The list stays mounted under an open decision, so what was typed on its cards survives a look at one.
  const list = (
    <>
      {opened && (
        <div data-pinned-actions className={cn('min-h-0 flex-1 overflow-y-auto px-3 pt-3 pb-[calc(1.5rem+var(--keyboard-inset,0px))] @3xl:px-5 [&_[data-actions]]:bg-canvas [&_[data-actions]]:shadow-[0_-2rem_1.5rem_-0.5rem_var(--color-canvas)]', pinnedActions, '[&_[data-actions]]:-bottom-6 [&_[data-actions]]:pb-9')}>
          {readError}
          <OpenDecision group={opened} questionID={focus!} onBack={() => navigate('needs-you', {})} onOpen={(question) => navigate('needs-you', { question })} />
        </div>
      )}
    <div hidden={opened !== undefined} className="min-h-0 flex-1 overflow-y-auto px-3 pt-3 pb-[calc(1.5rem+var(--keyboard-inset,0px))]">
      <div className="mb-3 empty:hidden"><SysboxNudge /></div>
      {stale && items === null && <SavedNeeds />}
      {readError}
      {link === 'loading' && <p role="status" className="mb-3 text-ui-sm text-muted">Loading decisions…</p>}
      {link === 'closed' && <Callout tone="neutral" role="status" className="mb-3">This decision is no longer waiting for an answer.</Callout>}
      {mergeError && <div className="mb-3"><ProposalsReadError /></div>}
      {superAdmin && edgeError && !stale && (
        <Callout
          tone="failed"
          role="alert"
          title={edge ? "Showing the last answer: reading the server's edge again failed" : "Could not read the server's edge"}
          className="mb-3"
          actions={<Button size="sm" variant="secondary" onClick={() => void loadEdge(useStore, api).catch(() => undefined)}>Retry</Button>}
        >
          {edgeError}
        </Callout>
      )}
      {edge && <div className="mb-3"><EdgeNoticeCard need={edge} /></div>}
      {merges.length > 0 && (
        <ul aria-label="Approvals" className="mb-3 flex flex-col gap-3">
          {merges.map((proposal) => <li key={proposal.id}><MergeProposalCard proposal={proposal} /></li>)}
        </ul>
      )}
      {loading && (
        <div aria-label="Loading" className="flex flex-col gap-3">
          <Skeleton className="h-32 rounded-panel" />
          <Skeleton className="h-32 rounded-panel" />
        </div>
      )}
      {items && !error && !mergeError && !stale && asks.length === 0 && answeredGroups.length === 0 && merges.length === 0 && !edge && !(superAdmin && edgeError) && (
        <EmptyState
          title="Nothing needs you"
          className="py-10"
          action={history && <Button variant="link" onClick={() => navigate('needs-you', { tab: 'history' })}>See past questions</Button>}
        >
          Requests from your sessions and sign-in merges show up here.
        </EmptyState>
      )}
      <AnswerRefusals listed={listed} />
      {answeredGroups.length > 0 && (
        <ul aria-label="Answered decisions" className="mb-3 flex flex-col gap-3">
          {answeredGroups.map((group) => <DecisionCard key={group.key} group={group} />)}
        </ul>
      )}
      {asks.length > 0 && (
        <ul aria-label="Needs you" className="flex flex-col gap-3">
          {asks.map((item) => {
            const group = decisionGroupOf(decisions, item.question?.id)
            if (group) return group.item === item ? <DecisionCard key={group.key} group={group} /> : null
            return item.question ? <AskCard key={item.question.id} item={item} focused={item.question.id === focus} />
              : item.kind === 'assistant_card' && item.card ? <AssistantCardRow key={item.card.id} item={item} card={item.card} />
                : <AttentionCard key={item.request?.carry ? item.request.id : item.run_id} item={item} focus={item.request?.carry === true && item.request.id === linked?.params.request ? linked : undefined} />
          })}
        </ul>
      )}
      {went.length > 0 && (
        <section aria-labelledby="needs-you-went-ahead" className="mt-6">
          <SectionLabel as="h2" id="needs-you-went-ahead" className="px-1 pb-1">
            Went ahead on their default · {went.length}
          </SectionLabel>
          <ul className="flex flex-col gap-3">
            {went.map((item) => (
              <WentAhead
                key={item.question!.id}
                item={item}
                wentAhead
                focused={item.question!.id === focus}
                onAnswerAgain={isDecision(item.question) ? () => navigate('needs-you', { question: item.question!.id }) : undefined}
              />
            ))}
          </ul>
        </section>
      )}
      {done.length > 0 && (
        <section aria-labelledby="needs-you-finished" className="mt-6">
          <div className="flex items-center gap-2 px-1 pb-1">
            <SectionLabel as="h2" id="needs-you-finished" className="min-w-0">
              Finished: review the result · {done.length}
            </SectionLabel>
            <div className="ml-auto flex">{markAll.button}</div>
          </div>
          <ul>{done.map((item) => <FinishedItem key={item.run_id} item={item} />)}</ul>
        </section>
      )}
      {markAll.dialog}
    </div>
    </>
  )
  return (
    <div className="flex h-full min-w-0 flex-col">
      {!mobile && <Feed />}
      <ViewHeader title="Needs you" />
      {history ? (
        <Tabs value={tab} onValueChange={(value) => navigate('needs-you', value === 'history' ? { tab: 'history' } : {})} className="flex min-h-0 flex-1 flex-col">
          <div className="shrink-0 border-b border-seam px-3">
            <TabsList aria-label="Needs you view">
              <TabsTrigger value="waiting">Waiting</TabsTrigger>
              <TabsTrigger value="history">Past questions</TabsTrigger>
            </TabsList>
          </div>
          {/* Mounted under Past questions too, so an answer typed on a card survives a look at them. */}
          <TabsContent value="waiting" forceMount className="flex min-h-0 flex-1 flex-col data-[state=inactive]:hidden">{list}</TabsContent>
          <TabsContent value="history" className="flex min-h-0 flex-1 flex-col"><History key={identity} /></TabsContent>
        </Tabs>
      ) : list}
    </div>
  )
}

registerRoute('needs-you', NeedsYou)
