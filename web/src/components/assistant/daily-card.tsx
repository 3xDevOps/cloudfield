import { Fragment, type RefObject, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useOpenTarget } from '@/components/assistant/action-card'
import { sendPrompt } from '@/components/assistant/composer'
import { TriangleAlert } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { RequestSection } from '@/components/ui/request-section'
import { ApiError, api, codeConflict, codeNotFound } from '@/lib/api'
import type { AssistantActionRecord } from '@/lib/assistant-types'
import { bodyBytes, type DailyBody, type DailyCard, type DailyEnd, lineCount, markSent } from '@/lib/daily-card'
import { clockTime, formatBytes, message } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

/** Up to this many lines or rows, the input's size is left out: the whole of it is in sight. */
const sizedOver = 20

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`

function diffCounts(text: string): [number, number] {
  const lines = text.split('\n')
  return [
    lines.filter((line) => line.startsWith('+') && !line.startsWith('+++')).length,
    lines.filter((line) => line.startsWith('-') && !line.startsWith('---')).length,
  ]
}

function bodySize(body: DailyBody): string {
  const text = body.text ?? ''
  const count = body.kind === 'table' ? Math.max((body.rows?.length ?? 0) - 1, 0) : lineCount(text)
  const size = count <= sizedOver ? '' : body.kind === 'table' ? plural(count, 'row') : `${plural(count, 'line')} / ${formatBytes(bodyBytes(text))}`
  if (body.kind !== 'diff') return size
  const [added, deleted] = diffCounts(text)
  return [`+${added} −${deleted}`, size].filter(Boolean).join(' / ')
}

const changed = (line: string) => (line.startsWith('+') && !line.startsWith('+++')) || (line.startsWith('-') && !line.startsWith('---'))

const diffLine = (line: string) =>
  line.startsWith('+') && !line.startsWith('+++') ? 'bg-diff-add-bg'
    : line.startsWith('-') && !line.startsWith('---') ? 'bg-diff-del-bg'
      : line.startsWith('@@') || line.startsWith('diff ') || line.startsWith('index ') || line.startsWith('+++') || line.startsWith('---') ? 'text-muted'
        : ''

const box = 'max-h-[60dvh] overflow-auto rounded-control border border-seam bg-chrome'

/** A path breaks only after a slash, never inside a file name. */
export function slashed(text: string) {
  return text.split('/').map((part, index, parts) => <Fragment key={index}>{part}{index < parts.length - 1 && <>/<wbr /></>}</Fragment>)
}

/** Whether the element's content is larger than the element, so it scrolls. */
function useScrolls(ref: RefObject<HTMLElement | null>): boolean {
  const [scrolls, setScrolls] = useState(false)
  useLayoutEffect(() => {
    const element = ref.current
    if (!element) return
    const check = () => setScrolls(element.scrollHeight > element.clientHeight + 1 || element.scrollWidth > element.clientWidth + 1)
    check()
    const observer = new ResizeObserver(check)
    observer.observe(element)
    return () => observer.disconnect()
  }, [ref])
  return scrolls
}

function Input({ body }: { body: DailyBody }) {
  const code = useRef<HTMLElement>(null)
  const input = useRef<HTMLDivElement>(null)
  const scrolls = useScrolls(input)
  const text = body.text ?? ''
  const rows = body.rows ?? []
  const size = bodySize(body)
  return (
    <RequestSection label={<><span className="min-w-0 flex-1 break-words">{body.label}</span>{size && <span className="shrink-0 tabular-nums">{size}</span>}</>}>
      <div ref={input} data-slot="daily-input" className={body.kind === 'command' ? 'flex min-w-0 items-start gap-1' : cn(box, body.kind === 'table' && 'bg-transparent')}>
        {body.kind === 'diff' ? (
          <pre className="font-code text-ui-sm text-text">
            {text.split('\n').map((line, index) => {
              const marked = /^[+\- ]/.test(line) && !/^(\+\+\+|---)/.test(line)
              return (
                // A long line wraps under its own text, after the marker column.
                <code key={index} data-changed={changed(line) || undefined} className={cn('flex px-2', diffLine(line))}>
                  <span className="w-3 shrink-0 select-none">{marked ? line[0] : ''}</span>
                  <span className="min-w-0 flex-1 whitespace-pre-wrap [overflow-wrap:anywhere]">{(marked ? line.slice(1) : line) || <br />}</span>
                </code>
              )
            })}
          </pre>
        ) : body.kind === 'command' ? (
          <>
            <CodeBlock className={cn(box, 'min-w-0 flex-1 px-2 py-1')}><code ref={code}>{text}</code></CodeBlock>
            <CopyButton text={text} label="Copy the command" source={code} />
          </>
        ) : body.kind === 'table' ? (
          <table className="w-full text-left text-ui-sm">
            <thead className="sticky top-0 bg-chrome text-muted">
              <tr>{rows[0]?.map((cell, index) => <th key={index} scope="col" className="px-2 py-1 font-normal">{cell}</th>)}</tr>
            </thead>
            <tbody>
              {rows.slice(1).map((row, index) => (
                <tr key={index} className="border-t border-seam">
                  {row.map((cell, column) => (
                    <td key={column} className="px-2 py-1 align-top whitespace-pre-wrap [overflow-wrap:anywhere]">
                      {body.times?.includes(column) ? <time dateTime={cell} title={cell} className="whitespace-nowrap">{clockTime(cell)}</time> : cell}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        ) : (
          <div className="px-2 py-1 text-ui-sm break-words whitespace-pre-wrap">{text}</div>
        )}
      </div>
      {scrolls && <p className="text-ui-xs text-muted">Scrolls inside the card. Nothing is cut.</p>}
    </RequestSection>
  )
}

type Row = { label: string; value: string; fact: boolean; dim?: boolean }

/** Facts that fingerprint what the card was made on, a digest, version or instance, which a person compares rather than reads. */
const fingerprints = new Set(['file_sha256', 'files_sha256', 'recipe_sha256', 'linear', 'egress_hosts', 'note', 'variables', 'container', 'generation', 'sandbox_instance'])

function Rows({ rows, label }: { rows: Row[]; label?: string }) {
  if (rows.length === 0) return null
  return (
    <RequestSection label={label}>
      <dl className="flex min-w-0 flex-col gap-1 text-ui-sm">
        {rows.map((row, index) => (
          // Below 480 px a label sits over its value, so neither runs under the other.
          <div key={index} className="flex min-w-0 flex-col @min-[30rem]:flex-row @min-[30rem]:gap-3">
            <dt className="shrink-0 text-muted [overflow-wrap:anywhere] @min-[30rem]:w-36">{row.label}</dt>
            <dd className={cn('min-w-0 flex-1 whitespace-pre-wrap [overflow-wrap:anywhere]', row.fact && 'font-code', row.dim && 'text-muted')}>{row.value}</dd>
          </div>
        ))}
      </dl>
    </RequestSection>
  )
}

/** The label a card writes for what its action does, as a card that ran says it. */
const pastLabels: Record<string, string> = {
  'Frees': 'Freed',
  'Keeps': 'Kept',
  'Sessions it deletes': 'Sessions deleted',
  'Also deletes': 'Also deleted',
  'Files it removes': 'Files removed',
  'Files it commits': 'Files committed',
  'Commits it pushes': 'Commits pushed',
}

/** Whether a line shows the fact already: the same label, with the fact's value as the line's value or as the side a change starts from. */
const shownBy = (fact: { label: string; value: string }, lines: { label: string; value: string }[]) =>
  lines.some((line) => line.label === fact.label && [fact.value, `${fact.value} (unchanged)`].includes(line.value.split(' → ')[0]!))

/**
 * A daily card's content in its order: the input first, then the lines and facts the server read, then the Assistant's reason.
 * A fact a line already shows is left out. While the card waits, its facts follow its lines under Now, and on a card that
 * can no longer run or expired, under When it was made; `before` heads the lines and facts of a card that ran, which the
 * server read before it did.
 */
export function DailyCardBody({ daily, reason, before, waiting, ended }: { daily: DailyCard; reason?: string; before?: boolean; waiting?: boolean; ended?: boolean }) {
  const said = (label: string) => (before ? pastLabels[label] ?? label : label)
  // A browser card names each host it goes to first, above its address and steps.
  const hosts = daily.lines.filter((row) => row.label === 'Host').map((row) => ({ ...row, fact: false }))
  const lines = daily.lines.filter((row) => row.label !== 'Host').map((row) => ({ ...row, label: said(row.label), fact: false }))
  const me = useStore((s) => s.info?.member.id)
  // A fact pins the member's id; the person reads their own as "you".
  const facts = daily.facts.filter((fact) => !shownBy(fact, daily.lines))
    .map((row) => ({ ...row, value: row.name === 'member' && row.value === me ? 'you' : row.value, fact: true, dim: fingerprints.has(row.name) }))
  return (
    <>
      <Rows rows={hosts} />
      {daily.body && <Input body={{ ...daily.body, label: said(daily.body.label) }} />}
      {(waiting || ended) && lines.length > 0 ? (
        <>
          <Rows rows={lines} />
          <Rows rows={facts} label={waiting ? 'Now' : 'When it was made'} />
        </>
      ) : <Rows rows={[...lines, ...facts]} label={before ? 'Before it ran' : undefined} />}
      {reason && (
        <RequestSection>
          <p className="text-ui-sm break-words text-muted"><b className="font-medium text-text">Assistant's reason:</b> {reason}</p>
        </RequestSection>
      )}
    </>
  )
}

/** The line under a daily card's title: the method, the target unless the title names it, and while it waits, its expiry. */
export function DailySource({ method, daily, origin, expires }: { method: string; daily: DailyCard; origin?: string; expires?: string }) {
  const label = daily.title.includes(daily.target.label) ? undefined : daily.target.label
  return (
    // Wraps instead of shrinking: on a narrow card the target label takes its own line below the method.
    <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 gap-y-0.5">
      <Code>{method}</Code>
      {label && <span className="min-w-0 break-words">{label}</span>}
      {origin && <span className="text-ui-xs text-muted">{origin}</span>}
      {expires && <span className="whitespace-nowrap">expires <RelativeTime at={expires} /></span>}
    </span>
  )
}

/** The warnings beside the buttons, each on a tinted band: what an irreversible action loses, and the card's own warning. */
export function DailyWarning({ daily }: { daily: DailyCard }) {
  const lines = [
    daily.lost && { tone: 'bg-state-failed-soft text-state-failed', text: `Cannot be undone: ${daily.lost}` },
    daily.warning && { tone: 'bg-state-warning-soft text-text [&>svg]:text-state-warning', text: daily.warning },
  ].filter(Boolean) as { tone: string; text: string }[]
  return lines.map((line) => (
    <p key={line.text} data-slot="daily-warning" className={cn('flex min-w-0 items-start gap-1.5 rounded-control p-2 text-ui-sm font-medium', line.tone)}>
      <span className="flex h-lh shrink-0 items-center"><TriangleAlert aria-hidden className="size-3.5 shrink-0" /></span>
      <span className="min-w-0 break-words">{line.text}</span>
    </p>
  ))
}

/** On a phone, how many changed lines of the diff are below what is in sight, named with the button that applies them. */
export function DailyLeft({ daily }: { daily: DailyCard }) {
  const ref = useRef<HTMLParagraphElement>(null)
  const [left, setLeft] = useState(0)
  const diff = daily.body?.kind === 'diff'
  useLayoutEffect(() => {
    const element = ref.current
    if (!diff || !element) return
    const count = () => {
      const bar = element.closest('[data-slot="request-footer"]')
      const input = bar?.parentElement?.querySelector('[data-slot="daily-input"]')
      if (!bar || !input) return
      const fold = Math.min(bar.getBoundingClientRect().top, input.getBoundingClientRect().bottom)
      setLeft([...input.querySelectorAll('[data-changed]')].filter((line) => line.getBoundingClientRect().top >= fold - 1).length)
    }
    count()
    const observer = new ResizeObserver(count)
    observer.observe(document.documentElement)
    document.addEventListener('scroll', count, true)
    return () => {
      observer.disconnect()
      document.removeEventListener('scroll', count, true)
    }
  }, [diff])
  if (!diff) return null
  return (
    <p ref={ref} className={cn('text-ui-xs text-muted md:hidden', left === 0 && 'hidden')}>
      {left > 0 && `${plural(left, 'more changed line')} below. Read them before you tap ${daily.confirm ?? 'Approve'}.`}
    </p>
  )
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

/**
 * Sends "Ask again" with the card's title to the Assistant, which makes a new card from the current state; the
 * server marks card id asked again with it, once, on every device.
 */
export async function askAgain(id: string, title: string): Promise<AskedAgain> {
  const err = await sendPrompt(`Ask again: ${title}`, id)
  if (err === undefined) return { sent: true }
  const at = err instanceof ApiError && err.code === codeConflict ? err.data?.asked_again_at : undefined
  return { sent: false, askedAt: typeof at === 'string' ? at : undefined, gone: err instanceof ApiError && err.code === codeNotFound }
}

/** Whether the server took an Ask again, when the card was asked again if it already was, and whether the server no longer keeps it. */
export interface AskedAgain {
  sent: boolean
  askedAt?: string
  gone?: boolean
}

/**
 * A daily card that no longer waits: done, where and when, with its lines as they were before it ran; or it can
 * no longer run or expired, with its input and facts as of when the card was made. Ask again shows only with `onAskAgain`.
 */
export function DailyEndedCard({ card, end, onDismiss, onAskAgain, askedAt }: {
  card: { method: string; daily: DailyCard; created_at: string; reason?: string }
  end: DailyEnd
  onDismiss: () => void
  onAskAgain?: () => Promise<AskedAgain>
  /** When the member asked again for the card, from any device, as the server marked it. */
  askedAt?: string
}) {
  const harness = useStore((s) => s.assistantStatus?.agent ?? '')
  // Ask again sends once: it waits while the prompt is on its way and stays off once the server took it, until the
  // server's mark shows; from then the mark alone decides, so a mark the server releases turns it on again.
  const [asking, setAsking] = useState<'idle' | 'busy' | 'sent' | 'gone'>('idle')
  if (asking === 'sent' && askedAt !== undefined) setAsking('idle')
  // When the server answers that the card was already asked again, beyond the marks the status lists, until the
  // status shows the mark: from then the mark alone decides here too.
  const [answeredAt, setAnsweredAt] = useState<string>()
  if (answeredAt !== undefined && askedAt !== undefined) setAnsweredAt(undefined)
  const asked = askedAt ?? answeredAt
  const drive = card.method === 'daily.drive'
  const daily = drive ? markSent(card.daily, end) : card.daily
  const past = end.state !== 'done'
  // A batch that stopped part way ran its first steps: it did not fail to start.
  const stopped = drive && end.state === 'stale' && end.why.startsWith('Stopped')
  const unconfirmed = drive && end.state === 'stale' && end.why.startsWith('Stop not confirmed:')
  return (
    <RequestCard
      aria-label={daily.title}
      tone={past ? 'ended' : 'done'}
      avatar={<IconTile aria-hidden><AgentGlyph agent={harness} className="size-4" /></IconTile>}
      title={slashed(daily.title)}
      source={<DailySource method={card.method} daily={daily} />}
      meta={stopped ? 'stopped' : unconfirmed ? 'not confirmed' : end.state === 'stale' ? 'can no longer run' : end.state === 'expired' ? 'expired' : undefined}
      footer={(
        <RequestFooter className="static">
          {end.state === 'done' ? (
            <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 text-ui-sm">
              <div className="min-w-0">
                <p className="font-medium text-state-done">{`${end.where ? `Done on ${end.where}` : 'Done'} at ${clockTime(end.at)}`}</p>
                {end.result && <p className="break-words text-muted">{end.result}</p>}
              </div>
              <DailyOpen daily={daily} />
            </div>
          ) : (
            <div className="text-ui-sm break-words">
              {stopped || unconfirmed ? <p className="font-medium">{end.why}</p> : end.state === 'stale' ? (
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
            <RequestActions extras={onAskAgain && asked && <p className="text-ui-sm whitespace-nowrap text-muted">{`Asked again at ${clockTime(asked)}.`}</p>}>
              <RequestAction label="Dismiss" className={dailyAction} onClick={onDismiss} />
              {onAskAgain && (
                <RequestAction
                  label="Ask again"
                  variant="primary"
                  className={dailyAction}
                  disabled={asked !== undefined || asking !== 'idle'}
                  onClick={() => {
                    if (asked !== undefined || asking !== 'idle') return
                    setAsking('busy')
                    void onAskAgain().then((result) => {
                      setAnsweredAt(result.askedAt)
                      setAsking(result.sent ? 'sent' : result.gone ? 'gone' : 'idle')
                    })
                  }}
                />
              )}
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
        <DailyCardBody daily={daily} reason={card.reason} before={!past} ended={past} />
      </div>
    </RequestCard>
  )
}

/** Drive actions whose steps run on a lease that the card's Stop ends. */
const stoppable = new Set(['terminal_steps', 'terminal_stop', 'browser_open', 'browser_steps', 'browser_close'])

/** Whether a running daily.drive call with these params has a Stop. */
export function driveStoppable(method: string, params: unknown): boolean {
  const action = (params as { action?: unknown } | null)?.action
  return method === 'daily.drive' && typeof action === 'string' && stoppable.has(action)
}

/** Tells the store while the element is on screen, and that it is not once it unmounts. */
function useInView(ref: RefObject<HTMLElement | null>, cardID: string) {
  useEffect(() => {
    const element = ref.current
    if (!element || !cardID) return
    const { setDriveStopInView } = useStore.getState()
    const observer = new IntersectionObserver((entries) => setDriveStopInView(cardID, entries.at(-1)?.isIntersecting ?? false))
    observer.observe(element)
    return () => {
      observer.disconnect()
      setDriveStopInView(cardID, false)
    }
  }, [ref, cardID])
}

const none = { current: null }

const stopWords: Record<string, string> = { sent: 'Stopping before the next step.', ended: 'Nothing to stop: the steps already ended.' }

/** Stop steps of card `cardID`: what it says, and the press, which resolves to what it says next and rejects with the server's error. */
export function useDriveStop(cardID: string) {
  const [stop, setStop] = useState<{ state: 'idle' | 'busy' | 'sent' | 'ended' } | { state: 'failed'; error: string }>({ state: 'idle' })
  const press = () => {
    setStop({ state: 'busy' })
    return api.dailyDriveStop(cardID).then(
      ({ stopped }) => {
        const state = stopped ? 'sent' : 'ended'
        setStop({ state })
        return stopWords[state]
      },
      (err: unknown) => {
        setStop({ state: 'failed', error: message(err) })
        throw err
      },
    )
  }
  return { stop, press, status: stopWords[stop.state] ?? 'Running. Stop steps ends the batch before its next step.' }
}

/** A running drive card's status and Stop, which ends the batch of card `cardID` before its next step. `seen` reports whether this Stop is on screen. */
export function DriveStop({ cardID, seen }: { cardID: string; seen?: boolean }) {
  const footer = useRef<HTMLDivElement>(null)
  useInView(seen ? footer : none, cardID)
  const { stop, press, status } = useDriveStop(cardID)
  return (
    <RequestFooter ref={footer}>
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
        <p role="status" className="min-w-0 text-ui-sm break-words text-muted">{status}</p>
        <RequestActions>
          <RequestAction
            label="Stop steps"
            variant="danger"
            className={dailyAction}
            disabled={!cardID || stop.state !== 'idle' && stop.state !== 'failed'}
            onClick={() => void press().catch(() => {})}
          />
        </RequestActions>
      </div>
      {stop.state === 'failed' && <p role="alert" className="text-ui-sm break-words text-state-failed">{stop.error}</p>}
    </RequestFooter>
  )
}

/** A drive card whose batch runs: its steps, and Stop at the card's foot, which stays in sight while the steps scroll. */
export function DailyRunningCard({ card }: { card: AssistantActionRecord & { daily: DailyCard } }) {
  const harness = useStore((s) => s.assistantStatus?.agent ?? '')
  const { daily } = card
  return (
    <RequestCard
      aria-label={daily.title}
      tone="working"
      avatar={<IconTile aria-hidden><AgentGlyph agent={harness} className="size-4" /></IconTile>}
      title={slashed(daily.title)}
      source={<DailySource method={card.method} daily={daily} />}
      meta="running"
      footer={<DriveStop cardID={card.confirmation_id ?? ''} seen />}
    >
      <DailyCardBody daily={daily} />
    </RequestCard>
  )
}
