import { Play } from '@/components/icons'
import { useLayoutEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { create } from 'zustand'
import { deliveryLabel } from '@/components/palette/inject-dialog'
import { Button } from '@/components/ui/button'
import { PopoverContent } from '@/components/ui/popover'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
import { needsYouConditions, openAction, replyRefused, type NeedsYouTarget, type PrimaryAction } from '@/lib/needs-you'
import { resumeLabel, useRowResumes, useResumeRun } from '@/lib/resume'
import type { BoardCard } from '@/routes/board/selectors'
import { defaultView, runRoute, type RunView } from '@/routes/run/views'
import { useStore } from '@/store'
import { useStale } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'
import type { UiSlice, Route } from '@/store/ui'

const conditionOf = (card: BoardCard) => needsYouConditions.find((c) => c.id === card.needsYou)

/** A plain Open beside a row that opens its session itself: where the row shows Resume, Resume takes its place. */
export const opensOnly = (action: PrimaryAction) => action.kind === 'open' && action.label === openAction.label

export function cardAction(card: BoardCard, resumes = false): PrimaryAction | undefined {
  if (card.group !== 'needs-you') return undefined
  const action = conditionOf(card)?.action(card.run) ?? openAction
  return resumes && opensOnly(action) ? undefined : action
}

const reviewAction: PrimaryAction = { kind: 'open', label: 'Review' }

/** The one action a Home card or row shows beside Resume: what waits on you, else Review or Open, unless Resume takes its place. */
export function homeAction(card: BoardCard, resumes: boolean): PrimaryAction | undefined {
  if (card.group === 'needs-you') return cardAction(card, resumes)
  if (resumes) return undefined
  return card.group === 'review' ? reviewAction : openAction
}

/** Resume for a session's row, which a refusal toasts in the server's words. */
export function useRowResume(run: RunRecord): { label: string; busy: boolean; act: () => void } {
  const resume = useResumeRun()
  const [busy, setBusy] = useState(false)
  return {
    label: resumeLabel(run),
    busy,
    act: () => {
      setBusy(true)
      void resume(run).finally(() => setBusy(false))
    },
  }
}

interface ResumeProps {
  fold?: string
  run: RunRecord
  variant?: 'secondary' | 'link'
  size?: 'sm' | 'card'
  tabIndex?: number
  disabled?: boolean
  /** The session's title, where rows of several sessions each show a Resume. */
  title?: string
}

/** A visible Resume, drawn where useRowResumes allows it. No surface it sits on holds a refusal, so that is a toast. */
export function ResumeButton({ run, fold, variant = 'secondary', size = 'sm', tabIndex, disabled, title }: ResumeProps) {
  const { label, busy, act } = useRowResume(run)
  const stale = useStale()
  const released = !isTerminal(run.status) && run.sandbox?.released_at
  return (
    <Button
      fold={fold}
      variant={variant}
      size={size}
      tabIndex={tabIndex}
      disabled={busy || stale || disabled}
      aria-label={title && `${label} ${title}`}
      hint={released ? `No sandbox since ${clockTime(released)}` : undefined}
      onClick={(event) => {
        // A click on a lane row opens its card.
        event.stopPropagation()
        act()
      }}
    >
      {fold && <Play aria-hidden />}{label}
    </Button>
  )
}

export function ResumeIfAllowed(props: ResumeProps) {
  return useRowResumes(props.run) ? <ResumeButton {...props} /> : null
}

/** Resume for a session the store holds, such as the parent a folded family of lanes stands for. */
export function HeldResume({ runID, ...props }: Omit<ResumeProps, 'run'> & { runID: string }) {
  const run = useStore((s) => s.runs[runID])
  return run ? <ResumeIfAllowed run={run} {...props} /> : null
}

interface Reply {
  runId: string
  text: string
  request?: { payload: string; key: string }
  /** The send in flight, which a remounted composer waits for too. */
  sending?: number
  error?: string
}

// Not card state: a group crossing `virtualizeAbove` swaps its list, which
// remounts every card in it.
export const useReply = create<{ reply: Reply | null }>(() => ({ reply: null }))

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) useReply.setState({ reply: null })
})

export function setReplying(runId: string, open: boolean) {
  if (open) useReply.setState({ reply: { runId, text: '' } })
  else if (useReply.getState().reply?.runId === runId) useReply.setState({ reply: null })
}

const saveReply = (patch: Partial<Reply>) => useReply.setState(({ reply }) => ({ reply: reply && { ...reply, ...patch } }))

let sends = 0

export const noLongerAnswers = 'A message no longer answers what this session needs. Open it instead.'

const targetView: Partial<Record<NeedsYouTarget, RunView>> = { chat: 'session', changes: 'changes', terminal: 'terminal' }

