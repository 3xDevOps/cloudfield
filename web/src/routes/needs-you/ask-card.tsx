import { useEffect, useRef, useState } from 'react'
import { AssistantMark, AssistantPick, recommended } from '@/components/assistant/screens/recommend-line'
import { create } from 'zustand'
import { Lock } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped, listedRequest, RequestCard } from '@/components/ui/request-card'
import { AnswerRows, listedFooter, RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { StateBadge } from '@/components/ui/status-dot'
import { leadLine } from '@/routes/needs-you/lead-line'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { useSecondsUntil } from '@/lib/hooks'
import { clockTime, message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { AttentionItem, AttentionQuestion } from '@/lib/types'
import { cn } from '@/lib/utils'
import { refreshAttention } from '@/routes/needs-you/attention'
import { Held, Outcome, useQueued } from '@/routes/needs-you/queue'
import { runRoute } from '@/routes/run/views'
import { sameIdentity, useStore } from '@/store'
import { useStale } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'

export const optionLabel = (q: Pick<AttentionQuestion, 'options'>, id: string) => q.options?.find((option) => option.id === id)?.label ?? id

/**
 * The server's refusal of each question's last answer, by question id. Kept apart from the card: an answer whose
 * delivery may have reached the session leaves its question answered, so the card leaves the list and the page
 * shows the refusal on its own (AnswerRefusals).
 */
export const useAnswerRefusals = create<Record<string, Refusal>>(() => ({}))

/**
 * A refusal's words and the workspace it belongs to; for a decision, whether it changed, was answered elsewhere or its
 * pictures expired, whether a dismissal failed, and the place that sent it (`by`), which alone announces it.
 */
interface Refusal {
  title: string
  text: string
  workspace: string
  kind?: 'changed' | 'answered' | 'expired'
  decision?: boolean
  dismissal?: boolean
  by?: string
}

/** Questions answered or dismissed on this page this visit, so their leaving the list is not taken for closing elsewhere. */
export const answeredHere = new Set<string>()

/** Whether the person still reaches a workspace: a refusal or receipt from one they lost is never shown again. */
export const reaches = (workspaceID: string) => useStore.getState().workspaces[workspaceID] !== undefined

/** The workspace of each question shown or answered here, so all that is kept about it goes when its workspace does. */
const homes = new Map<string, string>()
export const noteHome = (questionID: string, workspaceID: string) => void homes.set(questionID, workspaceID)
const forgetters = new Set<(questions: Set<string>) => void>()
/** Runs `forget` with the questions of the workspaces the person no longer reaches. */
export const onWorkspaceLost = (forget: (questions: Set<string>) => void) => void forgetters.add(forget)

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) {
    useAnswerRefusals.setState({}, true)
    answeredHere.clear()
    homes.clear()
    return
  }
  if (state.workspaces === previous.workspaces) return
  const all = useAnswerRefusals.getState()
  const kept = Object.fromEntries(Object.entries(all).filter(([, refusal]) => state.workspaces[refusal.workspace] !== undefined))
  if (Object.keys(kept).length !== Object.keys(all).length) useAnswerRefusals.setState(kept, true)
  const lost = new Set([...homes].filter(([, workspaceID]) => state.workspaces[workspaceID] === undefined).map(([questionID]) => questionID))
  if (lost.size === 0) return
  for (const questionID of lost) {
    homes.delete(questionID)
    answeredHere.delete(questionID)
  }
  for (const forget of forgetters) forget(lost)
})

export const refused = (id: string, refusal?: Refusal) =>
  useAnswerRefusals.setState((all) => {
    const { [id]: _, ...rest } = all
    return refusal ? { ...rest, [id]: refusal } : rest
  }, true)

/** The refusals of answers whose question is no longer listed; with `decisions`, only those of decisions. */
export function useDepartedRefusals(listed: string[], decisions = false): [string, Refusal][] {
  const refusals = useAnswerRefusals()
  return Object.entries(refusals).filter(([id, refusal]) => !listed.includes(id) && (!decisions || refusal.decision === true))
}

