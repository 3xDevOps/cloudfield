import { useContext, useRef } from 'react'
import type * as React from 'react'
import { Bot, ExternalLink, MessageSquare, X, ZoomIn } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CopyButton } from '@/components/ui/copy-button'
import { Callout } from '@/components/ui/callout'
import { IconTile } from '@/components/ui/icon-tile'
import { Kbd } from '@/components/ui/kbd'
import { ProgressBar } from '@/components/ui/progress-bar'
import { StateBadge } from '@/components/ui/status-dot'
import { Tooltip } from '@/components/ui/tooltip'
import { clockTime } from '@/lib/format'
import { formatKeys } from '@/lib/keybindings'
import { cn } from '@/lib/utils'
import { stepTarget } from '@/routes/run/session-rows'
import { openAgent } from '@/routes/run/subagent-cards'
import { kindLabel, SpanGlyph, spanDuration, statusLabel, statusTone, TraceClock } from '@/routes/run/trace-row'
import { useStore } from '@/store'
import { rowsOfTurn } from '@/store/session-rows'
import type { Span } from '@/store/trace'
import { tickLabel } from '@/store/trace-axis'

function kindLine(span: Span): string {
  switch (span.kind) {
    case 'tool':
      return [kindLabel.tool, span.sub ?? span.tool].filter(Boolean).join(' / ')
    case 'agent':
      return [kindLabel.agent, span.sub].filter(Boolean).join(' / ')
    case 'turn':
      return [`Turn ${span.turn}`, span.autonomous && 'autonomous'].filter(Boolean).join(' / ')
    case 'wait':
      return [kindLabel.wait, span.request].filter(Boolean).join(' / ')
    default:
      return kindLabel[span.kind]
  }
}

const tokens = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 })
const contextWarnAt = 0.8

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-ui-xs text-muted">{label}</dt>
      <dd className="truncate text-ui font-medium text-text tabular-nums">{children}</dd>
    </div>
  )
}

/** A labelled well of machine text with Copy at its trailing top; it scrolls sideways rather than wrap. */
function CodeWell({ label, text }: { label: string; text: string }) {
  const source = useRef<HTMLPreElement>(null)
  return (
    <section className="flex min-w-0 flex-col gap-1">
      <div className="flex h-6 items-center justify-between">
        <h3 className="text-ui-sm text-muted">{label}</h3>
        <CopyButton text={text} source={source} label={`Copy ${label.toLowerCase()}`} />
      </div>
      <pre ref={source} className="max-h-45 overflow-auto rounded-control bg-soft px-3 py-2 font-code text-ui-sm whitespace-pre text-text ring-1 ring-seam ring-inset">
        {text}
      </pre>
    </section>
  )
}

/** The Session row key that shows this span, and the blocks to unfold on the way. A pending request has no row; it is docked. */
function sessionTarget(runID: string, span: Span): { key: string; expand: string[] } | undefined {
  const turn = useStore.getState().acpSessions[runID]?.turns.find((held) => held.turn === span.turn)
  if (!turn || span.agentID) return undefined
  const rows = rowsOfTurn(turn)
  if (span.kind === 'turn') return rows[0] && { key: rows[0].id, expand: [] }
  if (span.kind === 'wait') return span.requestStatus === 'pending' ? undefined : stepTarget(rows, (step) => step.id === `req:${turn.turn}:${span.requestID}`)
  const entry = `${turn.turn}:${span.callID}`
  return stepTarget(rows, (step) => (step.kind === 'tool' && step.entry.id === entry) || (step.kind === 'lookup' && step.entries.some((item) => item.id === entry)))
}

