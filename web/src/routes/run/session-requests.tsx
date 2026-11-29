import { useRef, useState } from 'react'
import type * as React from 'react'
import { Wrench } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { IconTile } from '@/components/ui/icon-tile'
import { RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter, RequestPills } from '@/components/ui/request-choice'
import { RequestSection } from '@/components/ui/request-section'
import { toolIcon } from '@/components/ui/timeline'
import { toast } from 'sonner'
import { api, type Always } from '@/lib/api'
import { useHeightGlide } from '@/lib/flip'
import { message } from '@/lib/format'
import { useKeybindings } from '@/lib/keybindings'
import { useStale } from '@/store/hooks'
import type { Motion } from '@/lib/motion'
import type { SessionItem, SessionRequest, SessionToolCall } from '@/lib/session-types'
import { cn } from '@/lib/utils'
import { useRunAgent } from '@/routes/run/agent-context'
import { useImplicitControl, type AgentTerminal } from '@/routes/run/agent-terminal'
import { FormFields, missingRequired } from '@/routes/run/session-form'
import { answerWord, type Choice, choicePlan, type Headline, plainHeadline, requestHeadline } from '@/routes/run/request-options'
import { alwaysOffer, stillAsked, type AlwaysOffer } from '@/routes/run/auto-allow'
import { MemberAlwaysNote, SessionAlwaysNote, useAutoAllowSupported } from '@/routes/run/auto-allow-status'
import { LinkSection, PermissionSections, requestDescription, useWholeItem } from '@/routes/run/request-preview'
import { useStore } from '@/store'
import type { RunRecord } from '@/store/runs'
import type { AcpSession } from '@/store/sessions'
import { sessionLease } from '@/store/session-stream'
import { refreshLaunchDefaults } from '@/store/launch-defaults'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import { agentLabel } from '@/store/subagents'

export function AnsweredText({ request, command }: { request: SessionRequest; command?: string }) {
  return (
    <>
      <span className="font-medium">{answerWord(request)}</span>
      {' · '}
      {command ? <>run <Code>{command}</Code></> : request.title}
    </>
  )
}

/**
 * The tool call a request asks about. A subagent's calls live in the agents
 * index rather than the main turns, so `owner` names the subagent then.
 */
function findToolItem(session: AcpSession | undefined, id: string | undefined): { item: SessionItem; owner?: string } | undefined {
  if (!session || !id) return undefined
  for (let t = session.turns.length - 1; t >= 0; t--) {
    const items = session.turns[t]!.items
    for (let i = items.length - 1; i >= 0; i--) {
      if (items[i]!.tool_call?.id === id) return { item: items[i]! }
    }
  }
  for (const [owner, agent] of Object.entries(session.agents.agents)) {
    for (let i = agent.items.length - 1; i >= 0; i--) {
      if (agent.items[i]!.tool_call?.id === id) return { item: agent.items[i]!, owner }
    }
  }
  return undefined
}

function useToolItem(sessionID: string, id: string | undefined): { item?: SessionItem; subagent?: string } {
  const item = useStore((s) => findToolItem(s.acpSessions[sessionID], id)?.item)
  const subagent = useStore((s) => {
    const session = s.acpSessions[sessionID]
    const owner = findToolItem(session, id)?.owner
    return owner && session ? agentLabel(session.agents.agents[owner]!) : undefined
  })
  return { item, subagent }
}

export function requestAnnouncement(session: AcpSession | undefined, request: SessionRequest, who: string): string {
  const found = findToolItem(session, request.tool_call_id)
  const owner = found?.owner && session?.agents.agents[found.owner]
  return `${plainHeadline(requestHeadline(request, found?.item.tool_call, owner ? agentLabel(owner) : who))} ${request.title}`
}

function HeadlineText({ headline }: { headline: Headline }) {
  return <>{headline.who} <span className="font-normal text-muted">{headline.verb}</span> {headline.rest}</>
}

function Source({ call }: { call: SessionToolCall }) {
  const Icon = toolIcon[call.tool_kind ?? ''] ?? Wrench
  return <><Icon aria-hidden /><span className="min-w-0 truncate">{call.tool_name}</span></>
}

interface Answering {
  /** The option being sent, with `:session` or `:member` for an answer that also turns Always allow on. */
  busy: string | null
  error?: string
  answer: (optionID: string, values?: Record<string, unknown>, always?: Always) => void
}

const busyKey = (optionID: string, always?: Always) => (always ? `${optionID}:${always}` : optionID)