/** The refusals of answers whose question is no longer listed, each until the person dismisses it. */
export function AnswerRefusals({ listed, decisions = false, surface = 'needs-you', onHistory = () => useStore.getState().navigate('needs-you', { tab: 'history' }) }: {
  listed: string[]
  /** Only decisions' refusals, as the Assistant shows. */
  decisions?: boolean
  /** The place showing them: only the one that sent an answer announces its refusal. */
  surface?: string
  onHistory?: () => void
}) {
  const gone = useDepartedRefusals(listed, decisions)
  if (gone.length === 0) return null
  return (
    <div className="mb-3 flex flex-col gap-3">
      {gone.map(([id, refusal]) => (
        <Callout
          key={id}
          tone="failed"
          role={refusal.by === undefined || refusal.by === surface ? 'alert' : undefined}
          title={`Your answer to ${refusal.title}`}
          actions={(
            <>
              {refusal.kind === 'answered' && (
                <Button size="sm" variant="secondary" onClick={onHistory}>View answer</Button>
              )}
              <Button size="sm" variant="secondary" onClick={() => refused(id)}>Dismiss</Button>
            </>
          )}
        >
          {refusal.text}
        </Callout>
      ))}
    </div>
  )
}

/** The task of a session that carries an answer to a question whose session ended with nothing to read it. */
export function followUpTask(item: AttentionItem, q: AttentionQuestion, answer: { option_id: string } | { text: string }): string {
  return [
    `Follow up on session ${quoted(item.title)} (${item.run_id}), which ended before its question was answered.`,
    '',
    `Its question, as the session wrote it: ${quoted(q.text)}`,
    '',
    `My answer: ${'option_id' in answer ? `option ${answer.option_id}, ${quoted(optionLabel(q, answer.option_id))}` : answer.text}`,
  ].join('\n')
}

/** Session-written text on one quoted line, as the server quotes a question in mail, so it cannot pass for more of the person's task. */
const quoted = (text: string) => JSON.stringify(text.replace(/\p{Cc}/gu, ' ').split(/\s+/).filter(Boolean).join(' '))

/** The countdown to a question's default, on the option it takes; past an hour it names the clock time instead. */
function DefaultTag({ deadline }: { deadline?: string }) {
  const left = useSecondsUntil(deadline)
  const words = !deadline || left === 0 ? 'Default' : left < 3600 ? `Default in ${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}` : `Default at ${clockTime(deadline)}`
  return <Badge tone="needs-you" title={deadline && new Date(deadline).toLocaleString()}>{words}</Badge>
}

/** How urgent the question is and who may answer, as tags beside its age. */
function Flags({ question: q }: { question: AttentionQuestion }) {
  const blocks = (q.source === 'needs-input' && !q.ended) || (q.urgency === 'blocking' && q.source !== 'needs-input')
  return (
    <>
      {blocks && <Badge><Lock aria-hidden />Blocks the session</Badge>}
      {q.urgency === 'fyi' && <Badge>No reply needed</Badge>}
      {q.in_person && <Badge>Only you can answer</Badge>}
    </>
  )
}

/** The option a question went ahead with: it takes no late answer, so it has no answer row. */
const tookDefault = (q: AttentionQuestion, id: string) => q.state === 'defaulted' && id === q.default

/**
 * What the person sees of a question besides its options: the Assistant's view when it picks none, what it went ahead
 * with, and what an ended session does with an answer. The pick, the Assistant's pick and the default are lines here
 * where no option row carries their tag: without `rows`, or on the option it went ahead with. An answered card passes
 * `rows` too, so it neither grows nor says the default is still coming.
 */
function Facts({ question: q, wentAhead, rows }: { question: AttentionQuestion; wentAhead: boolean; rows: boolean }) {
  const mine = recommended(q, q.recommends)
  const untagged = (id: string) => !rows || tookDefault(q, id)
  const lines = [
    q.pick && untagged(q.pick) && <span>Its pick: <span className="text-text">{optionLabel(q, q.pick)}</span>{q.reason && ` / ${q.reason}`}</span>,
    mine === 'none' && <><AssistantMark />Your Assistant recommends none of the options</>,
    mine && mine !== 'none' && untagged(mine.id) && <><AssistantMark /><span>Your Assistant recommends: <span className="text-text">{mine.label}</span></span></>,
    !rows && q.default && !wentAhead && (
      <span>
        Default: <span className="text-text">{optionLabel(q, q.default)}</span>
        {q.deadline && <>, taken at {clockTime(q.deadline)} (<RelativeTime at={q.deadline} />) if nobody answers</>}
      </span>
    ),
    q.default && wentAhead && <span>Went ahead with: <span className="text-text">{optionLabel(q, q.default)}</span></span>,
    q.ended && !wentAhead && (q.to_parent ? 'The session ended: your answer goes to its parent session.' : 'The session ended: nothing reads an answer now. Launch a follow-up session with your answer, or dismiss the question.'),
    q.ended && wentAhead && 'The session ended, so it takes no other answer now.',
  ].filter(Boolean)
  if (lines.length === 0) return null
  return (
    <ul className="mt-2 flex flex-col gap-1 text-ui-sm text-muted">
      {lines.map((line, index) => <li key={index} className="flex items-center gap-1.5">{line}</li>)}
    </ul>
  )
}

