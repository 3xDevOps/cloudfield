import { useContext, useId, useRef, useState } from 'react'
import { Check, MessageSquare, X } from '@/components/icons'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { PrimaryElsewhere } from '@/components/workflow/git-data'
import { message } from '@/lib/format'
import { cn, surface } from '@/lib/utils'
import { receipt, refusal, useAgentSend } from '@/routes/diff/agent-send'
import type { PatchFile } from '@/routes/diff/parse'
import { patchReview, review, reviewEntries, reviewMessage, useReview, written, type Review } from '@/routes/diff/review'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import type { RunRecord } from '@/store/runs'

function plural(count: number): string {
  return count === 1 ? '1 comment' : `${count} comments`
}

let sends = 0

// Its callers render it before the files, so it comes early in the tab order; it is drawn after them.
const tray = cn(surface, 'sticky bottom-2 z-20 order-last mx-2 mt-2 flex min-h-11 min-w-0 flex-wrap items-center gap-x-2 gap-y-1 py-1.5 pr-1.5 pl-3 text-ui')

export function ReviewBar({
  run,
  agent,
  agentName,
  files,
  scope,
  repo,
}: {
  run: RunRecord
  agent: AgentTerminal
  agentName: string
  /** The diff on screen, which decides each comment's line numbers and whether it is outdated. */
  files: PatchFile[]
  scope: string
  repo?: { key: string; name: string }
}) {
  const key = repo?.key ?? run.id
  const { comments, sending, error, sent } = useReview(key)
  // The store's copy is the live one: a queued message is later sent, denied or refused.
  const delivered = useStore((s) => (sent ? s.roomMessages[run.id]?.find((entry) => entry.id === sent.message.id) : undefined))
  const agentSend = useAgentSend(run, agent)
  const noteID = useId()
  const [discarding, setDiscarding] = useState(false)
  const latest = useRef({ files, scope })
  latest.current = { files, scope }
  const pinned = comments.filter((comment) => comment.body).length
  const elsewhere = useContext(PrimaryElsewhere)

  const deliver = async () => {
    const { files: shown, scope: at } = latest.current
    const taken = review(key).comments
    const entries = reviewEntries(taken, shown, at)
    if (review(key).sending || entries.length === 0) return
    const mark = ++sends
    patchReview(key, { sending: mark, error: undefined })
    // A review dropped meanwhile, by a sign-in or a deleted run, has a successor this must not write to.
    const settle = (patch: Partial<Review>) => {
      if (review(key).sending === mark) patchReview(key, { ...patch, sending: undefined })
    }
    try {
      const posted = await agentSend.post(reviewMessage(entries, repo?.name))
      if (posted.state !== 'sent' && posted.state !== 'queued') return settle({ error: refusal(posted) })
      const carried = new Set(entries.map((entry) => entry.comment.id))
      settle({
        // Only what the agent got goes: not a comment the message left out, nor one edited while the request was out.
        comments: review(key).comments.filter((comment) => !carried.has(comment.id) || !taken.includes(comment)),
        sent: { message: posted, count: entries.length },
      })
    } catch (cause) {
      settle({ error: message(cause) })
    }
  }

  if (pinned === 0) {
    if (!sent) return null
    const { text, tone } = receipt(delivered ?? sent.message, plural(sent.count), agentName)
    return (
      <div role="group" aria-label="Review" className={tray}>
        {tone === 'done' && <Check aria-hidden className="size-3.5 shrink-0 text-state-done" />}
        <p role="status" className={cn('min-w-0 flex-1 basis-48', tone === 'failed' ? 'text-state-failed' : 'text-text')}>
          {text}{' '}
          <Button variant="link" onClick={() => useStore.getState().navigate('run', { runId: run.id, view: 'session' })}>
            Open the chat
          </Button>
        </p>
        <Button variant="ghost" size="icon-sm" label="Dismiss" onClick={() => patchReview(key, { sent: undefined })}>
          <X />
        </Button>
      </div>
    )
  }

  const count = written(comments).length
  return (
    <div role="group" aria-label="Review" className={tray}>
      <span className="flex shrink-0 items-center gap-1.5 font-medium text-text tabular-nums">
        <MessageSquare aria-hidden className="size-3.5 text-muted" />
        {plural(count)}
      </span>
      {error && <p role="alert" className="min-w-0 flex-1 basis-40 break-words text-ui-sm text-state-failed">{error}</p>}
      <span className="ml-auto flex shrink-0 items-center gap-2">
        <Button variant="ghost" size="sm" disabled={Boolean(sending)} onClick={() => setDiscarding(true)}>
          Discard
        </Button>
        <Button
          size="sm"
          variant={elsewhere ? 'secondary' : 'primary'}
          busy={Boolean(sending)}
          aria-disabled={agentSend.blocked !== null || undefined}
          hint={agentSend.note || undefined}
          aria-describedby={agentSend.note ? noteID : undefined}
          onClick={() => agentSend.blocked === null && agentSend.dispatch(() => void deliver())}
        >
          Send to agent
        </Button>
      </span>
      {agentSend.note && <p id={noteID} className="sr-only">{agentSend.note}</p>}
      <AlertDialog open={discarding} onOpenChange={setDiscarding}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Discard {plural(count)}?</AlertDialogTitle>
            <AlertDialogDescription>Nothing here has been sent to the agent, and a discarded comment cannot be brought back.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep</AlertDialogCancel>
            <AlertDialogAction variant="danger" onClick={() => patchReview(key, { comments: [], error: undefined })}>Discard</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
