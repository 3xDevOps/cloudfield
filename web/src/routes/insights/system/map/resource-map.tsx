import { useState, type CSSProperties } from 'react'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Tooltip } from '@/components/ui/tooltip'
import type { Api } from '@/lib/api'
import { useDelayed, useElementSize } from '@/lib/hooks'
import { runLabel } from '@/lib/status'
import type { ResourceMapPart, ResourceMapSession } from '@/lib/types'
import { cn } from '@/lib/utils'
import { Section } from '@/routes/insights/sections'
import { squarify, type Rect } from '@/routes/insights/system/map/layout'
import {
  amountText,
  mapMetrics,
  mapParts,
  mapView,
  missingText,
  partName,
  reasonText,
  shareText,
  stateText,
  summaryText,
  type MapEntry,
  type MapMetric,
  type MapView,
} from '@/routes/insights/system/map/model'
import { useResourceMap } from '@/routes/insights/system/map/use-resource-map'
import { useNames } from '@/routes/insights/system/names'
import { useStore } from '@/store'

const freeTone = 'border-dashed border-control text-muted'
const partTone: Record<ResourceMapPart['kind'], string> = { helper: 'bg-accent-soft', parent: 'bg-raised', shared: 'bg-canvas' }

function tone(session: ResourceMapSession): string {
  if (session.kind !== 'session') return 'bg-hover-chrome text-muted'
  return session.state === 'awake' ? 'bg-chrome' : 'bg-state-paused-soft'
}

/** What an entry is called. A session the caller may not open is named by its owner at most, never by its title. */
function useEntryNames() {
  const names = useNames()
  return {
    name: (session: ResourceMapSession): string => {
      if (session.kind === 'hidden') return session.owner_id ? `A session of ${names.member(session.owner_id)}` : 'A session you cannot open'
      if (session.kind === 'spare') return 'Spare session VM'
      if (session.kind === 'other') return 'Other session VMs'
      const run = session.run_id ? names.runs[session.run_id] : undefined
      return run ? runLabel(run) : session.title || 'Untitled session'
    },
    detail: (session: ResourceMapSession): string =>
      session.kind === 'session' ? [session.owner_id ? names.member(session.owner_id) : '', stateText(session)].filter(Boolean).join(' · ') : '',
  }
}

function place(rect: Rect): CSSProperties {
  return { left: rect.x + 1, top: rect.y + 1, width: Math.max(0, rect.w - 2), height: Math.max(0, rect.h - 2) }
}

function Labels({ rect, name, detail, amount }: { rect: Rect; name: string; detail?: string; amount: string }) {
  if (rect.w < 64 || rect.h < 28) return null
  return (
    <span className="flex min-w-0 flex-col px-1.5 py-1 text-left">
      <span className="truncate text-ui-sm font-medium">{name}</span>
      {rect.h >= 46 && <span className="truncate text-ui-xs text-muted tabular-nums">{amount}</span>}
      {detail && rect.h >= 64 && rect.w >= 96 && <span className="truncate text-ui-xs text-muted">{detail}</span>}
    </span>
  )
}

const partsHead = 52

function Treemap({ view, metric }: { view: MapView; metric: MapMetric }) {
  const [ref, size] = useElementSize<HTMLDivElement>()
  const names = useEntryNames()
  const navigate = useStore((s) => s.navigate)
  const height = size.width > 0 && size.width < 480 ? 420 : 340
  const free = view.over ? 0 : (view.total.free ?? 0)
  const items: { item: MapEntry | 'free'; value: number }[] = view.drawn.map((entry) => ({ item: entry, value: entry.amount.value! }))
  if (free > 0) items.push({ item: 'free', value: free })
  const placed = squarify(items, { x: 0, y: 0, w: size.width, h: height })
  return (
    <div ref={ref} aria-hidden className="relative w-full overflow-hidden" style={{ height }}>
      {placed.map(({ item, rect }) => {
        if (item === 'free') {
          const amount = `${amountText(metric, free)} · ${shareText(free, view.box)}`
          return (
            <Tooltip key="free" content={`Free · ${amount}`}>
              <div className={cn('absolute overflow-hidden rounded-control border', freeTone)} style={place(rect)}>
                <Labels rect={rect} name="Free" amount={amount} />
              </div>
            </Tooltip>
          )
        }
        const { session } = item
        const value = item.amount.value!
        const name = names.name(session)
        const detail = names.detail(session)
        const amount = `${amountText(metric, value)} · ${shareText(value, view.box)}`
        const parts = rect.w >= 140 && rect.h >= 110 ? mapParts(session, metric) : []
        const inner = squarify(parts.map((p) => ({ item: p, value: p.value })), { x: 3, y: partsHead, w: rect.w - 8, h: rect.h - partsHead - 5 })
        const open = session.run_id ? () => navigate('run', { runId: session.run_id! }) : undefined
        return (
          <Tooltip key={item.key} content={[name, detail, amount].filter(Boolean).join(' · ')}>
            <div
              data-kind={session.kind}
              onClick={open}
              className={cn('absolute overflow-hidden rounded-control border border-seam', tone(session), open && 'cursor-pointer hover:border-control')}
              style={place(rect)}
            >
              <Labels rect={parts.length > 0 ? { ...rect, h: partsHead } : rect} name={name} detail={detail} amount={amount} />
              {inner.map(({ item: p, rect: r }) => (
                <div key={`${p.part.kind}-${p.part.run_id ?? partName(p.part)}`} className={cn('absolute overflow-hidden rounded-chip border border-seam', partTone[p.part.kind])} style={place(r)}>
                  <Labels rect={r} name={partName(p.part)} amount={amountText(metric, p.value)} />
                </div>
              ))}
            </div>
          </Tooltip>
        )
      })}
    </div>
  )
}

