import { useRef } from 'react'
import { useOpenTarget } from '@/components/assistant/action-card'
import { TriangleAlert } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { IconTile } from '@/components/ui/icon-tile'
import { RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { RequestSection } from '@/components/ui/request-section'
import type { AssistantActionRecord } from '@/lib/assistant-types'
import { bodyBytes, type DailyBody, type DailyCard, type DailyEnd, lineCount } from '@/lib/daily-card'
import { clockTime, formatBytes } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

/** Over this many lines or rows, the input says it scrolls. */
const shownLines = 10

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`

function diffCounts(text: string): [number, number] {
  const lines = text.split('\n')
  return [
    lines.filter((line) => line.startsWith('+') && !line.startsWith('+++')).length,
    lines.filter((line) => line.startsWith('-') && !line.startsWith('---')).length,
  ]
}

function bodySize(body: DailyBody): string {
  if (body.kind === 'table') return `${plural(Math.max((body.rows?.length ?? 0) - 1, 0), 'row')} · whole`
  const text = body.text ?? ''
  const size = `${plural(lineCount(text), 'line')} · ${formatBytes(bodyBytes(text))} · whole`
  if (body.kind !== 'diff') return size
  const [added, deleted] = diffCounts(text)
  return `+${added} −${deleted} · ${size}`
}

const diffLine = (line: string) =>
  line.startsWith('+') && !line.startsWith('+++') ? 'bg-diff-add-bg'
    : line.startsWith('-') && !line.startsWith('---') ? 'bg-diff-del-bg'
      : line.startsWith('@@') || line.startsWith('diff ') || line.startsWith('index ') || line.startsWith('+++') || line.startsWith('---') ? 'text-muted'
        : ''

const box = 'max-h-[60dvh] overflow-auto rounded-control border border-seam bg-chrome'

function Input({ body }: { body: DailyBody }) {
  const code = useRef<HTMLElement>(null)
  const text = body.text ?? ''
  const rows = body.rows ?? []
  const long = body.kind === 'table' ? rows.length - 1 > shownLines : lineCount(text) > shownLines
  return (
    <RequestSection label={<><span className="min-w-0 flex-1 break-words">{body.label}</span><span className="shrink-0 tabular-nums">{bodySize(body)}</span></>}>
      {body.kind === 'diff' ? (
        <pre data-slot="daily-input" className={cn(box, 'font-code text-ui-sm text-text')}>
          {text.split('\n').map((line, index) => (
            <code key={index} className={cn('block min-w-max px-2 whitespace-pre', diffLine(line))}>
              {/^[+\- ]/.test(line) && !/^(\+\+\+|---)/.test(line)
                ? <><span className="select-none">{line[0]}</span>{line.slice(1) || <br />}</>
                : line || <br />}
            </code>
          ))}
        </pre>
      ) : body.kind === 'command' ? (
        <div className="flex min-w-0 items-start gap-1">
          <CodeBlock data-slot="daily-input" className={cn(box, 'min-w-0 flex-1 px-2 py-1')}><code ref={code}>{text}</code></CodeBlock>
          <CopyButton text={text} label="Copy the command" source={code} />
        </div>
      ) : body.kind === 'table' ? (
        <div data-slot="daily-input" className={cn(box, 'bg-transparent')}>
          <table className="w-max min-w-full text-left text-ui-sm">
            <thead className="sticky top-0 bg-chrome text-muted">
              <tr>{rows[0]?.map((cell, index) => <th key={index} scope="col" className="px-2 py-1 font-normal">{cell}</th>)}</tr>
            </thead>
            <tbody>
              {rows.slice(1).map((row, index) => (
                <tr key={index} className="border-t border-seam">
                  {row.map((cell, column) => <td key={column} className="max-w-[40ch] px-2 py-1 align-top break-words whitespace-pre-wrap">{cell}</td>)}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div data-slot="daily-input" className={cn(box, 'px-2 py-1 text-ui-sm break-words whitespace-pre-wrap')}>{text}</div>
      )}
      {long && <p className="text-ui-xs text-muted">Scrolls inside the card. Nothing is cut.</p>}
    </RequestSection>
  )
}

/** A daily card's content in its order: the input first, then the lines and facts the server read, then the Assistant's reason. */
export function DailyCardBody({ daily, reason }: { daily: DailyCard; reason?: string }) {
  const rows = [...daily.lines, ...daily.facts]
  return (
    <>
      {daily.body && <Input body={daily.body} />}
      {rows.length > 0 && (
        <RequestSection>
          <dl className="flex min-w-0 flex-col gap-1 text-ui-sm">
            {rows.map((row, index) => (
              <div key={index} className="flex min-w-0 flex-col @min-[21rem]:flex-row @min-[21rem]:gap-3">
                <dt className="shrink-0 text-muted @min-[21rem]:w-28">{row.label}</dt>
                <dd className="min-w-0 flex-1 break-words whitespace-pre-wrap">{row.value}</dd>
              </div>
            ))}
          </dl>
        </RequestSection>
      )}
      {reason && (
        <RequestSection>
          <p className="text-ui-sm break-words text-muted"><b className="font-medium text-text">Assistant's reason:</b> {reason}</p>
        </RequestSection>
      )}
    </>
  )
}

export function DailySource({ method, daily, origin }: { method: string; daily: DailyCard; origin?: string }) {
  return (
    // Wraps instead of shrinking: on a narrow card the target label takes its own line below the method.
    <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 gap-y-0.5">
      <Code>{method}</Code>
      <span className="min-w-0 break-words">{daily.target.label}</span>
      {origin && <span className="text-ui-xs text-muted">{origin}</span>}
    </span>
  )
}

/** The one-line warnings beside the buttons: what an irreversible action loses, and the card's own warning. */
export function DailyWarning({ daily }: { daily: DailyCard }) {
  const lines = [daily.lost && { tone: 'text-state-failed', text: `Cannot be undone: ${daily.lost}` }, daily.warning && { tone: 'text-state-needs-you', text: daily.warning }].filter(Boolean) as { tone: string; text: string }[]
  return lines.map((line) => (
    <p key={line.text} className={cn('flex min-w-0 items-start gap-1.5 text-ui-sm', line.tone)}>
      <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0" />
      <span className="min-w-0 break-words">{line.text}</span>
    </p>
  ))
}

/** On a phone, how much of a long diff the bar's buttons apply. */
export function DailyLeft({ daily }: { daily: DailyCard }) {
  const text = daily.body?.kind === 'diff' ? daily.body.text ?? '' : ''
  if (lineCount(text) <= shownLines) return null
  const [added, deleted] = diffCounts(text)
  return <p className="text-ui-xs text-muted md:hidden">{`${added + deleted} changed lines in all. Scroll to read them before you apply.`}</p>
}

/** Open session, beside the buttons of a card that acts on a session. */
export function DailyOpen({ daily }: { daily: DailyCard }) {
  const open = useOpenTarget()
  const { kind, id } = daily.target
  if (kind !== 'run') return null
  return (
    <Button variant="link" size="sm" onClick={() => open({ kind: 'run', id, route: { name: 'run', params: { runId: id } } })}>
      Open session
    </Button>
  )
}

/** Buttons a person reaches with a thumb on a phone. */
export const dailyAction = 'max-md:min-h-11'

/** How a daily card's record ended, for the states its card draws; undefined for one declined or withdrawn. */
export function dailyEnd(saved: AssistantActionRecord): DailyEnd | undefined {
  if (saved.outcome === 'succeeded') return { state: 'done', at: saved.finished_at ?? saved.decided_at ?? saved.created_at }
  if (saved.outcome === 'failed') return { state: 'stale', why: saved.error ?? '' }
  if (saved.outcome === 'expired') return { state: 'expired' }
  return undefined
}

/** Puts "Ask again" with the card's title in the Assistant's composer, which makes a new card from the current state. */
export function askAgainDraft(title: string): void {
  const ask = `Ask again: ${title}`
  const typed = useStore.getState().assistantDraft.trimEnd()
  useStore.getState().setAssistantDraft(typed ? `${typed}\n\n${ask}` : ask)
  document.querySelector<HTMLTextAreaElement>('#assistant textarea')?.focus()
}

const endMeta = (end: DailyEnd) => (end.state === 'done' ? clockTime(end.at) : end.state === 'stale' ? 'can no longer run' : 'expired')

/**
 * A daily card that no longer waits: done, where and when; or it can no longer run or expired, with its
 * input and facts as of when the card was made. Ask again shows only with `onAskAgain`.
 */
export function DailyEndedCard({ card, end, onDismiss, onAskAgain }: {
  card: { method: string; daily: DailyCard; created_at: string; reason?: string }
  end: DailyEnd
  onDismiss: () => void
  onAskAgain?: () => void
}) {
  const harness = useStore((s) => s.assistantStatus?.agent ?? '')
  const { daily } = card
  const past = end.state !== 'done'
  return (
    <RequestCard
      aria-label={daily.title}
      tone={past ? 'ended' : 'done'}
      avatar={<IconTile aria-hidden><AgentGlyph agent={harness} className="size-4" /></IconTile>}
      title={daily.title}
      source={<DailySource method={card.method} daily={daily} />}
      meta={endMeta(end)}
      footer={(
        <RequestFooter className="static">
          {end.state === 'done' ? (
            <div className="text-ui-sm">
              <p className="font-medium text-state-done">{`${end.where ? `Done on ${end.where}` : 'Done'} · ${clockTime(end.at)}`}</p>
              {end.result && <p className="break-words text-muted">{end.result}</p>}
            </div>
          ) : (
            <div className="text-ui-sm break-words">
              {end.state === 'stale' ? (
                <>
                  <p><b className="font-medium">Can no longer run.</b> <span>{end.why}</span></p>
                  {end.detail && <p className="text-muted">{end.detail}</p>}
                </>
              ) : (
                <>
                  <p><b className="font-medium">Expired.</b> <span>No answer in 10 minutes.</span></p>
                  <p className="text-muted">Asking again makes a new card from the current state.</p>
                </>
              )}
            </div>
          )}
          {past && (
            <RequestActions>
              <RequestAction label="Dismiss" className={dailyAction} onClick={onDismiss} />
              {onAskAgain && <RequestAction label="Ask again" variant="primary" className={dailyAction} onClick={onAskAgain} />}
            </RequestActions>
          )}
        </RequestFooter>
      )}
    >
      {past && (
        <RequestSection>
          <p className="text-ui-sm text-muted">{`As of ${clockTime(card.created_at)}, out of date.${end.state === 'expired' ? ' Nothing ran.' : ''}`}</p>
        </RequestSection>
      )}
      <div className={cn('flex min-w-0 flex-col', past && 'opacity-70')}>
        <DailyCardBody daily={daily} reason={card.reason} />
      </div>
    </RequestCard>
  )
}