/**
 * The answers: one numbered row per option, the session's pick first and tagged with its reason, the Assistant's pick
 * and the default's countdown; a field for an answer in words; and Dismiss for a session that ended. With `followUp`,
 * nothing reads an answer, so each answer launches a follow-up session with it.
 */
function Answer({ item, question: q, followUp, dismiss, held, onDone, children }: {
  item: AttentionItem
  question: AttentionQuestion
  followUp: boolean
  dismiss: boolean
  held: boolean
  onDone: (state: string) => void
  /** The last row's other actions. */
  children: React.ReactNode
}) {
  const [busy, setBusy] = useState<string | null>(null)
  const [text, setText] = useState('')
  const late = usePastDeadline(busy !== null)
  const stale = useStale()
  const send = async (key: string, act: () => Promise<{ state: string }>) => {
    if (busy !== null) return
    setBusy(key)
    refused(q.id)
    const same = sameIdentity()
    try {
      const { state } = await act()
      if (!same() || !reaches(item.workspace_id)) return
      noteHome(q.id, item.workspace_id)
      answeredHere.add(q.id)
      onDone(state === 'answered_late' ? 'Sent: the session reads it after its default' : state === 'dismissed' ? 'Dismissed' : 'Answered')
      void refreshAttention()
    } catch (err) {
      if (same() && reaches(item.workspace_id)) refused(q.id, { title: item.title, text: message(err), workspace: item.workspace_id })
    } finally {
      setBusy(null)
    }
  }
  const choose = (key: string, answer: { option_id: string } | { text: string }) => {
    if (followUp) useStore.getState().openLaunchWithTask(followUpTask(item, q, answer), undefined, { question: q.id, workspace: item.workspace_id })
    else void send(key, () => api.questionAnswer(q.id, answer))
  }
  const sending = (key: string, text: string) => (busy === key ? (late ? stillWaiting : 'Sending…') : text)
  const options = (q.options ?? [])
    .filter((option) => !tookDefault(q, option.id))
    .sort((a, b) => Number(b.id === q.pick) - Number(a.id === q.pick))
  const verb = followUp ? 'Follow up' : 'Answer'
  const words = () => {
    const answer = text.trim()
    if (answer) choose('text', { text: answer })
  }
  return (
    <>
      {options.length > 0 && (
        <AnswerRows
          label={`${verb}s to ${item.title}`}
          keys={held}
          answers={options.map((option) => ({
            key: option.id,
            label: sending(`option:${option.id}`, option.label),
            name: `${verb}: ${option.label}`,
            note: option.id === q.pick ? q.reason : undefined,
            tags: (
              <>
                {option.id === q.pick && <Badge>Its pick</Badge>}
                {option.id === q.recommends && <AssistantPick />}
                {option.id === q.default && q.state !== 'defaulted' && <DefaultTag deadline={q.deadline} />}
              </>
            ),
            disabled: busy !== null || stale,
            onPick: () => choose(`option:${option.id}`, { option_id: option.id }),
          }))}
        />
      )}
      <form
        className="flex min-w-0 items-end gap-2"
        onSubmit={(event) => {
          event.preventDefault()
          words()
        }}
      >
        <Textarea
          rows={1}
          aria-label={`Answer to ${item.title}`}
          placeholder={followUp ? 'Or follow up in words…' : 'Or answer in words…'}
          value={text}
          className="flex-1"
          onChange={(event) => setText(event.target.value)}
          onKeyDown={(event) => {
            if (!event.nativeEvent.isComposing && (event.metaKey || event.ctrlKey) && event.key === 'Enter') {
              event.preventDefault()
              words()
            }
          }}
        />
        <RequestAction type="submit" label={sending('text', followUp ? 'Launch a follow-up' : 'Send')} className="h-10 coarse:h-11" disabled={busy !== null || !text.trim()} />
      </form>
      <RequestActions>
        {dismiss && <RequestAction label={sending('dismiss', 'Dismiss')} disabled={busy !== null} onClick={() => void send('dismiss', () => api.questionDismiss(q.id))} />}
        {children}
      </RequestActions>
    </>
  )
}

