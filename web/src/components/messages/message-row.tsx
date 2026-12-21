import { memo, useId, useRef, useState } from 'react'
import { ArrowRight, CircleHelp, ClipboardCheck, type LucideIcon, MessageSquare, Reply } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { Sep } from '@/components/ui/steps'
import { api, type Api } from '@/lib/api'
import { formatBytes } from '@/lib/format'
import { plainReason } from '@/lib/reasons'
import { runLabel } from '@/lib/status'
import type { RunMessage, RunMessageKind } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import type { RunRecord } from '@/store/runs'

/** Overrides a participant's label; undefined keeps it. */
type ParticipantLabel = (runID: string, run: RunRecord | undefined) => string | undefined

const kinds: Record<RunMessageKind, { icon: LucideIcon; word: string }> = {
  message: { icon: MessageSquare, word: 'Message' },
  question: { icon: CircleHelp, word: 'Question' },
  reply: { icon: Reply, word: 'Reply' },
  report: { icon: ClipboardCheck, word: 'Report' },
}

export function MessageKindGlyph({ kind }: { kind: string }) {
  const known = kinds[kind as RunMessageKind] ?? kinds.message
  const Icon = known.icon
  return <Icon role="img" aria-label={known.word} className="size-3.5 shrink-0 text-muted" />
}

export function MessageKindTile({ kind }: { kind: string }) {
  return <IconTile className="size-6 rounded-control-sm"><MessageKindGlyph kind={kind} /></IconTile>
}

export function deliveryWord(message: Pick<RunMessage, 'delivered_at' | 'acked_at'>): string {
  if (message.acked_at) return 'Acknowledged'
  if (message.delivered_at) return 'Delivered'
  return 'Sent'
}

function Participant({ runID, label }: { runID: string; label?: ParticipantLabel }) {
  const run = useStore((s) => s.runs[runID])
  const navigate = useStore((s) => s.navigate)
  const open = useStore((s) => s.route.name === 'run' && s.route.params.runId === runID)
  const name = label?.(runID, run) ?? (run && runLabel(run))
  const title = run ? runLabel(run) : name
  if (!name) return <span className="text-ui text-muted">Unknown session</span>
  if (open) return <span className="max-w-64 min-w-0 shrink truncate text-ui font-medium text-text" title={title}>{name}</span>
  return (
    <Button variant="quiet" className="max-w-64 min-w-0 shrink font-medium text-text" title={title} onClick={() => navigate('run', { runId: runID })}>
      <span className="truncate">{name}</span>
    </Button>
  )
}

export function Participants({ from, to, label }: { from: string; to: string; label?: ParticipantLabel }) {
  return (
    <span className="inline-flex max-w-full min-w-0 items-center gap-x-1 align-bottom">
      <Participant runID={from} label={label} />
      <ArrowRight aria-label="to" role="img" className="size-3 shrink-0 text-icon-faint" />
      <Participant runID={to} label={label} />
    </span>
  )
}

export const messageGrid = 'grid min-w-0 grid-cols-[1.5rem_minmax(0,1fr)] gap-x-2.5 gap-y-1 text-ui'
/** One line: the names truncate, whole on hover, and the delivery and the compact time keep their size. */
export const messageHeader = 'flex min-h-6 min-w-0 items-center gap-x-3'
export const messageParticipants = 'flex min-w-0 flex-1'
export const messageMeta = 'flex shrink-0 items-center gap-1.5 text-ui-sm text-muted tabular-nums'

