import { useState } from 'react'
import { Pin, PinOff } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code'
import { HowItWorks } from '@/components/ui/collapsible'
import { FailureCallout } from '@/components/ui/failure-callout'
import { ProgressBar } from '@/components/ui/progress-bar'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Skeleton } from '@/components/ui/skeleton'
import type { MemoryBriefResult, MemoryItem, MemoryKind, MemoryScope } from '@/lib/types'
import { cn } from '@/lib/utils'
import { briefMaxBytes, byteLength, kindLabel, pinBudget, pinCost, superseded } from '@/routes/memory/model'
import type { PinsUsed } from '@/routes/memory/note'
import { kindIcons } from '@/routes/memory/row'
import type { Brief } from '@/routes/memory/use-notes'

export type BriefPin = { id: string; kind?: MemoryKind; whose: string; title: string; scope: MemoryScope; bytes: number }
export type BriefParts = {
  total: number
  frame: number
  workspace: number
  member: number
  recent: number
  rule: string
  pins: BriefPin[]
  sessions: { line: string; bytes: number }[]
  closing: string
}

const pinLine = /^- (\S+) (\w+) \((.*?)\): (.*)$/

/** Splits the server's brief into its parts by the line prefixes `internal/memory/brief.go` writes; the bytes are each line's own. */
export function parseBrief({ text, context }: MemoryBriefResult): BriefParts {
  const parts: BriefParts = { total: byteLength(text), frame: 0, workspace: 0, member: 0, recent: 0, rule: '', pins: [], sessions: [], closing: '' }
  let section: 'head' | 'pins' | 'recent' | 'tail' = 'head'
  const lines = text.split('\n')
  lines.forEach((line, n) => {
    const bytes = byteLength(line) + (n < lines.length - 1 ? 1 : 0)
    if (line === 'Pinned:') section = 'pins'
    else if (/^Recent sessions \(\d+h\):$/.test(line)) section = 'recent'
    else if ((section === 'pins' || section === 'recent') && !line.startsWith('- ')) section = 'tail'
    else if (section === 'pins' && pinLine.test(line)) {
      const [, id, kind, whose, title] = pinLine.exec(line)!
      const scope = context?.pins?.find((pin) => pin.id === id)?.scope ?? (whose === 'yours' ? 'member' : 'workspace')
      parts.pins.push({ id, kind: kind in kindLabel ? (kind as MemoryKind) : undefined, whose, title, scope, bytes })
      parts[scope] += bytes
      return
    } else if (section === 'recent' && line.startsWith('- ')) {
      parts.sessions.push({ line: line.slice(2), bytes })
      parts.recent += bytes
      return
    }
    parts.frame += bytes
    if (section === 'head' && n === 1) parts.rule = line
    if (section === 'tail' && !line.startsWith('</')) parts.closing = line
  })
  return parts
}

/** Bytes each pin budget holds, from the brief's pins at their full cost. */
export function pinsUsed(brief: Brief): PinsUsed | undefined {
  if (brief.kind !== 'ready' || !brief.context) return undefined
  const used = { workspace: 0, member: 0 }
  for (const pin of brief.context.pins ?? []) used[pin.scope] += pinCost(pin.title)
  return used
}

const shares = [
  { key: 'frame', label: 'Frame and headings', fill: 'bg-series-rest' },
  { key: 'workspace', label: 'Pinned for everyone', fill: 'bg-accent' },
  { key: 'member', label: 'Your pins', fill: 'bg-accent/55' },
  { key: 'recent', label: 'Recent sessions', fill: 'bg-series-other' },
] as const

const usage = (bytes: number) => `${bytes.toLocaleString()} of ${briefMaxBytes.toLocaleString()} bytes`