function Choices({ request, call, who, answering, canAnswer, incomplete, values, focused, aside, always }: {
  request: SessionRequest
  call: SessionToolCall | undefined
  who: string
  answering: Answering
  canAnswer: boolean
  incomplete: boolean
  values: Record<string, unknown>
  focused: boolean
  aside?: React.ReactNode
  always?: AlwaysOffer
}) {
  const [lasting, setLasting] = useState<'once' | 'always'>('once')
  const late = usePastDeadline(answering.busy !== null)
  const plan = choicePlan(request, call)
  const choices = plan.kind === 'pills' ? [plan.once, plan.always, plan.deny, ...plan.extras].filter((c) => c !== undefined) : plan.choices
  const stale = useStale()
  const blocked = (choice: Choice) => stale || !canAnswer || answering.busy !== null || (incomplete && choice.option.id === 'accept')
  const pick = (choice: Choice | undefined) => {
    if (!choice || blocked(choice)) return
    answering.answer(choice.option.id, choice.option.id === 'accept' && request.kind === 'question' ? values : undefined)
  }
  const byDigit = (digit: number) => () => pick(choices.find((c) => c.digit === digit))
  useKeybindings('request', focused ? {
    'request-option-1': byDigit(1),
    'request-option-2': byDigit(2),
    'request-option-3': byDigit(3),
    'request-option-4': byDigit(4),
  } : {})
  const sending = late ? stillWaiting : 'Sending…'
  // Beside Cloudfield's own Always allow, the agent's allow_always is named for the narrower rule it is.
  const name = (choice: Choice) => (always && plan.kind === 'buttons' && choice.option.kind === 'allow_always' ? `${choice.option.name} (agent's rule)` : choice.option.name)
  const label = (choice: Choice) => (answering.busy === choice.option.id ? sending : name(choice))
  const alwaysBlocked = stale || !canAnswer || answering.busy !== null
  const alwaysAction = (scope: Always, text: string) => (
    <RequestAction
      label={answering.busy === busyKey(always!.optionID, scope) ? sending : text}
      disabled={alwaysBlocked}
      onClick={() => { if (!alwaysBlocked) answering.answer(always!.optionID, undefined, scope) }}
    />
  )
  const action = (choice: Choice, variant: 'primary' | 'secondary' | 'danger' | 'quiet', key = choice.option.id) => (
    <RequestAction key={key} label={label(choice)} digit={choice.digit} variant={variant} disabled={blocked(choice)} onClick={() => pick(choice)} />
  )
  const allow = plan.kind === 'pills' ? (lasting === 'once' ? plan.once : plan.always) : undefined
  return (
    <>
    <RequestFooter>
      {plan.kind === 'pills' && (
        <>
          <RequestPills
            value={lasting}
            onValueChange={(value) => setLasting(value as 'once' | 'always')}
            disabled={!canAnswer || answering.busy !== null}
            items={[{ value: 'once', label: 'Just once' }, { value: 'always', label: "Agent's own rule" }]}
          />
          {(lasting === 'always' || always) && <p className="text-ui-xs text-muted">Agent&apos;s own rule: {who} saves a rule for requests like this one and stops asking for them.</p>}
        </>
      )}
      <RequestActions
        extras={(aside || (plan.kind === 'pills' && plan.extras.length > 0)) && (
          <>
            {plan.kind === 'pills' && plan.extras.map((choice) => action(choice, 'quiet'))}
            {aside}
          </>
        )}
        className={cn(plan.kind === 'buttons' && plan.choices.length > 2 && 'max-md:coarse:flex-col max-md:coarse:items-stretch')}
      >
        {plan.kind === 'pills' ? (
          <>
            {plan.deny && action(plan.deny, 'secondary')}
            {allow && action(allow, call?.tool_kind === 'delete' ? 'danger' : 'primary', 'allow')}
          </>
        ) : plan.choices.map((choice) => action(choice, choice.primary ? (call?.tool_kind === 'delete' ? 'danger' : 'primary') : 'secondary'))}
      </RequestActions>
      {answering.error && <p role="alert" className="text-ui-sm text-state-failed">{answering.error}</p>}
    </RequestFooter>
    {/* Below the sticky answers, never in them: on a phone the answers must not grow over the command or diff being approved. */}
    {always && (
      <div className="flex min-w-0 flex-col gap-3 border-t border-seam bg-chrome px-4 pt-3 pb-3.5">
        <div role="group" aria-label="Always allow" className="grid min-w-0 gap-3 @min-[36rem]:grid-cols-2">
          <div className="flex min-w-0 flex-col items-stretch gap-1.5 @min-[36rem]:items-start">
            {alwaysAction('session', 'Always allow in this session')}
            <SessionAlwaysNote />
          </div>
          {always.member && (
            <div className="flex min-w-0 flex-col items-stretch gap-1.5 @min-[36rem]:items-start">
              {alwaysAction('member', 'Always allow in all my sessions')}
              <MemberAlwaysNote />
            </div>
          )}
        </div>
        <p className="text-ui-xs text-muted">{stillAsked}</p>
      </div>
    )}
    </>
  )
}

