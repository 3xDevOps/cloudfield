import { useEffect, useMemo, useRef, useState } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger, HowItWorks } from '@/components/ui/collapsible'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { ProgressBar } from '@/components/ui/progress-bar'
import { Tooltip } from '@/components/ui/tooltip'
import { formatBytes, nearDiskLimit } from '@/lib/format'
import { coarsePointer, useElementSize, useMediaQuery } from '@/lib/hooks'
import type { DiskSession } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { Swatch } from '@/routes/insights/activity-chart'
import { plural } from '@/routes/insights/model'
import { Panel } from '@/routes/insights/sections'
import { squarifyFolding, type Rect } from '@/routes/insights/system/map/layout'
import { useNames } from '@/routes/insights/system/names'
import { PointTip, usePoints, useRunFacts } from '@/routes/insights/system/points'
import { useStore } from '@/store'
import { useHeldRuns } from '@/store/run-history'

const hatch = '[background-image:repeating-linear-gradient(135deg,color-mix(in_srgb,var(--series-7)_16%,transparent)_0_2px,transparent_2px_7px)]'
const tones = {
  sandbox: { label: 'Sandbox', fill: 'bg-series-1/(--tone-strong)' },
  near: { label: 'Near its limit (80% or more)', fill: 'bg-state-warning/(--tone-strong)' },
  kept: { label: 'Checkout, sandbox removed', fill: `bg-series-7/(--tone-ring) ${hatch}` },
}

const amount = (bytes: number) => formatBytes(bytes, bytes >= 1024 ** 3 / 10)
const toneOf = (session: DiskSession): keyof typeof tones => (session.kept ? 'kept' : nearDiskLimit(session.bytes, session.limit_bytes) ? 'near' : 'sandbox')

function sizeText(session: DiskSession): string {
  return `${amount(session.bytes)}${session.kept ? ' checkout, sandbox removed' : session.limit_bytes ? ` of ${formatBytes(session.limit_bytes, true)}` : ''}`
}

const place = (rect: Rect) => ({ left: rect.x + 1, top: rect.y + 1, width: rect.w - 2, height: rect.h - 2 })
const tile = cn(focusRingInset, 'absolute flex flex-col items-start justify-start overflow-hidden rounded-chip px-1.5 py-1 text-left text-ui-sm text-text ring-inset hover:ring-1 hover:ring-text aria-pressed:ring-2 aria-pressed:ring-accent')