export function TraceDetail({
  span,
  runID,
  runStart,
  onZoom,
  onClose,
  onSession,
  onRequest,
  onRun,
}: {
  span: Span
  runID: string
  runStart: number
  onZoom: () => void
  onClose: () => void
  onSession: () => void
  /** Shows the docked request card in Session. */
  onRequest: () => void
  onRun: (runID: string) => void
}) {
  const { now } = useContext(TraceClock)
  const target = span.kind === 'turn' || span.kind === 'tool' || span.kind === 'wait' ? sessionTarget(runID, span) : undefined
  const error = span.kind === 'turn' && span.status !== 'done' && span.status !== 'running'
    ? span.stop
    : span.kind === 'tool' && span.exitCode
      ? `Exited with code ${span.exitCode}`
      : undefined
  const elapsed = (t: number) => (
    <Tooltip content={clockTime(new Date(t).toISOString())}>
      <span>+{tickLabel(Math.max(0, t - runStart))}</span>
    </Tooltip>
  )
  // The first way out is the main action; the rest, and Zoom, sit beside it.
  const goes: [string, React.ReactNode, () => void][] = []
  if (span.runID) goes.push(['Open subsession', <ExternalLink />, () => onRun(span.runID!)])
  if (span.agentID) goes.push(['Open subagent', <Bot />, () => openAgent(runID, span.agentID!)])
  if (span.status === 'waiting') goes.push(['Show in Chat', <MessageSquare />, onRequest])
  if (target) {
    goes.push(['Show in Chat', <MessageSquare />, () => {
      useStore.getState().revealSessionRow(runID, target.key, target.expand)
      onSession()
    }])
  }
  const zoom = span.kind !== 'run' && span.kind !== 'notice'
  const share = span.context ? span.context.used / span.context.size : 0
  return (
    <div className="flex min-w-0 flex-col gap-3.5">
      <div className="flex flex-col gap-2.5">
        <div className="flex items-center gap-2.75">
          <IconTile aria-hidden>
            <SpanGlyph span={span} />
          </IconTile>
          <div className="min-w-0 flex-1">
            <p className="truncate text-ui font-medium text-text" title={span.label}>{span.label}</p>
            <p className="truncate text-ui-sm text-muted">{kindLine(span)}</p>
          </div>
          <Button variant="ghost" size="icon-sm" label="Close" className="-mr-1 self-start" onClick={onClose}>
            <X />
          </Button>
        </div>
        <StateBadge tone={statusTone[span.status]} className="self-start">{statusLabel[span.status]}</StateBadge>
      </div>
      <dl className="grid grid-cols-3 gap-x-2.5 gap-y-3 rounded-control bg-soft px-3 py-2.5 ring-1 ring-seam ring-inset">
        {span.kind !== 'notice' && <Fact label="Duration">{spanDuration(span, now)}</Fact>}
        <Fact label="Started">{span.unknownStart ? 'Not loaded' : elapsed(span.start)}</Fact>
        <Fact label={span.end === null ? 'Running for' : 'Ended'}>
          {span.end === null ? spanDuration(span, now) : elapsed(span.end)}
        </Fact>
        {span.exitCode !== undefined && <Fact label="Exit code"><span className={cn(span.exitCode !== 0 && 'text-state-failed')}>{span.exitCode}</span></Fact>}
        {span.size > 0 && <Fact label="Spans">{span.size}</Fact>}
        {span.diffs !== undefined && <Fact label="Files changed">{span.diffs}</Fact>}
      </dl>
      {span.context && (
        <div className="flex flex-col gap-1.5">
          <div className="flex items-baseline justify-between gap-2 text-ui-sm">
            <span className="text-muted">Context</span>
            <span className="tabular-nums"><span className="font-medium text-text">{tokens.format(span.context.used)}</span><span className="text-muted"> of {tokens.format(span.context.size)} tokens</span></span>
          </div>
          <ProgressBar
            role="meter"
            aria-label="Context"
            value={span.context.used}
            max={span.context.size}
            className="h-1.5"
            fillClassName={share >= contextWarnAt ? 'bg-state-warning' : undefined}
          />
        </div>
      )}
      {error && <Callout tone="failed" title={error} />}
      {span.answer && (
        <section className="flex flex-col gap-1">
          <h3 className="text-ui-sm text-muted">Answer</h3>
          <p className="rounded-control bg-soft px-3 py-2.5 text-ui break-words text-text ring-1 ring-seam ring-inset">{span.answer}</p>
        </section>
      )}
      {span.command && <CodeWell label="Command" text={span.command} />}
      {span.path && <CodeWell label="Path" text={span.path} />}
      {(goes.length > 0 || zoom) && (
        <div className="flex flex-wrap gap-1.5 border-t border-seam pt-3.5">
          {goes.map(([label, icon, go], i) => (
            <Button key={i} size="sm" variant={i === 0 ? 'primary' : 'secondary'} className={i === 0 ? 'basis-full' : 'flex-1'} onClick={go}>
              {icon}
              {label}
            </Button>
          ))}
          {zoom && (
            <Button size="sm" variant="secondary" className="flex-1" onClick={onZoom}>
              <ZoomIn />
              Zoom to this span
              <Kbd aria-hidden>{formatKeys('Shift+Enter')}</Kbd>
            </Button>
          )}
        </div>
      )}
    </div>
  )
}