function Swatch({ className }: { className: string }) {
  return <span aria-hidden className={cn('size-2.5 shrink-0 rounded-[3px] border border-seam', className)} />
}

function Row({ swatch, name, detail, amount, share, open }: { swatch: string; name: string; detail?: string; amount: string; share?: string; open?: () => void }) {
  return (
    <div className="flex min-w-0 items-center gap-2 py-1.5">
      <Swatch className={swatch} />
      <div className="flex min-w-0 flex-1 flex-col">
        {open ? (
          <Button variant="link" onClick={open} className="min-w-0 justify-start text-ui text-text">
            <span className="truncate">{name}</span>
          </Button>
        ) : (
          <span className="truncate text-ui">{name}</span>
        )}
        {detail && <span className="truncate text-ui-sm text-muted">{detail}</span>}
      </div>
      <span className="shrink-0 text-ui-sm text-muted tabular-nums">{amount}</span>
      <span className="w-12 shrink-0 text-right text-ui-sm tabular-nums">{share}</span>
    </div>
  )
}

function Rows({ view, metric }: { view: MapView; metric: MapMetric }) {
  const names = useEntryNames()
  const navigate = useStore((s) => s.navigate)
  const label = mapMetrics.find((m) => m.id === metric)!.label
  const free = view.over ? undefined : view.total.free
  return (
    <ul aria-label={`Session VMs by ${label}`} className="flex min-w-0 flex-col divide-y divide-seam">
      {[...view.drawn, ...view.idle, ...view.missing].map((entry) => {
        const { session } = entry
        const value = entry.amount.value
        const name = names.name(session)
        const parts = mapParts(session, metric)
        return (
          <li key={entry.key} className="min-w-0">
            <Row
              swatch={tone(session)}
              name={name}
              detail={names.detail(session)}
              amount={value === undefined ? reasonText(entry.amount) : amountText(metric, value)}
              share={value === undefined ? undefined : shareText(value, view.box)}
              open={session.run_id ? () => navigate('run', { runId: session.run_id! }) : undefined}
            />
            {parts.length > 0 && (
              <ul aria-label={`Inside ${name}`} className="flex min-w-0 flex-col pb-1 pl-4.5">
                {parts.map(({ part, value: used }) => (
                  <li key={`${part.kind}-${part.run_id ?? partName(part)}`} className="min-w-0">
                    <Row swatch={partTone[part.kind]} name={partName(part)} amount={amountText(metric, used)} share={shareText(used, view.box)} />
                  </li>
                ))}
              </ul>
            )}
          </li>
        )
      })}
      {free !== undefined && (
        <li className="min-w-0">
          <Row swatch={freeTone} name="Free" amount={amountText(metric, free)} share={shareText(free, view.box)} />
        </li>
      )}
    </ul>
  )
}

export function ResourceMapSection({ client }: { client: Api }) {
  const connection = useStore((s) => s.connection)
  const { result, error } = useResourceMap(client, connection)
  const [metric, setMetric] = useState<MapMetric>('memory')
  const reading = useDelayed(!result && !error)
  const view = result && mapView(result, metric)
  return (
    <Section title="Resource map">
      <div className="flex min-w-0 flex-col gap-3 rounded-panel border border-seam p-3 sm:p-4">
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <Tabs value={metric} onValueChange={(value) => setMetric(value as MapMetric)}>
            <TabsList look="segmented" aria-label="Resource">
              {mapMetrics.map((m) => <TabsTrigger key={m.id} value={m.id}>{m.label}</TabsTrigger>)}
            </TabsList>
          </Tabs>
          {view && <p role="status" className="min-w-0 text-ui-sm tabular-nums">{summaryText(view, metric)}</p>}
        </div>
        {error && <p role="alert" className="whitespace-pre-wrap break-words text-ui-sm text-state-failed">{error}</p>}
        {reading && (
          <>
            <span role="status" className="sr-only">Reading the resource map…</span>
            <Skeleton className="h-80 rounded-control" />
          </>
        )}
        {result && view && (
          <div className={cn('flex min-w-0 flex-col gap-3', error && 'opacity-60')}>
            {result.sessions.length === 0 ? (
              <p className="text-ui text-muted">No session has a sandbox.</p>
            ) : (
              <>
                {view.drawn.length > 0 ? <Treemap view={view} metric={metric} /> : <p className="text-ui text-muted">No session VM has an amount to draw.</p>}
                <p className="text-ui-sm text-muted">{mapMetrics.find((m) => m.id === metric)!.caption}</p>
                {view.missing.length > 0 && <p className="text-ui-sm text-muted">{missingText(view.missing.length)}</p>}
                <Rows view={view} metric={metric} />
              </>
            )}
          </div>
        )}
      </div>
    </Section>
  )
}