/** The brief's size against its limit, split into its parts, with each pin budget. */
function Budget({ parts, used }: { parts: BriefParts; used?: PinsUsed }) {
  return (
    <section aria-label="Brief size" className="flex flex-col gap-3 rounded-card bg-canvas p-4 shadow-card">
      <div className="flex items-baseline justify-between gap-3">
        <p className="text-ui text-muted tabular-nums">
          <span className="text-title text-text">{parts.total.toLocaleString()}</span>
          {` of ${briefMaxBytes.toLocaleString()} bytes`}
        </p>
        <span className="text-ui-sm text-muted tabular-nums">{`${Math.round((parts.total / briefMaxBytes) * 100)}% used`}</span>
      </div>
      <div role="meter" aria-label="Team brief size" aria-valuemin={0} aria-valuemax={briefMaxBytes} aria-valuenow={parts.total} aria-valuetext={usage(parts.total)}
        className="flex h-1.5 gap-0.5 overflow-hidden rounded-full bg-chrome">
        {shares.map(({ key, fill }) => parts[key] > 0 && <span key={key} className={cn('h-full', fill)} style={{ width: `${(parts[key] / briefMaxBytes) * 100}%` }} />)}
      </div>
      <dl className="grid grid-cols-[repeat(auto-fit,minmax(8.5rem,1fr))] gap-x-4 gap-y-2">
        {shares.map(({ key, label, fill }) => (
          <div key={key} className="flex min-w-0 flex-col">
            <dt className="flex items-center gap-1.5 text-ui-sm text-muted"><span aria-hidden className={cn('size-2 shrink-0 rounded-xs', fill)} />{label}</dt>
            <dd className="text-ui-sm font-medium text-text tabular-nums">{parts[key].toLocaleString()}</dd>
            {used && (key === 'workspace' || key === 'member') && (
              <dd className="text-ui-xs text-muted tabular-nums">{`budget ${used[key].toLocaleString()} of ${pinBudget[key].toLocaleString()}`}</dd>
            )}
          </div>
        ))}
      </dl>
      <p className="text-ui-sm text-muted">A pin counts against its budget as its title plus 64 bytes.</p>
    </section>
  )
}

/**
 * The Next session view: the brief's budget, then the brief readable, or as
 * its exact text byte for byte. With Knowledge on, sessions get the
 * knowledge context instead, so it is the team brief.
 */
export function BriefView({ brief, knowledge, canWrite, pinner, onOpen, onUnpin, onRetry }: {
  brief: Brief
  knowledge: boolean
  canWrite: boolean
  /** "you" for a pin of yours; the brief itself names every pinner. */
  pinner: (id: string) => string | undefined
  onOpen: (id: string) => void
  onUnpin: (id: string) => void
  onRetry: () => void
}) {
  const [exact, setExact] = useState(false)
  if (brief.kind === 'loading') {
    return (
      <div role="status" aria-label="Loading the brief" className="flex flex-col gap-3 pt-2">
        <Skeleton className="h-36 rounded-card" />
        <Skeleton className="h-64 rounded-card" />
      </div>
    )
  }
  if (brief.kind === 'failed') return <FailureCallout error={brief.message} onRetry={onRetry} />
  const parts = parseBrief(brief)
  return (
    <div className="flex min-w-0 flex-col gap-4">
      <div className="flex min-w-0 items-center gap-x-3 gap-y-2 max-md:flex-col max-md:items-start">
        <RadioPills aria-label="Show the brief" value={exact ? 'exact' : 'readable'} onValueChange={(value) => setExact(value === 'exact')}>
          <RadioPillsItem value="readable">Readable</RadioPillsItem>
          <RadioPillsItem value="exact">Exact text</RadioPillsItem>
        </RadioPills>
        <p className="min-w-0 truncate text-ui-sm text-muted">
          {knowledge ? 'Sessions receive knowledge context instead of this team brief.' : 'What your new sessions are told at launch.'}
        </p>
      </div>
      {!brief.text ? (
        <p className="text-ui text-muted">Empty: nothing is pinned, no session finished in the last 48 hours and there are no notes.</p>
      ) : (
        <>
          {brief.context && <Budget parts={parts} used={pinsUsed(brief)} />}
          {exact || !brief.context ? (
            <section aria-label="Brief" className="flex flex-col gap-2">
              {!brief.context && <p className="text-ui-sm text-muted">This server only provides the full brief.</p>}
              <CodeBlock className="break-words whitespace-pre-wrap">{brief.text}</CodeBlock>
            </section>
          ) : (
            <section aria-label="Brief" className="flex flex-col gap-4 rounded-card bg-canvas p-4 shadow-card">
              <p className="text-ui-sm text-muted">{parts.rule}</p>
              <div className="flex flex-col gap-1 border-t border-seam pt-3">
                <h3 className="flex items-baseline gap-1.5 text-ui font-medium text-text">Pinned <span className="text-ui-sm font-normal text-muted tabular-nums">{parts.pins.length}</span></h3>
                {parts.pins.length === 0 && <p className="text-ui-sm text-muted">No pins in this brief.</p>}
                <ul className="flex flex-col">
                  {parts.pins.map((pin) => {
                    const Icon = pin.kind ? kindIcons[pin.kind] : Pin
                    return (
                      <li key={pin.id} className="group/pin flex h-(--row-height) min-w-0 items-center gap-2 rounded-control px-1.5 hover:bg-hover">
                        <Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
                        <Button variant="quiet" className="block min-w-0 flex-1 truncate text-left text-text" onClick={() => onOpen(pin.id)}>{pin.title}</Button>
                        <span className="shrink-0 text-ui-sm text-muted">{pin.scope === 'member' ? 'Only your sessions' : `Pinned by ${pinner(pin.id) ?? pin.whose}`}</span>
                        <span className="w-12 shrink-0 text-right text-ui-sm text-icon-faint tabular-nums">{`${pin.bytes} B`}</span>
                        {canWrite && <Button variant="ghost" size="icon-sm" label={`Unpin ${pin.title}`} onClick={() => onUnpin(pin.id)}><PinOff /></Button>}
                      </li>
                    )
                  })}
                </ul>
              </div>
              <div className="flex flex-col gap-1 border-t border-seam pt-3">
                <h3 className="flex items-baseline gap-1.5 text-ui font-medium text-text">Recent sessions <span className="text-ui-sm font-normal text-muted">last 48 hours, up to 5</span></h3>
                {parts.sessions.length === 0 && <p className="text-ui-sm text-muted">No sessions in this brief.</p>}
                <ul className="flex flex-col gap-1">
                  {parts.sessions.map(({ line, bytes }, n) => (
                    <li key={n} className="flex min-w-0 items-baseline gap-2 px-1.5 py-1 text-ui-sm text-text">
                      <span className="min-w-0 flex-1 break-words">{line}</span>
                      <span className="w-12 shrink-0 text-right text-icon-faint tabular-nums">{`${bytes} B`}</span>
                    </li>
                  ))}
                </ul>
              </div>
              {parts.closing && <p className="border-t border-seam pt-3 text-ui-sm break-words text-muted">{parts.closing}</p>}
            </section>
          )}
        </>
      )}
    </div>
  )
}