export function DiskSessions({ sessions }: { sessions: DiskSession[] }) {
  const names = useNames()
  const facts = useRunFacts()
  const navigate = useStore((s) => s.navigate)
  const [ref, { width }] = useElementSize<HTMLDivElement>()
  const min = useMediaQuery(coarsePointer) ? 44 : 28
  const [open, setOpen] = useState(false)
  const [onlySmall, setOnlySmall] = useState(false)
  // Room for twice the least area a tile may take, so many sessions of one size still get their own.
  const height = sessions.length <= 3 ? 160 : Math.min(600, Math.max(340, Math.ceil((sessions.length * min * min * 2) / Math.max(width, 1))))
  const map = useMemo(
    () => squarifyFolding(sessions.map((s) => ({ item: s, value: s.bytes })), { x: 0, y: 0, w: width, h: height }, min),
    [sessions, width, height, min],
  )
  const small = onlySmall && map.folded.length > 0
  const listed = small ? map.folded : sessions
  // Only what is on screen: a session read here also joins the sidebar.
  useHeldRuns([...map.placed.map((p) => p.item), ...(open ? listed : [])].map((s) => s.run_id))
  const smaller = plural(map.folded.length, 'smaller session')
  const foldedSize = amount(map.folded.reduce((sum, s) => sum + s.bytes, 0))
  const foldedNear = map.folded.filter((s) => toneOf(s) === 'near').length
  const nearText = foldedNear > 0 && `${foldedNear} near ${foldedNear === 1 ? 'its' : 'their'} limit`
  const points = usePoints()
  const list = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (small) list.current?.scrollIntoView({ block: 'nearest' })
  }, [small])
  const name = (id: string) => names.owner('run', id) ?? id
  const total = sessions.reduce((sum, s) => sum + s.bytes, 0)
  const shown = new Set(map.placed.map((p) => toneOf(p.item)))

  return (
    <Panel
      level="h3"
      title="Sessions by size"
      note="The disk each session holds, at the last measure."
    >
      {sessions.length === 0 ? (
        <p className="text-ui text-muted">No session holds disk.</p>
      ) : (
        <>
          <p className="flex flex-wrap items-baseline gap-x-2">
            <span className="text-stat tabular-nums">{amount(total)}</span>
            <span className="text-ui text-muted">in {plural(sessions.length, 'session')}</span>
          </p>
          <div ref={ref} role="group" aria-label="Map of sessions by size" {...points} className="relative w-full overflow-hidden" style={{ height }}>
            {map.placed.map(({ item: session, rect }, i) => {
              const tone = toneOf(session)
              const title = name(session.run_id)
              const size = sizeText(session)
              const lines = [facts(session.run_id), size, tone === 'near' && 'Near its limit']
              const words = rect.w >= 80 && rect.h >= 24
              return (
                <Tooltip key={session.run_id} content={<PointTip name={title} lines={lines} />}>
                  <button
                    type="button"
                    data-point={session.run_id}
                    tabIndex={i === 0 ? 0 : -1}
                    aria-label={[title, ...lines].filter(Boolean).join(', ')}
                    onClick={() => navigate('run', { runId: session.run_id })}
                    className={cn(tile, tones[tone].fill)}
                    style={place(rect)}
                  >
                    <span className="flex max-w-full items-start gap-1">
                      {tone === 'near' && <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0 text-state-warning" />}
                      {words && <span className={cn('min-w-0 font-medium', rect.h >= 96 ? 'line-clamp-3 wrap-anywhere' : 'truncate')}>{title}</span>}
                    </span>
                    {rect.w >= 60 && rect.h >= 44 && <span className="text-ui-xs whitespace-nowrap tabular-nums">{amount(session.bytes)}</span>}
                  </button>
                </Tooltip>
              )
            })}
            {map.foldedRect && (
              <Tooltip content={<PointTip name={smaller} lines={[foldedSize, nearText, 'Show them in the list']} />}>
                <button
                  type="button"
                  data-point="smaller"
                  tabIndex={map.placed.length === 0 ? 0 : -1}
                  aria-label={`${[smaller, foldedSize, nearText].filter(Boolean).join(', ')}. Show them in the list`}
                  aria-pressed={small}
                  onClick={() => {
                    setOnlySmall(!small)
                    if (!small) setOpen(true)
                  }}
                  className={cn(tile, 'bg-series-rest')}
                  style={place(map.foldedRect)}
                >
                  <span className="max-w-full truncate font-medium tabular-nums">{map.foldedRect.w >= 150 ? smaller : map.folded.length}</span>
                  <span className="max-w-full truncate text-ui-xs tabular-nums">{map.foldedRect.w >= 150 ? foldedSize : 'smaller'}</span>
                  {foldedNear > 0 && (
                    <span className="flex max-w-full items-center gap-1 text-ui-xs tabular-nums">
                      <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" />
                      <span className="truncate">{map.foldedRect.w >= 150 ? nearText : foldedNear}</span>
                    </span>
                  )}
                </button>
              </Tooltip>
            )}
          </div>
          <ul aria-label="Key" className="flex flex-wrap gap-x-3 gap-y-1 text-ui-sm text-muted">
            {(['sandbox', 'near', 'kept'] as const).filter((t) => shown.has(t)).map((t) => (
              <li key={t} className="flex items-center gap-1.5"><Swatch fill={tones[t].fill} />{tones[t].label}</li>
            ))}
            {map.folded.length > 0 && <li className="flex items-center gap-1.5"><Swatch fill="bg-series-rest" />Smaller sessions, not to scale</li>}
          </ul>
          <Collapsible
            ref={list}
            open={open}
            onOpenChange={(next) => {
              setOpen(next)
              if (!next) setOnlySmall(false)
            }}
            className="scroll-mb-92"
          >
            <div className="flex min-w-0 flex-wrap items-center gap-x-2">
              <CollapsibleTrigger className="w-auto text-ui-sm">{small ? smaller : `All ${plural(sessions.length, 'session')}`}</CollapsibleTrigger>
              {small && <Button variant="quiet" size="sm" onClick={() => setOnlySmall(false)}>Show all</Button>}
            </div>
            <CollapsibleContent>
              <InsetList aria-label="Sessions by size" className="mt-2 max-h-80 overflow-y-auto">
                {listed.map((session) => {
                  const near = nearDiskLimit(session.bytes, session.limit_bytes)
                  return (
                    <InsetListItem key={session.run_id} className="text-ui-sm text-muted" onOpen={() => navigate('run', { runId: session.run_id })}>
                      <span className="min-w-0 flex-1 break-words text-ui text-text">{name(session.run_id)}</span>
                      {session.limit_bytes && !session.kept ? (
                        <ProgressBar value={session.bytes} max={session.limit_bytes} className="hidden w-30 shrink-0 @min-[36rem]/insights:block" fillClassName={near ? 'bg-state-warning' : undefined} />
                      ) : null}
                      <span className={cn('flex shrink-0 items-center gap-1.5 tabular-nums', near ? 'text-state-warning' : 'text-text')}>
                        {near && <TriangleAlert aria-hidden className="size-3.5 shrink-0" />}
                        <span>{sizeText(session)}</span>
                      </span>
                    </InsetListItem>
                  )
                })}
              </InsetList>
            </CollapsibleContent>
          </Collapsible>
          <HowItWorks>
            <p>
              A session holds its sandbox, or the checkout kept for a session with no sandbox. A VM sandbox&apos;s writes fail at its limit until files are deleted.
            </p>
          </HowItWorks>
        </>
      )}
    </Panel>
  )
}