const previewGlide: Motion = { duration: '--duration-glide', easing: '--ease-glide' }

export function AcpRequestCard({ sessionID, request, who, harness, answering, canAnswer, aside, meta, id, className, always }: {
  sessionID: string
  request: SessionRequest
  who: string
  harness: string
  answering: Answering
  canAnswer: boolean
  aside?: React.ReactNode
  meta?: React.ReactNode
  id?: string
  className?: string
  /** Cloudfield's Always allow choices for the request; only a session's own card offers them. */
  always?: AlwaysOffer
}) {
  const { item, subagent } = useToolItem(sessionID, request.tool_call_id)
  const call = item?.tool_call
  const whole = useWholeItem(sessionID, request.kind === 'permission' ? item : undefined)
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [focused, setFocused] = useState(false)
  const card = useRef<HTMLDivElement>(null)
  useHeightGlide(card, `${call ? 'call' : 'none'}:${whole.loading ? 'loading' : 'ready'}`, previewGlide)
  const headline = requestHeadline(request, call, subagent ?? who)
  return (
    <RequestCard
      ref={card}
      id={id}
      className={className}
      onFocus={() => setFocused(true)}
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setFocused(false)
      }}
      aria-label={`${plainHeadline(headline)} ${request.title}`}
      avatar={<IconTile aria-hidden><AgentGlyph agent={harness} className="size-4" /></IconTile>}
      title={<HeadlineText headline={headline} />}
      source={call?.tool_name ? <Source call={call} /> : undefined}
      meta={meta}
      description={requestDescription(request, call)}
      footer={(
        <Choices
          request={request}
          call={call}
          who={subagent ?? who}
          answering={answering}
          canAnswer={canAnswer}
          incomplete={request.kind === 'question' && missingRequired(request.schema, values)}
          values={values}
          focused={focused}
          aside={aside}
          always={always}
        />
      )}
    >
      {request.kind === 'permission' && <PermissionSections call={call} whole={whole} />}
      {request.kind === 'question' && <RequestSection><FormFields schema={request.schema} values={values} onChange={setValues} /></RequestSection>}
      {request.kind === 'link' && request.url && <LinkSection url={request.url} />}
    </RequestCard>
  )
}

function useRunAnswer(runID: string, request: SessionRequest): Answering {
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string>()
  const answer = async (optionID: string, values?: Record<string, unknown>, always?: Always) => {
    const lease = sessionLease(useStore, runID)
    if (!lease || busy) return
    setBusy(busyKey(optionID, always))
    setError(undefined)
    try {
      await api.runInputAnswer(runID, request.id, optionID, lease, values, always)
    } catch (err) {
      setError(message(err))
      if (always) {
        // The answer may have reached the agent, and taken this card away, before the choice failed; and a lost reply
        // does not say whether it was saved. Say so, and read what the server holds.
        toast.error(`Always allow may not be on, check the session's Details: ${message(err)}`)
        await api.runGet(runID).then(useStore.getState().upsertRun, () => {})
        if (always === 'member') await refreshLaunchDefaults()
      }
      return
    } finally {
      setBusy(null)
    }
    if (!always) return
    // The session's record carries auto_allow; read it now rather than wait for the timeline note.
    await api.runGet(runID).then(useStore.getState().upsertRun, () => {})
    if (always === 'member') await refreshLaunchDefaults()
  }
  return { busy, error, answer: (optionID, values, always) => void answer(optionID, values, always) }
}

export function SessionRequestCard({ run, request, agent, meta, id, className }: {
  run: RunRecord
  request: SessionRequest
  agent: AgentTerminal
  meta?: React.ReactNode
  id?: string
  className?: string
}) {
  const answering = useRunAnswer(run.id, request)
  const control = useImplicitControl(run, agent)
  const who = useRunAgent()?.agentName ?? 'The agent'
  const supported = useAutoAllowSupported()
  const viewer = useStore((s) => s.info?.member.id)
  return (
    <AcpRequestCard
      id={id}
      className={className}
      sessionID={run.id}
      request={request}
      who={who}
      harness={run.harness}
      canAnswer={control.canAct}
      answering={{ ...answering, answer: (optionID, values, always) => control.withControl(() => answering.answer(optionID, values, always)) }}
      always={alwaysOffer(request, run, viewer, supported)}
      meta={meta}
      aside={!control.canAct && agent.steerable && !agent.controlUnavailable && (
        <Button size="sm" variant="link" onClick={agent.session.takeControl}>Take control to answer</Button>
      )}
    />
  )
}