/** The side panel while no note is open: what the next session gets, by part, and its pins. */
export function BriefSummary({ brief, knowledge, hidden, onOpen, onShow, onRetry }: {
  brief: Brief
  knowledge: boolean
  hidden: ReadonlySet<string>
  onOpen: (id: string) => void
  onShow: () => void
  onRetry: () => void
}) {
  const ready = brief.kind === 'ready' ? brief : null
  const size = ready ? byteLength(ready.text) : 0
  const groups = [
    { scope: 'workspace', label: 'Workspace pins' },
    { scope: 'member', label: 'Your pins' },
  ] as const
  return (
    <section aria-label={knowledge ? 'Team brief' : 'Next session'} className="flex min-w-0 flex-col gap-4 p-4">
      <header className="flex flex-col gap-1">
        <h3 className="text-title text-text">{knowledge ? 'Team brief' : 'Next session'}</h3>
        <p className="text-ui-sm text-muted">{knowledge ? 'Sessions receive knowledge context instead of this team brief.' : 'What your session receives at launch.'}</p>
      </header>
      {brief.kind === 'loading' && <Skeleton role="status" aria-label="Loading the brief" className="h-24 rounded-card" />}
      {brief.kind === 'failed' && <FailureCallout error={brief.message} onRetry={onRetry} />}
      {ready && (
        <>
          <div className="flex flex-col gap-1.5">
            <div className="flex items-baseline justify-between gap-2 text-ui-sm">
              <span className="text-muted">Brief size</span>
              <span className="tabular-nums"><span className="font-medium text-text">{size.toLocaleString()}</span><span className="text-muted">{` of ${briefMaxBytes.toLocaleString()} bytes`}</span></span>
            </div>
            <ProgressBar role="meter" aria-label="Team brief size" aria-valuetext={usage(size)} value={size} max={briefMaxBytes} className="h-1.5" />
          </div>
          {!ready.text ? (
            <p className="text-ui-sm text-muted">The brief is empty. Pin a note to include its title.</p>
          ) : !ready.context ? (
            <p className="text-ui-sm text-muted">This server only provides the full brief. Open it to see what’s included.</p>
          ) : (
            <>
              {groups.map(({ scope, label }) => {
                const pins = ready.context?.pins?.filter((pin) => pin.scope === scope && !hidden.has(pin.id)) ?? []
                return (
                  <section key={scope} aria-label={label} className="flex flex-col gap-0.5 border-t border-seam pt-3">
                    <h4 className="flex items-baseline justify-between pb-1 text-ui-sm font-medium text-text">{label}<span className="font-normal text-muted tabular-nums">{pins.length}</span></h4>
                    {pins.length === 0 && <p className="text-ui-sm text-muted">No pins in this brief.</p>}
                    {pins.map(({ id, title }) => (
                      <Button key={id} variant="ghost" size="sm" className="-mx-1.5 justify-start gap-2 px-1.5 font-normal text-text" aria-label={`Open pin from team brief (${label}): ${title}`} onClick={() => onOpen(id)}>
                        <Pin aria-hidden className="fill-current text-icon-faint" />
                        <span className="min-w-0 truncate">{title}</span>
                      </Button>
                    ))}
                  </section>
                )
              })}
              <section aria-label="Recent sessions" className="flex flex-col gap-1 border-t border-seam pt-3">
                <h4 className="pb-1 text-ui-sm font-medium text-text">Recent sessions</h4>
                {(ready.context.recent ?? []).length === 0 && <p className="text-ui-sm text-muted">No sessions in this brief.</p>}
                <ul className="flex flex-col gap-1.5 text-ui-sm text-muted">
                  {(ready.context.recent ?? []).map((line, n) => <li key={n} className="break-words">{line}</li>)}
                </ul>
              </section>
            </>
          )}
          <Button variant="secondary" size="sm" className="self-start" onClick={onShow}>Open the brief</Button>
        </>
      )}
    </section>
  )
}