export const MessageRow = memo(function MessageRow({
  message,
  onThread,
  label,
  flush = false,
  client = api,
}: {
  message: RunMessage
  onThread?: (thread: string) => void
  label?: ParticipantLabel
  flush?: boolean
  client?: Api
}) {
  const [expanded, setExpanded] = useState(false)
  // Whether the report's body is shown, and what the one read of it gave.
  const [fullOpen, setFullOpen] = useState(false)
  const [full, setFull] = useState<{ loading?: boolean; body?: string; error?: string }>({})
  const bodyBytes = message.kind === 'report' ? (message.report_body_bytes ?? 0) : 0
  const fullRef = useRef<HTMLPreElement>(null)
  const fullID = useId()
  const loadFull = () => {
    if (full.loading) return
    setFull({ loading: true })
    client
      .coordMessagesList({ workspace_id: message.workspace_id, correlation_id: message.correlation_id, report_bodies: true })
      .then((page) => {
        const row = page.messages.find((m) => m.id === message.id)
        setFull(row?.report_body ? { body: row.report_body } : { error: 'the server returned no body for this report' })
      })
      .catch((error: unknown) => setFull({ error: error instanceof Error ? error.message : String(error) }))
  }
  const toggleFull = () => {
    if (!fullOpen && full.body === undefined) loadFull()
    setFullOpen((open) => !open)
  }
  const long = message.body.split('\n').length > 3 || message.body.length > 280
  const thread = message.correlation_id || (message.kind === 'question' || message.kind === 'report' ? message.id : '')
  const report = message.kind === 'report' ? [['Outcome', message.outcome], ['Summary', message.summary === message.body ? '' : message.summary], ['Next', message.next_action && plainReason(message.next_action)]].filter(([, value]) => value) : []
  return (
    <article aria-label={`${kinds[message.kind]?.word ?? 'Message'} ${message.id}`} className={cn(messageGrid, !flush && 'px-4 py-2')}>
      <MessageKindTile kind={message.kind} />
      <header className={messageHeader}>
        <span className={messageParticipants}>
          <Participants from={message.from_run_id} to={message.to_run_id} label={label} />
        </span>
        <span className={messageMeta}>
          {message.kind !== 'message' && <><span>{kinds[message.kind]?.word}</span><Sep /></>}
          <span>{deliveryWord(message)}</span>
          <Sep />
          <RelativeTime compact at={message.created_at} />
        </span>
      </header>
      {message.body && (
        <p className={expanded ? 'col-start-2 break-words whitespace-pre-wrap text-text' : 'col-start-2 line-clamp-3 break-words whitespace-pre-wrap text-text'}>
          {message.body}
        </p>
      )}
      {report.length > 0 && (
        <dl className="col-start-2 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5 text-ui-sm">
          {report.map(([term, value]) => (
            <div key={term} className="contents">
              <dt className="text-muted">{term}</dt>
              <dd className="break-words text-text">{value}</dd>
            </div>
          ))}
        </dl>
      )}
      {(long || bodyBytes > 0 || (thread && onThread)) && (
        <div className="col-start-2 flex min-h-6 flex-wrap items-center gap-x-3">
          {long && <Button variant="quiet" size="sm" onClick={() => setExpanded((open) => !open)}>{expanded ? 'Show less' : 'Show more'}</Button>}
          {bodyBytes > 0 && (
            <Button variant="quiet" size="sm" aria-expanded={fullOpen} aria-controls={fullID} onClick={toggleFull}>
              {fullOpen ? 'Hide full report' : `Full report (${formatBytes(bodyBytes)})`}
            </Button>
          )}
          {fullOpen && full.body !== undefined && <CopyButton text={full.body} label="Copy full report" source={fullRef} />}
          {thread && onThread && <Button variant="quiet" size="sm" onClick={() => onThread(thread)}>Thread</Button>}
        </div>
      )}
      {fullOpen && (
        <div id={fullID} className="col-start-2 mt-1 min-w-0">
          {full.loading && <p role="status" className="text-ui-sm text-muted">Loading the full report…</p>}
          {full.error && (
            <Callout role="alert" tone="failed" actions={<Button variant="secondary" size="sm" onClick={loadFull}>Retry</Button>}>
              Reading the full report failed: {full.error}
            </Callout>
          )}
          {full.body !== undefined && (
            <CodeBlock ref={fullRef} tabIndex={0} role="region" aria-label="Full report" className="max-h-96 min-w-0 overflow-auto overscroll-contain break-words whitespace-pre-wrap max-sm:max-h-none">
              {full.body}
            </CodeBlock>
          )}
        </div>
      )}
    </article>
  )
})
