import { useEffect, useRef, useState } from 'react'
import { AssistantMark, AssistantPick, recommended } from '@/components/assistant/screens/recommend-line'
import { create } from 'zustand'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CodeBlock } from '@/components/ui/code'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped, RequestCard } from '@/components/ui/request-card'
import { LeadLine } from '@/routes/needs-you/lead-line'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { AttentionItem, AttentionQuestion } from '@/lib/types'
import { refreshAttention } from '@/routes/needs-you/attention'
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

/** What the person sees of a question besides its text: the session's pick, its default and when it is taken, how urgent it is, and who may answer. */
function Facts({ question: q, wentAhead }: { question: AttentionQuestion; wentAhead: boolean }) {
  const mine = recommended(q, q.recommends)
  return (
    <ul className="mt-2 flex flex-col gap-1 text-ui-sm text-muted">
      {q.pick && (
        <li>
          Its pick: <span className="text-text">{optionLabel(q, q.pick)}</span>
          {q.reason && <> · {q.reason}</>}
        </li>
      )}
      {mine && (
        <li className="flex items-center gap-1.5">
          <AssistantMark />
          {mine === 'none'
            ? 'Your Assistant recommends none of the options'
            : <span>Your Assistant recommends: <span className="text-text">{mine.label}</span></span>}
        </li>
      )}
      {q.default && wentAhead && <li>Went ahead with: <span className="text-text">{optionLabel(q, q.default)}</span></li>}
      {q.default && !wentAhead && (
        <li>
          Default: <span className="text-text">{optionLabel(q, q.default)}</span>
          {q.deadline && <>, taken at {clockTime(q.deadline)} (<RelativeTime at={q.deadline} />) if nobody answers</>}
        </li>
      )}
      {q.source === 'needs-input' && !q.ended && <li>The session waits for your answer.</li>}
      {q.urgency === 'blocking' && q.source !== 'needs-input' && <li>Blocking: the session says its work waits on this.</li>}
      {q.urgency === 'fyi' && <li>For your information: it does not wait on you.</li>}
      {q.in_person && <li className="text-text">Only you can answer: no connector or assistant may.</li>}
      {q.ended && !wentAhead && (
        <li>{q.to_parent ? 'The session ended: your answer goes to its parent session.' : 'The session ended: nothing reads an answer now. Launch a follow-up session with your answer, or dismiss the question.'}</li>
      )}
      {q.ended && wentAhead && <li>The session ended, so it takes no other answer now.</li>}
    </ul>
  )
}

/**
 * The answers: one button per option, the session's pick first and primary, an answer in words, and Dismiss for a
 * session that ended. With `followUp`, nothing reads an answer, so each answer launches a follow-up session with it.
 */
function Answer({ item, question: q, followUp, dismiss, onDone }: {
  item: AttentionItem
  question: AttentionQuestion
  followUp: boolean
  dismiss: boolean
  onDone: (state: string) => void
}) {
  const [busy, setBusy] = useState<string | null>(null)
  const [writing, setWriting] = useState(false)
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
    .filter((option) => q.state !== 'defaulted' || option.id !== q.default)
    .sort((a, b) => Number(b.id === q.pick) - Number(a.id === q.pick))
  const verb = followUp ? 'Follow up' : 'Answer'
  const words = () => {
    const answer = text.trim()
    if (answer) choose('text', { text: answer })
  }
  return (
    <>
      {options.length > 0 && !writing && (
        <div role="group" aria-label={`${verb}s to ${item.title}`} className="flex flex-col gap-2">
          {options.map((option) => (
            <Button
              key={option.id}
              variant={option.id === q.pick ? 'primary' : 'secondary'}
              className="h-auto min-h-7 justify-start py-1.5 text-left break-words whitespace-normal coarse:h-auto coarse:min-h-11"
              disabled={busy !== null || stale}
              onClick={() => choose(`option:${option.id}`, { option_id: option.id })}
            >
              {sending(`option:${option.id}`, `${verb}: ${option.label}`)}
              {busy !== `option:${option.id}` && option.id === q.recommends && <>{' '}<AssistantPick /></>}
            </Button>
          ))}
        </div>
      )}
      {writing ? (
        <form
          className="flex flex-col gap-2"
          onSubmit={(event) => {
            event.preventDefault()
            words()
          }}
        >
          <Textarea
            autoFocus
            rows={2}
            aria-label={`Answer to ${item.title}`}
            placeholder="Your answer…"
            value={text}
            onChange={(event) => setText(event.target.value)}
            onKeyDown={(event) => {
              if (!event.nativeEvent.isComposing && (event.metaKey || event.ctrlKey) && event.key === 'Enter') {
                event.preventDefault()
                words()
              }
            }}
          />
          <div className="grid grid-cols-2 gap-2">
            <RequestAction type="button" label="Cancel" disabled={busy !== null} onClick={() => setWriting(false)} />
            <RequestAction type="submit" label={sending('text', followUp ? 'Launch a follow-up' : 'Send')} variant="primary" disabled={busy !== null || !text.trim()} />
          </div>
        </form>
      ) : (
        <RequestActions extras={<Button size="sm" variant="link" onClick={() => setWriting(true)}>{followUp ? 'Follow up in words' : 'Answer in words'}</Button>}>
          {dismiss && <RequestAction label={sending('dismiss', 'Dismiss')} disabled={busy !== null} onClick={() => void send('dismiss', () => api.questionDismiss(q.id))} />}
        </RequestActions>
      )}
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
  return (
    <li ref={ref} tabIndex={-1} data-question={q.id} className="rounded-panel outline-none focus-visible:ring-2 focus-visible:ring-accent">
      <RequestCard
        aria-label={`${item.title}: ${q.text}`}
        tone={wentAhead ? 'review' : 'needs-you'}
        avatar={<IconTile aria-hidden><AgentGlyph agent={item.harness} className="size-4" /></IconTile>}
        title={(
          <Button variant="quiet" onClick={open} className="text-left font-medium whitespace-normal text-text">
            <span className="line-clamp-2">{item.title}</span>
          </Button>
        )}
        meta={item.since && <RelativeTime at={item.since} compact />}
        description={(
          <>
            <LeadLine run={run} />
            <span className="text-text">{item.reason}</span>
            <Clamped className="mt-1.5 max-h-[8lh]"><CodeBlock className="whitespace-pre-wrap">{q.text}</CodeBlock></Clamped>
            <Facts question={q} wentAhead={wentAhead} />
          </>
        )}
        footer={(
          <RequestFooter className="static">
            {q.not_alone && !done && <p className="text-ui text-text">{q.not_alone}</p>}
            {holder && <p className="text-ui-sm text-muted">{holderName} controls this session, so the question is theirs to answer.</p>}
            {done && <p role="status" className="text-ui-sm text-muted">{done}</p>}
            {answers && <Answer key={q.id} item={item} question={q} followUp={q.ended === true && !q.to_parent} dismiss={q.ended === true && !wentAhead} onDone={setDone} />}
            {refusal && <p role="alert" className="text-ui-sm break-words text-state-failed">{refusal}</p>}
            <RequestActions>
              {wentAhead && !again && !done && !holder && q.answers && <RequestAction label="Send a different answer" onClick={() => (onAnswerAgain ? onAnswerAgain() : setAgain(true))} />}
              <RequestAction label="Open session" onClick={open} />
            </RequestActions>
          </RequestFooter>
        )}
      />
    </li>
  )
}