/** The side panel of Next session: notes not pinned yet, newest first, with what each pin would cost. */
export function ShapeBrief({ items, brief, canWrite, onOpen, onPin }: {
  items: MemoryItem[]
  brief: Brief
  canWrite: boolean
  onOpen: (item: MemoryItem) => void
  onPin: (item: MemoryItem) => Promise<void>
}) {
  const used = pinsUsed(brief)
  const left = used && pinBudget.workspace - used.workspace
  const candidates = items.filter((item) => !item.pinned_at && !superseded(item) && item.scope === 'workspace')
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
  return (
    <section aria-label="Shape the brief" className="flex min-w-0 flex-col gap-4 p-4">
      <header className="flex flex-col gap-1">
        <h3 className="text-title text-text">Shape the brief</h3>
        <p className="text-ui-sm text-muted">Pinned titles go into every new session&apos;s brief.</p>
      </header>
      <div className="flex flex-col gap-1">
        <h4 className="flex items-baseline gap-1.5 text-ui-sm font-medium text-text">
          Not pinned yet
          {left !== undefined && <span className="font-normal text-muted tabular-nums">{`${left.toLocaleString()} bytes left`}</span>}
        </h4>
        {candidates.length === 0 && <p className="text-ui-sm text-muted">Every note is pinned or superseded.</p>}
        <ul className="flex flex-col">
          {candidates.map((item) => {
            const Icon = kindIcons[item.kind]
            const cost = pinCost(item.title)
            return (
              <li key={item.id} className="flex min-w-0 items-center gap-2 rounded-control py-1 pr-0.5 pl-1.5 hover:bg-hover">
                <Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
                <Button variant="quiet" className="flex min-w-0 flex-1 flex-col items-start gap-0 text-left" onClick={() => onOpen(item)}>
                  <span className="max-w-full truncate text-text">{item.title}</span>
                  <span className="text-ui-sm text-muted tabular-nums">{`${kindLabel[item.kind]} / +${cost} B`}</span>
                </Button>
                {canWrite && (
                  <Button variant="ghost" size="icon-sm" label={left !== undefined && cost > left ? `Pin ${item.title}: over the budget` : `Pin ${item.title}`} onClick={() => void onPin(item)}>
                    <Pin />
                  </Button>
                )}
              </li>
            )
          })}
        </ul>
      </div>
      <HowItWorks>
        <p>A pin over its budget is refused. Workspace pins share 1,024 bytes; each member has 512 for their own.</p>
        <p>When the brief would pass 3,072 bytes, the oldest session lines go first.</p>
        <p>With no pins, recent sessions or notes, there is no brief.</p>
      </HowItWorks>
    </section>
  )
}
