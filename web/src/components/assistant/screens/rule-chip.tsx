import { type ReactNode, useEffect, useState } from 'react'
import { Undo2 } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { api, ApiError, codeNotFound } from '@/lib/api'
import { message } from '@/lib/format'
import type { MemberRule, RuleRequest } from '@/lib/member-rule-types'
import type { SessionScreen } from '@/lib/session-types'

const readFrom: Record<string, string> = { own: 'your sessions', team: 'a teammate', outside: 'outside your team' }

/** Why a parked request waits, as the server said it. */
function parkedLine(screen: SessionScreen): string {
  switch (screen.rule?.parked_by) {
    case 'temporary': return 'Not saved yet: this is a temporary conversation.'
    case 'memory_off': return 'Not saved yet: memory is off.'
  }
  if (screen.rule?.level === 'server' || screen.rule?.level === 'person') return 'Not saved yet: tap Save rule to keep it.'
  return `Not saved yet: this conversation has read text from ${readFrom[screen.rule?.level ?? ''] ?? readFrom.outside}.`
}

type Local = { kind: 'saved'; rule: MemberRule } | { kind: 'undone' } | { kind: 'dismissed' } | null

/** The server's sentence, with its `code` spans (path globs) set as code. */
export function RuleSentence({ text }: { text: string }) {
  return <>{text.split('`').map((part, i) => (i % 2 ? <code key={i} className="font-code">{part}</code> : part))}</>
}

/** The rule chip: a rule the person asked for in the conversation, saved, waiting for their Save rule, or refused. */
export function RuleChip({ screen }: { screen: SessionScreen }) {
  const requestID = screen.request_id ?? ''
  const [local, setLocal] = useState<Local>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  // The server no longer holds the request: saying the rule again is the way forward.
  const [gone, setGone] = useState(false)
  // A waiting chip names its request only; its words are read from the server.
  const waiting = screen.state === 'parked'
  const [request, setRequest] = useState<RuleRequest | null>(null)
  const [readError, setReadError] = useState('')
  useEffect(() => {
    if (!waiting || !requestID) return
    let live = true
    api.assistantMemoryRuleRequest(requestID).then(
      (r) => { if (live) setRequest(r) },
      (err: unknown) => { if (live) setReadError(message(err)) },
    )
    return () => { live = false }
  }, [waiting, requestID])
  const act = (call: () => Promise<Local>) => {
    setBusy(true)
    setError('')
    call().then(setLocal, (err: unknown) => {
      setError(message(err))
      if (err instanceof ApiError && err.code === codeNotFound) setGone(true)
    }).finally(() => setBusy(false))
  }
  const alert = (text: string) => <p role="alert" className="rounded-control bg-state-failed-soft px-2 py-1 font-code text-ui-sm break-words whitespace-pre-wrap text-text">{text}</p>
  const failure = error && alert(error)

  if (local?.kind === 'dismissed' || screen.state === 'closed' || screen.state === 'dismissed') return null
  if (local?.kind === 'undone' || screen.state === 'withdrawn') {
    return <Chip state="undone"><p className="text-muted">Rule removed. Nothing else changed.</p></Chip>
  }
  if (screen.state === 'refused') {
    return <Chip state="refused"><p className="break-words">{screen.refusal}</p></Chip>
  }
  const words = local?.kind === 'saved' ? local.rule.words : screen.rule?.words ?? ''
  const quote = words && <q className="break-words">{words}</q>

  if (waiting && !local) {
    if (request && request.state !== 'parked') return null
    const enforcement = request?.enforcement
    const sentence = enforcement === 'enforced' ? request?.sentence : undefined
    return (
      <Chip state="parked">
        <p className="font-medium">{parkedLine(screen)}</p>
        {request?.words ? <q className="break-words">{request.words}</q> : !readError && <Skeleton className="h-4 w-48" />}
        {readError && alert(readError)}
        {(enforcement === 'enforced' || enforcement === 'judged') && (
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <Badge tone={enforcement === 'enforced' ? 'done' : 'neutral'}>{enforcement === 'enforced' ? 'Enforced' : 'Judged'}</Badge>
            {enforcement === 'judged' && <span className="text-ui-sm text-muted">I apply this myself and can miss it</span>}
          </span>
        )}
        {sentence && <p className="text-ui-sm break-words text-muted"><RuleSentence text={sentence} /></p>}
        {failure}
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={busy || gone || !request?.payload_hash} onClick={() => act(async () => ({
            kind: 'saved',
            rule: (await api.assistantMemoryRuleAdd({ request_id: requestID, payload_hash: request?.payload_hash ?? '' })).rule,
          }))}>
            Save rule
          </Button>
          <Button variant="ghost" size="sm" disabled={busy} onClick={() => act(async () => {
            // A request the server no longer holds has nothing left to clear.
            if (!gone) await api.assistantMemoryRuleDismiss(requestID)
            return { kind: 'dismissed' }
          })}>
            Dismiss
          </Button>
        </div>
      </Chip>
    )
  }

  const rule = local?.kind === 'saved'
    ? { id: local.rule.id, enforcement: local.rule.enforcement, sentence: local.rule.sentence }
    : { id: screen.rule_id ?? '', enforcement: screen.rule?.enforcement, sentence: screen.rule?.sentence }
  const enforced = rule.enforcement === 'enforced'
  // A judged chip's sentence is the nearest enforced rule's.
  const nearest = enforced ? undefined : screen.rule?.sentence
  return (
    <Chip state="saved">
      <p className="font-medium">{enforced ? 'Rule saved / Enforced' : 'Rule saved / I apply this myself and can miss it'}</p>
      {quote}
      {enforced && rule.sentence && <p className="text-ui-sm break-words text-muted"><RuleSentence text={rule.sentence} /></p>}
      {nearest && <p className="text-ui-sm break-words text-text">Enforce instead: <RuleSentence text={nearest} /></p>}
      {failure}
      <div className="flex flex-wrap items-center gap-2">
        {nearest && (
          <Button size="sm" disabled={busy} onClick={() => act(async () => {
            const { rule: current } = await api.assistantMemoryRule({ id: rule.id })
            return { kind: 'saved', rule: (await api.assistantMemoryRuleEdit({ id: rule.id, expected_changed_at: current.changed_at, nearest_of: requestID })).rule }
          })}>
            Enforce this
          </Button>
        )}
        <Button variant="secondary" size="sm" disabled={busy} onClick={() => act(async () => {
          await api.assistantMemoryRuleUndo(rule.id)
          return { kind: 'undone' }
        })}>
          <Undo2 aria-hidden />
          Undo
        </Button>
      </div>
    </Chip>
  )
}

function Chip({ state, children }: { state: string; children: ReactNode }) {
  return (
    <div data-slot="rule-chip" data-state={state} className="flex min-w-0 flex-col gap-1.5 rounded-card bg-canvas px-3 py-2.5 text-ui shadow-card forced-colors:outline-1 forced-colors:outline-solid">
      {children}
    </div>
  )
}
