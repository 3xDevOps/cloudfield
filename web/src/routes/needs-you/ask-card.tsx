import { useState } from 'react'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped, RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { AttentionItem, AttentionQuestion } from '@/lib/types'
import { refreshAttention } from '@/routes/needs-you/attention'
import { runRoute } from '@/routes/run/views'
import { useStore } from '@/store'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'

const label = (q: AttentionQuestion, id: string) => q.options?.find((option) => option.id === id)?.label ?? id

/** What the person sees of a question besides its text: the session's pick, its default and when it is taken, how urgent it is, and who may answer. */
function Facts({ question: q, wentAhead }: { question: AttentionQuestion; wentAhead: boolean }) {
  return (
    <ul className="mt-2 flex flex-col gap-1 text-ui-sm text-muted">
      {q.pick && (
        <li>
          Its pick: <span className="text-text">{label(q, q.pick)}</span>
          {q.reason && <> · {q.reason}</>}
        </li>
      )}
      {q.default && wentAhead && <li>Went ahead with: <span className="text-text">{label(q, q.default)}</span></li>}
      {q.default && !wentAhead && (
        <li>
          Default: <span className="text-text">{label(q, q.default)}</span>
          {q.deadline && <>, taken at {clockTime(q.deadline)} (<RelativeTime at={q.deadline} />) if nobody answers</>}
        </li>
      )}
      {q.source === 'needs-input' && !q.ended && <li>The session waits for your answer.</li>}
      {q.urgency === 'blocking' && q.source !== 'needs-input' && <li>Blocking: the session says its work waits on this.</li>}
      {q.urgency === 'fyi' && <li>For your information: it does not wait on you.</li>}
      {q.in_person && <li className="text-text">Only you can answer: no connector or assistant may.</li>}
      {q.ended && <li>{q.to_parent ? 'The session ended: your answer goes to its parent session.' : 'The session ended: nothing reads an answer now.'}</li>}
    </ul>
  )
}

/** One button per option, the session's pick first and primary, an answer in words, and Dismiss for a session that ended. */
function Answer({ item, question: q, respond, dismiss, onDone }: {
  item: AttentionItem
  question: AttentionQuestion
  respond: boolean
  dismiss: boolean
  onDone: (state: string) => void
}) {
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string>()
  const [writing, setWriting] = useState(false)
  const [text, setText] = useState('')
  const late = usePastDeadline(busy !== null)
  const send = async (key: string, act: () => Promise<{ state: string }>) => {
    if (busy !== null) return
    setBusy(key)
    setError(undefined)
    try {
      const { state } = await act()
      onDone(state === 'answered_late' ? 'Sent: the session reads it after its default' : state === 'dismissed' ? 'Dismissed' : 'Answered')
      void refreshAttention()
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(null)
    }
  }
  const sending = (key: string, text: string) => (busy === key ? (late ? stillWaiting : 'Sending…') : text)
  const options = (respond ? q.options ?? [] : [])
    .filter((option) => q.state !== 'defaulted' || option.id !== q.default)
    .sort((a, b) => Number(b.id === q.pick) - Number(a.id === q.pick))
  const words = () => {
    const answer = text.trim()
    if (answer) void send('text', () => api.questionAnswer(q.id, { text: answer }))
  }
  return (
    <>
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
            <RequestAction type="submit" label={sending('text', 'Send')} variant="primary" disabled={busy !== null || !text.trim()} />
          </div>
        </form>
      ) : (
        <RequestActions extras={respond && <Button size="sm" variant="link" onClick={() => setWriting(true)}>Answer in words</Button>}>
          {dismiss && <RequestAction label={sending('dismiss', 'Dismiss')} disabled={busy !== null} onClick={() => void send('dismiss', () => api.questionDismiss(q.id))} />}
          {options.map((option) => (
            <RequestAction
              key={option.id}
              label={sending(option.id, option.label)}
              variant={option.id === q.pick ? 'primary' : 'secondary'}
              disabled={busy !== null}
              onClick={() => void send(option.id, () => api.questionAnswer(q.id, { option_id: option.id }))}
            />
          ))}
        </RequestActions>
      )}
      {error && <p role="alert" className="text-ui-sm break-words text-state-failed">{error}</p>}
    </>
  )
}

/**
 * A question a session asked its owner, by question: its text, the session's pick and reason, its default and
 * deadline, and its answers. `wentAhead` is one that took its default: Send a different answer reaches the session
 * as a late answer.
 */
export function AskCard({ item, wentAhead = false }: { item: AttentionItem; wentAhead?: boolean }) {
  const q = item.question!
  const navigate = useStore((s) => s.navigate)
  const run = useStore((s) => s.runs[item.run_id])
  const viewer = useStore((s) => s.info?.member.id)
  const holder = run?.controller_member_id && run.controller_member_id !== viewer ? run.controller_member_id : undefined
  const holderName = useStore((s) => (holder ? memberName(s, holder) : undefined))
  const [done, setDone] = useState<string>()
  const [again, setAgain] = useState(false)
  const open = () => {
    const route = runRoute(item.run_id)
    navigate(route.name, route.params, { remember: false })
  }
  const answers = !holder && !done && (!wentAhead || again)
  return (
    <li>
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
            <span className="text-text">{item.reason}</span>
            <Clamped className="mt-1.5 max-h-[8lh]"><CodeBlock className="whitespace-pre-wrap">{q.text}</CodeBlock></Clamped>
            <Facts question={q} wentAhead={wentAhead} />
          </>
        )}
        footer={(
          <RequestFooter className="static">
            {holder && <p className="text-ui-sm text-muted">{holderName} controls this session, so the question is theirs to answer.</p>}
            {done && <p role="status" className="text-ui-sm text-muted">{done}</p>}
            {answers && <Answer key={q.id} item={item} question={q} respond={!q.ended || q.to_parent === true} dismiss={q.ended === true} onDone={setDone} />}
            <RequestActions>
              {wentAhead && !again && !done && !holder && <RequestAction label="Send a different answer" onClick={() => setAgain(true)} />}
              <RequestAction label="Open session" onClick={open} />
            </RequestActions>
          </RequestFooter>
        )}
      />
    </li>
  )
}
