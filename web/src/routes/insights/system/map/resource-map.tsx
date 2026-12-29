import { useState, type CSSProperties, type ReactNode } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import type { Api } from '@/lib/api'
import { useDelayed, useElementSize } from '@/lib/hooks'
import type { ResourceMapPart, ResourceMapSession } from '@/lib/types'
import { cn } from '@/lib/utils'
import { Section } from '@/routes/insights/sections'
import { squarify, type Rect } from '@/routes/insights/system/map/layout'
import {
  amountText,
  freeText,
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

const freeTone = 'border border-dashed border-control text-muted'
const closedTone = 'border border-control text-muted'
const awakeTone = 'border border-series-1 bg-hover'
const asleepTone = `${awakeTone} [background-image:repeating-linear-gradient(135deg,color-mix(in_srgb,var(--text-muted)_22%,transparent)_0_2px,transparent_2px_7px)]`
const partTone: Record<ResourceMapPart['kind'], string> = { helper: 'bg-accent/30', parent: 'bg-state-working/30', shared: 'bg-series-rest' }

function tone(session: ResourceMapSession): string {
  if (session.kind !== 'session') return closedTone
  return session.state === 'awake' ? awakeTone : asleepTone
}

/**
 * What an entry is called. A session the caller may not open is named by its owner at most, never by its title. `short`
 * is the name on its tile.
 */
function useEntryNames() {
  const names = useNames()
  return {
    name: (session: ResourceMapSession, short = false): string => {
      if (session.kind === 'hidden') {
        if (session.owner_id) return `${short ? 'Session' : 'A session'} of ${names.member(session.owner_id)}`
        return short ? 'Cannot open' : 'A session you cannot open'
      }
      if (session.kind === 'spare') return 'Spare session VM'
      if (session.kind === 'other') return 'Other session VMs'
      return session.title || 'Untitled session'
    },
    detail: (session: ResourceMapSession): string =>
      session.kind === 'session' ? [session.owner_id ? names.member(session.owner_id) : '', stateText(session)].filter(Boolean).join(' · ') : '',
  }
}

function place(rect: Rect): CSSProperties {
  return { left: rect.x + 1, top: rect.y + 1, width: Math.max(0, rect.w - 2), height: Math.max(0, rect.h - 2) }
}

// A figure is drawn whole or not at all: 7px a character is the widest a tabular digit gets at this size.
const fits = (text: string, width: number) => text.length * 7 + 14 <= width
const named = (rect: Rect) => rect.w >= 48 && rect.h >= 22

function Marks({ session }: { session: ResourceMapSession }) {
  return (
    <>
      {session.state && session.state !== 'awake' && <Badge tone="paused">Asleep</Badge>}
      {session.frozen && <Badge tone="paused">Frozen</Badge>}
    </>
  )
}

const partsHead = 66

function Labels({ rect, name, amount, share, detail, marks }: { rect: Rect; name: string; amount: string; share?: string; detail?: ReactNode; marks?: ReactNode }) {
  if (!named(rect)) return null
  const whole = share ? `${amount} · ${share}` : amount
  const figure = rect.h < 40 ? '' : fits(whole, rect.w) ? whole : fits(amount, rect.w) ? amount : ''
  return (
    <span className="flex min-w-0 flex-col px-1.5 py-1 text-left">
      <span className="flex min-w-0 items-center gap-1.5">
        <span className="truncate text-ui-sm font-medium">{name}</span>
        {rect.w >= 200 && marks}
      </span>
      {figure && <span className="text-ui-xs whitespace-nowrap text-text tabular-nums">{figure}</span>}
      {detail && figure && rect.h >= partsHead && rect.w >= 96 && <span className="truncate text-ui-xs text-muted">{detail}</span>}
    </span>
  )
}

const mapHeight = (width: number) => (width > 0 && width < 480 ? 360 : 340)

/** A session's parts inside its tile, or none where the map is narrow or a part would be too small to name. */
function partTiles(session: ResourceMapSession, metric: MapMetric, rect: Rect, width: number) {
  if (width < 600 || rect.w < 160 || rect.h < 120) return []
  const inner = squarify(mapParts(session, metric).map((p) => ({ item: p, value: p.value })), { x: 3, y: partsHead, w: rect.w - 8, h: rect.h - partsHead - 5 })
  return inner.every((p) => named(p.rect)) ? inner : []
}

function Treemap({ view, metric, selected, onSelect }: { view: MapView; metric: MapMetric; selected: string; onSelect: (key: string) => void }) {
  const [ref, size] = useElementSize<HTMLDivElement>()
  const names = useEntryNames()
  const label = mapMetrics.find((m) => m.id === metric)!.label
  const height = mapHeight(size.width)
  const free = view.free ?? 0
  // Free keeps its share of the box and one place: the trailing strip along the map's longer side.
  const wide = size.width >= height
  const strip = view.box > 0 ? (free / view.box) * (wide ? size.width : height) : 0
  const freeRect: Rect = wide ? { x: size.width - strip, y: 0, w: strip, h: height } : { x: 0, y: height - strip, w: size.width, h: strip }
  const placed = squarify(
    view.drawn.map((entry) => ({ item: entry, value: entry.amount.value! })),
    wide ? { x: 0, y: 0, w: size.width - strip, h: height } : { x: 0, y: 0, w: size.width, h: height - strip },
  )
  const tile = 'absolute flex flex-col items-stretch justify-start gap-0 overflow-hidden font-normal whitespace-normal text-text ring-inset focus-visible:-outline-offset-2 hover:not-aria-disabled:no-underline hover:ring-1 hover:ring-control aria-pressed:ring-2 aria-pressed:ring-accent'
  const freeLabel = freeText(view, metric)
  return (
    <div ref={ref} role="group" aria-label={`Map of session VMs by ${label}`} className="relative w-full overflow-hidden" style={{ height }}>
      {placed.map(({ item, rect }) => {
        const { session } = item
        const value = item.amount.value!
        const detail = names.detail(session)
        const amount = amountText(metric, value)
        const share = shareText(value, view.box)
        const parts = partTiles(session, metric, rect, size.width)
        return (
          <Button
            key={item.key}
            variant="link"
            data-kind={session.kind}
            hint={[names.name(session), detail, amount, share].filter(Boolean).join(' · ')}
            aria-label={[names.name(session), detail, amount, share].filter(Boolean).join(', ')}
            aria-pressed={selected === item.key}
            onClick={() => onSelect(item.key)}
            className={cn(tile, tone(session))}
            style={place(rect)}
          >
            <Labels
              rect={parts.length > 0 ? { ...rect, h: partsHead } : rect}
              name={names.name(session, true)}
              amount={amount}
              share={share}
              detail={session.held ? <Badge tone="warning">Held back</Badge> : detail}
              marks={<Marks session={session} />}
            />
            {parts.map(({ item: p, rect: r }, index) => (
              <span key={`${p.part.kind}-${p.part.run_id ?? index}`} className={cn('absolute overflow-hidden rounded-chip', partTone[p.part.kind])} style={place(r)}>
                <Labels rect={r} name={partName(p.part)} amount={amountText(metric, p.value)} />
              </span>
            ))}
          </Button>
        )
      })}
      {freeLabel && free > 0 && (
        <Button
          variant="link"
          hint={['Free', freeLabel.amount, freeLabel.share].filter(Boolean).join(' · ')}
          aria-label={['Free', freeLabel.amount, freeLabel.share].filter(Boolean).join(', ')}
          aria-pressed={selected === 'free'}
          onClick={() => onSelect('free')}
          className={cn(tile, freeTone)}
          style={place(freeRect)}
        >
          <Labels rect={freeRect} name="Free" amount={freeLabel.amount} share={freeLabel.share} />
        </Button>
      )}
    </div>
  )
}

function Swatch({ className }: { className: string }) {
  return <span aria-hidden className={cn('size-2.5 shrink-0 rounded-[2px]', className)} />
}

function Key({ sessions, metric, free }: { sessions: ResourceMapSession[]; metric: MapMetric; free: boolean }) {
  const parts = sessions.flatMap((s) => mapParts(s, metric))
  const split = parts.length > 0
  const parent = parts.some(({ part }) => part.kind === 'parent')
  const items: [string, string][] = []
  if (sessions.some((s) => s.kind === 'session' && s.state === 'awake')) items.push(['Session VM', awakeTone])
  if (sessions.some((s) => s.kind === 'session' && s.state !== 'awake')) items.push(['Asleep', asleepTone])
  if (sessions.some((s) => s.kind !== 'session')) items.push(['Not open to you', closedTone])
  if (split) items.push(['Subsession', partTone.helper])
  if (parent) items.push(['Agent', partTone.parent])
  if (split) items.push(['Shared in the VM', partTone.shared])
  if (free) items.push(['Free', freeTone])
  return (
    <div className="flex min-w-0 flex-col gap-1 text-ui-sm text-muted @min-[40rem]/insights:order-first">
      <ul aria-label="Key" className="flex flex-wrap gap-x-3 gap-y-1">
        {items.map(([name, swatch]) => (
          <li key={name} className="flex items-center gap-1.5">
            <Swatch className={swatch} />
            {name}
          </li>
        ))}
      </ul>
      {split && <p>{parent
        ? 'Shared in the VM is what a session VM uses beyond its agent and its subsessions.'
        : 'Shared in the VM includes the parent agent and everything outside the subsessions.'}</p>}
      {sessions.some((s) => s.held) && <p>Held back: the VM reached its CPU limit or waited for CPU over the last minute. The session's Details say which.</p>}
    </div>
  )
}

function Row({ swatch, name, detail, amount, share, open }: { swatch: string; name: string; detail?: string; amount: string; share?: string; open?: () => void }) {
  return (
    <div className="flex min-w-0 items-center gap-2 py-1.5 coarse:min-h-11">
      <Swatch className={swatch} />
      <div className="flex min-w-0 flex-1 flex-col">
        {open ? (
          <Button variant="link" onClick={open} className="min-w-0 justify-start text-left text-ui text-text">
            <span className="line-clamp-2 wrap-anywhere whitespace-normal">{name}</span>
          </Button>
        ) : (
          <span className="line-clamp-2 text-ui wrap-anywhere">{name}</span>
        )}
        {detail && <span className="truncate text-ui-sm text-muted">{detail}</span>}
      </div>
      <span className="shrink-0 text-ui-sm text-muted tabular-nums">{amount}</span>
      {share && <span className="w-12 shrink-0 text-right text-ui-sm tabular-nums">{share}</span>}
    </div>
  )
}

function EntryRow({ entry, view, metric }: { entry: MapEntry; view: MapView; metric: MapMetric }) {
  const names = useEntryNames()
  const navigate = useStore((s) => s.navigate)
  const { session } = entry
  const value = entry.amount.value
  return (
    <Row
      swatch={tone(session)}
      name={names.name(session)}
      detail={names.detail(session)}
      amount={value === undefined ? reasonText(entry.amount) : amountText(metric, value)}
      share={value === undefined ? undefined : shareText(value, view.box)}
      open={session.kind === 'session' && session.run_id ? () => navigate('run', { runId: session.run_id! }) : undefined}
    />
  )
}

/** The tile last pressed, with nothing cut short: a tile too small for its words still has them here. */
function Selected({ view, metric, selected }: { view: MapView; metric: MapMetric; selected: string }) {
  const entry = [...view.drawn, ...view.idle, ...view.missing].find((e) => e.key === selected)
  const free = selected === 'free' ? freeText(view, metric) : undefined
  if (!entry && !free) return <p className="text-ui-sm text-muted">Select a tile for its figures.</p>
  return (
    <div aria-label="Selected tile" role="group" className="min-w-0 rounded-control bg-chrome px-2">
      {entry ? <EntryRow entry={entry} view={view} metric={metric} /> : <Row swatch={freeTone} name="Free" {...free!} />}
    </div>
  )
}

function Rows({ view, metric }: { view: MapView; metric: MapMetric }) {
  const names = useEntryNames()
  const label = mapMetrics.find((m) => m.id === metric)!.label
  const free = freeText(view, metric)
  return (
    <ul aria-label={`Session VMs by ${label}`} className="flex min-w-0 flex-col divide-y divide-seam">
      {[...view.drawn, ...view.idle, ...view.missing].map((entry) => {
        const parts = mapParts(entry.session, metric)
        return (
          <li key={entry.key} className="min-w-0">
            <EntryRow entry={entry} view={view} metric={metric} />
            {parts.length > 0 && (
              <ul aria-label={`Inside ${names.name(entry.session)}`} className="flex min-w-0 flex-col pb-1 pl-4.5">
                {parts.map(({ part, value: used }, index) => (
                  <li key={`${part.kind}-${part.run_id ?? index}`} className="min-w-0">
                    <Row swatch={partTone[part.kind]} name={partName(part)} amount={amountText(metric, used)} share={shareText(used, view.box)} />
                  </li>
                ))}
              </ul>
            )}
          </li>
        )
      })}
      {free && (
        <li className="min-w-0">
          <Row swatch={freeTone} name="Free" {...free} />
        </li>
      )}
    </ul>
  )
}

export function ResourceMapSection({ client }: { client: Api }) {
  const connection = useStore((s) => s.connection)
  const { result, error } = useResourceMap(client, connection)
  const [metric, setMetric] = useState<MapMetric>('memory')
  const [selected, setSelected] = useState('')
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
          {view && <p role="status" className="min-w-0 text-ui font-medium tabular-nums">{summaryText(view, metric)}</p>}
        </div>
        <p className="text-ui-sm text-muted">{mapMetrics.find((m) => m.id === metric)!.caption}</p>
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
              <p className="text-ui text-muted">This server has no session VMs.</p>
            ) : (
              <>
                {view.drawn.length > 0 ? (
                  <>
                    <Treemap view={view} metric={metric} selected={selected} onSelect={setSelected} />
                    <Selected view={view} metric={metric} selected={selected} />
                  </>
                ) : (
                  <p className="text-ui text-muted">No session VM has an amount to draw.</p>
                )}
                <Key sessions={result.sessions} metric={metric} free={(view.free ?? 0) > 0} />
                {view.unavailable > 0 && <p className="text-ui-sm text-muted">{missingText(view.unavailable)}</p>}
                <Rows view={view} metric={metric} />
              </>
            )}
          </div>
        )}
      </div>
    </Section>
  )
}