// The view that shows a request depends on the run's mode, unknown until its record loads.
export function targetRoute(run: Pick<RunRecord, 'id'> | RunRecord, target: NeedsYouTarget | undefined): Route {
  // A question is answered where Needs you shows it, the only place with its answers.
  const question = target === 'question' ? useStore.getState().askItems?.[run.id]?.question : undefined
  if (question) return { name: 'needs-you', params: { question } }
  const view = target === 'request' ? ('mode' in run ? defaultView(run) : undefined) : target && targetView[target]
  return runRoute(run.id, view)
}

export function openCard(card: BoardCard, navigate: UiSlice['navigate']) {
  const route = targetRoute(card.run, conditionOf(card)?.target(card.run))
  navigate(route.name, route.params, { remember: false })
}

export function CardActionButton({
  card,
  action,
  onReply,
}: {
  card: BoardCard
  action: PrimaryAction
  onReply: () => void
}) {
  const navigate = useStore((s) => s.navigate)

  return (
    <Button
      variant={card.group === 'needs-you' ? 'primary' : 'secondary'}
      size="card"
      data-card-action={action.kind}
      onClick={() => {
        if (action.kind === 'reply') onReply()
        else openCard(card, navigate)
      }}
    >
      {action.label}
    </Button>
  )
}

export function ReplyComposer({
  card,
  title,
  onDone,
  returnFocus,
}: {
  card: BoardCard
  title: string
  onDone: () => void
  returnFocus: () => void
}) {
  const runId = card.run.id
  // A board card claims the reply as it opens; a composer opened anywhere else, such as Lanes or Map, claims it here
  // and lets it go on close, or the board card for that session would open its own.
  useLayoutEffect(() => {
    if (useReply.getState().reply?.runId === runId) return
    setReplying(runId, true)
    return () => setReplying(runId, false)
  }, [runId])
  const reply = useReply((s) => (s.reply?.runId === runId ? s.reply : null))
  const text = reply?.text ?? ''
  const sending = Boolean(reply?.sending)
  const error = reply?.error
  const leftOutside = useRef(false)
  // A need can change under an open composer to a stall a message does not answer.
  const replies = !replyRefused(card.run)

  const send = async () => {
    const reply = useReply.getState().reply
    const payload = reply?.text.trim()
    if (!replies || !reply || reply.runId !== runId || !payload || reply.sending) return
    const request = reply.request?.payload === payload ? reply.request : { payload, key: crypto.randomUUID() }
    const attempt = ++sends
    saveReply({ request, sending: attempt, error: undefined })
    // A reply closed or replaced meanwhile is not this send's to settle.
    const current = () => useReply.getState().reply?.sending === attempt
    try {
      const result = await api.runInject(card.run.id, payload, request.key)
      const state = result.receipt ?? result.message.state
      const label = `Message ${deliveryLabel(result).toLowerCase()}`
      const reason = result.message.failure?.message
      // A refused message keeps its draft under a fresh key, so a resend tries again.
      if (state === 'not_sent') {
        if (current()) saveReply({ sending: undefined, request: undefined, error: reason ? `${label}: ${reason}` : label })
        return
      }
      if (state === 'uncertain') toast.error(label)
      else toast.success(label)
      if (!current()) return
      setReplying(runId, false)
      onDone()
    } catch (err) {
      if (current()) saveReply({ sending: undefined, error: `Send failed: ${message(err)}` })
    }
  }

  return (
    <PopoverContent
      aria-label={`Reply to ${title}`}
      className="w-[min(360px,calc(100vw-16px))]"
      onInteractOutside={() => {
        leftOutside.current = true
      }}
      onCloseAutoFocus={(event) => {
        event.preventDefault()
        if (!leftOutside.current) returnFocus()
      }}
    >
      <form
        className="flex flex-col gap-2"
        onSubmit={(event) => {
          event.preventDefault()
          void send()
        }}
      >
        <Textarea
          autoFocus
          rows={3}
          aria-label="Message to the agent"
          placeholder="Message to the agent"
          value={text}
          onChange={(event) => {
            // An identity change clears the store under an open composer; typing claims it again.
            if (useReply.getState().reply?.runId !== runId) setReplying(runId, true)
            saveReply({ text: event.target.value })
          }}
          onKeyDown={(event) => {
            if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
              event.preventDefault()
              void send()
            }
          }}
        />
        <div className="flex items-center justify-end gap-2">
          <Button type="button" variant="ghost" size="sm" onClick={onDone}>
            Cancel
          </Button>
          <Button type="submit" size="sm" disabled={!replies || sending || !text.trim()}>
            {sending ? 'Sending…' : 'Send'}
          </Button>
        </div>
        {error && (
          <p role="alert" className="break-words text-ui-sm text-state-failed">
            {error}
          </p>
        )}
        {!replies && <p role="status" className="text-ui-sm text-muted">{noLongerAnswers}</p>}
      </form>
    </PopoverContent>
  )
}