/**
 * A question a session asked the viewer, by question: its text, the session's pick and reason, its default and
 * deadline, and its answers. `wentAhead` is one that took its default: while the server would admit a late answer
 * (`answers`), Send a different answer sends one. `focused` is the question a link opened Needs you at.
 */
export function AskCard({ item, wentAhead = false, focused = false, onAnswerAgain, sent }: {
  item: AttentionItem
  wentAhead?: boolean
  focused?: boolean
  /** Replaces Send a different answer's inline answers, for a decision whose pictures need review first. */
  onAnswerAgain?: () => void
  /** What an answer sent from elsewhere on the page, such as Focus, did. */
  sent?: string
}) {
  const q = item.question!
  const navigate = useStore((s) => s.navigate)
  const run = useStore((s) => s.runs[item.run_id])
  const viewer = useStore((s) => s.info?.member.id)
  const holder = run?.controller_member_id && run.controller_member_id !== viewer ? run.controller_member_id : undefined
  const holderName = useStore((s) => (holder ? memberName(s, holder) : undefined))
  const [answered, setDone] = useState<string>()
  const done = answered ?? sent
  const refusal = useAnswerRefusals((s) => s[q.id]?.text)
  const [again, setAgain] = useState(false)
  const ref = useRef<HTMLLIElement>(null)
  useEffect(() => {
    if (!focused) return
    ref.current?.scrollIntoView?.({ block: 'center' })
    ref.current?.focus({ preventScroll: true })
  }, [focused])
  const open = () => {
    const route = runRoute(item.run_id)
    navigate(route.name, route.params, { remember: false })
  }
  const answers = !holder && !done && (!wentAhead || (again && q.answers === true))
  const queued = useQueued(q.id)
  const actions = (
    <>
      {wentAhead && !again && !done && !holder && q.answers && <RequestAction label="Send a different answer" onClick={() => (onAnswerAgain ? onAnswerAgain() : setAgain(true))} />}
      <RequestAction label="Open session" variant="quiet" className="max-md:flex-none!" onClick={open} />
      {queued.later}
    </>
  )
  return (
    <li ref={ref} tabIndex={-1} data-question={q.id} className="rounded-card outline-none focus-visible:ring-2 focus-visible:ring-accent" {...queued.item}>
      <RequestCard
        aria-label={`${item.title}: ${q.text}`}
        tone={wentAhead ? 'closed' : 'needs-you'}
        className={listedRequest(queued.held)}
        avatar={<IconTile aria-hidden className="size-8"><AgentGlyph agent={item.harness} colored className="size-4" /></IconTile>}
        title={(
          <Button variant="quiet" onClick={open} className="text-left font-medium whitespace-normal text-text">
            <span className="line-clamp-2">{item.title}</span>
          </Button>
        )}
        lineage={leadLine(run)}
        source={(
          <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
            {item.since && <RelativeTime at={item.since} />}
            {!wentAhead && <Flags question={q} />}
          </span>
        )}
        badge={wentAhead ? <Badge>Went ahead</Badge> : <StateBadge tone="needs-you">Question</StateBadge>}
        description={(
          <>
            {!wentAhead && <span>{item.reason}</span>}
            <Clamped className={cn('max-h-[8lh]', !wentAhead && 'mt-1.5')}><p className="text-ui break-words whitespace-pre-wrap text-text">{q.text}</p></Clamped>
            <Facts question={q} wentAhead={wentAhead} rows={answers || done !== undefined} />
          </>
        )}
        footer={(
          <RequestFooter className={listedFooter}>
            {q.not_alone && !done && <p className="text-ui-sm text-muted">{q.not_alone}</p>}
            {holder && <Held>{holderName} controls this session, so the question is theirs to answer.</Held>}
            {done && <Outcome quiet={done === 'Dismissed'}>{done}</Outcome>}
            {refusal && <p role="alert" className="text-ui-sm break-words text-state-failed">{refusal}</p>}
            {answers
              ? <Answer key={q.id} item={item} question={q} followUp={q.ended === true && !q.to_parent} dismiss={q.ended === true && !wentAhead} held={queued.held} onDone={setDone}>{actions}</Answer>
              : <RequestActions>{actions}</RequestActions>}
          </RequestFooter>
        )}
      />
    </li>
  )
}
