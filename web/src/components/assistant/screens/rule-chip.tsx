import { type ReactNode, useState } from 'react'
import { Undo2 } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { api, ApiError, codeNotFound } from '@/lib/api'
import { message } from '@/lib/format'
import type { MemberRule } from '@/lib/member-rule-types'
import type { SessionScreen } from '@/lib/session-types'

const readFrom: Record<string, string> = { own: 'your sessions', team: 'a teammate', outside: 'outside your team' }

/** Why a parked request waits, as the server said it. */
function parkedLine(screen: SessionScreen): string {
  switch (screen.rule?.parked_by) {
    case 'temporary': return 'Not saved yet: this is a temporary conversation.'
    case 'memory_off': return 'Not saved yet: memory is off.'
  }
  return `Not saved yet: this conversation has read text from ${readFrom[screen.rule?.level ?? ''] ?? readFrom.outside}.`
}

/** Dismiss is the person's own and kept only in this page: the request stays parked on the server. */
const dismissed = new Set<string>()

type Local = { kind: 'saved'; rule: MemberRule } | { kind: 'undone' } | { kind: 'dismissed' } | null

/** The server's sentence, with its `code` spans (path globs) set as code. */
export function RuleSentence({ text }: { text: string }) {
  return <>{text.split('`').map((part, i) => (i % 2 ? <code key={i} className="font-code">{part}</code> : part))}</>
}

/** The rule chip: a rule the person asked for in the conversation, saved, waiting for their Save rule, or refused. */
export function RuleChip({ screen }: { screen: SessionScreen }) {
  const requestID = screen.request_id ?? ''
  const [local, setLocal] = useState<Local>(() => (dismissed.has(requestID) ? { kind: 'dismissed' } : null))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  // The server no longer holds the request: saying the rule again is the way forward.
  const [gone, setGone] = useState(false)
  const act = (call: () => Promise<Local>) => {
    setBusy(true)
    setError('')
    call().then(setLocal, (err: unknown) => {
      setError(message(err))
      if (err instanceof ApiError && err.code === codeNotFound) setGone(true)
    }).finally(() => setBusy(false))
  }
  const failure = error && <p role="alert" className="rounded-control bg-state-failed-soft px-2 py-1 font-code text-ui-sm break-words whitespace-pre-wrap text-text">{error}</p>

  if (local?.kind === 'dismissed' || screen.state === 'closed') return null
  if (local?.kind === 'undone' || screen.state === 'withdrawn') {
    return <Chip state="undone"><p className="text-muted">Rule removed. Nothing else changed.</p></Chip>
  }
  if (screen.state === 'refused') {
    return <Chip state="refused"><p className="break-words">{screen.refusal}</p></Chip>
  }
  const words = local?.kind === 'saved' ? local.rule.words : screen.rule?.words ?? ''
  const quote = words && <q className="break-words">{words}</q>

  if (screen.state === 'parked' && !local) {
    const enforcement = screen.rule?.enforcement
    const sentence = enforcement === 'enforced' ? screen.rule?.sentence : undefined
    return (
      <Chip state="parked">
        <p className="font-medium">{parkedLine(screen)}</p>
        {quote}
        {(enforcement === 'enforced' || enforcement === 'judged') && (
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <Badge tone={enforcement === 'enforced' ? 'done' : 'neutral'}>{enforcement === 'enforced' ? 'Enforced' : 'Judged'}</Badge>
            {enforcement === 'judged' && <span className="text-ui-sm text-muted">I apply this myself and can miss it</span>}
          </span>
        )}
        {sentence && <p className="text-ui-sm break-words text-muted"><RuleSentence text={sentence} /></p>}
        {failure}
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={busy || gone} onClick={() => act(async () => ({
            kind: 'saved',
            rule: (await api.assistantMemoryRuleAdd({ request_id: requestID, payload_hash: screen.rule?.payload_hash ?? '' })).rule,
          }))}>
            Save rule
          </Button>
          <Button variant="ghost" size="sm" disabled={busy} onClick={() => {
            dismissed.add(requestID)
            setLocal({ kind: 'dismissed' })
          }}>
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
      <p className="font-medium">{enforced ? 'Rule saved · Enforced' : 'Rule saved · I apply this myself and can miss it'}</p>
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
    <div data-slot="rule-chip" data-state={state} className="ml-6 flex min-w-0 flex-col gap-1.5 rounded-panel border border-seam bg-raised px-3 py-2.5 text-ui">
      {children}
    </div>
  )
}
