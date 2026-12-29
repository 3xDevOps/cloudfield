import { memo, useEffect, useRef } from 'react'
import { create } from 'zustand'
import { ChevronDown } from '@/components/icons'
import { arrivalBetween, countWords, standingsOf, statusCounts, type Arrival, type Standings, type StatusCounts } from '@/components/shell/status-counts'
import { StatusPanel } from '@/components/shell/status-panel'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { usePops } from '@/components/ui/count-badge'
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { StateBadge, StatusMark, type Tone } from '@/components/ui/status-dot'
import { useIsMobile } from '@/lib/breakpoints'
import { clockTime } from '@/lib/format'
import { isPress, shortcutLabel, useKeybindings } from '@/lib/keybindings'
import { cn } from '@/lib/utils'
import { useWaitingCards } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { useAllowForNowUntil, useAllowForNowWatch } from '@/store/allow-for-now'
import { useSidebarGroups } from '@/store/hooks'

/** How long the pill shows what just happened. */
const arrivalMs = 6000

interface Status {
  counts: StatusCounts
  arrival?: Arrival
  open: boolean
}

/** Apart from the app's store, so the pill renders only when its own numbers, arrival or panel change. */
export const useStatus = create<Status>(() => ({ counts: { needs: 0, failed: 0, working: 0 }, open: false }))

const setOpen = (open: boolean) => useStatus.setState({ open })

// Every navigation leaves the panel behind it, one to the page already on screen too.
useStore.subscribe((state, previous) => {
  if (state.route !== previous.route || state.identityKey !== previous.identityKey) {
    if (useStatus.getState().open) setOpen(false)
  }
})

/**
 * Reads the sessions list once for every pill: the counts, and what started needing the viewer or failed
 * since the last reading of a live list, which it announces once.
 */
export function StatusWatch() {
  const groups = useSidebarGroups()
  const cards = useWaitingCards()
  const live = useStore((s) => s.hydrated && s.staleSince === null && s.connection === 'live')
  useAllowForNowWatch(live)
  const before = useRef<Standings | null>(null)
  useEffect(() => {
    const counts = statusCounts(groups, cards)
    const shown = useStatus.getState().counts
    if (counts.needs !== shown.needs || counts.failed !== shown.failed || counts.working !== shown.working) useStatus.setState({ counts })
  }, [groups, cards])
  useEffect(() => {
    const standings = standingsOf(groups)
    const last = before.current
    before.current = live ? standings : null
    const arrival = last && arrivalBetween(last, standings)
    if (arrival) useStatus.setState({ arrival })
  }, [groups, live])
  const arrival = useStatus((s) => s.arrival)
  useEffect(() => {
    if (!arrival) return
    const timer = setTimeout(() => useStatus.setState({ arrival: undefined }), arrivalMs)
    return () => clearTimeout(timer)
  }, [arrival])
  return <p role="status" className="sr-only">{arrival && `${arrival.title}: ${arrival.words}`}</p>
}

const tones: Record<keyof StatusCounts, Tone> = { needs: 'needs-you', failed: 'failed', working: 'working' }
const arrivalTones: Record<Arrival['kind'], Tone> = { needs: 'needs-you', failed: 'failed' }

/** What just happened, hanging under the pill, so the toolbar around it never moves. Announced by StatusWatch. */
function ArrivalFlag({ arrival }: { arrival: Arrival }) {
  return (
    <div
      aria-hidden
      className="pointer-events-none absolute top-[calc(100%+6px)] right-0 z-50 flex w-max max-w-80 origin-top-right animate-overlay-in items-center gap-1.5 rounded-control bg-raised px-2.5 py-1.5 text-ui-sm shadow-overlay motion-reduce:animate-none"
    >
      <StatusMark tone={arrivalTones[arrival.kind]} />
      <span className="max-w-1/2 shrink-0 truncate font-medium text-text">{arrival.words}</span>
      <span className="min-w-0 truncate text-muted">{arrival.title}</span>
    </div>
  )
}

/**
 * The status pill: how many sessions need the viewer, failed and are working, most urgent first, opening the status
 * panel. `compact` keeps the numbers alone, as a toolbar under 880px does; `urgent` keeps only the first. Its name
 * keeps every count in words.
 */
export const StatusPill = memo(function StatusPill({ compact = false, urgent = false }: { compact?: boolean; urgent?: boolean }) {
  const counts = useStatus((s) => s.counts)
  const arrival = useStatus((s) => s.arrival)
  const open = useStatus((s) => s.open)
  const hydrated = useStore((s) => s.hydrated)
  const mobile = useIsMobile()
  const expires = useAllowForNowUntil()
  const until = expires && clockTime(expires)
  const pops = usePops(counts.needs)
  useKeybindings('global', { 'status-panel': () => setOpen(!useStatus.getState().open) })
  const words = countWords(counts)
  const said = words.length > 0 ? words.map(({ count, noun }) => `${count} ${noun}`) : [hydrated ? 'All quiet' : 'Loading sessions']
  if (until) said.push(`Always allow until ${until}`)
  const shortcut = shortcutLabel('status-panel')
  const hidden = compact ? 'sr-only' : '@max-[880px]/toolbar:sr-only'
  const button = (
    <Button
      variant="ghost"
      size="sm"
      aria-label={`Status: ${said.join('. ')}`}
      hint={compact || until ? `${said.join(' / ')} / ${shortcut}` : `Status / ${shortcut}`}
      className="relative gap-1 rounded-full pr-2 pl-1.25 font-normal ring-1 ring-seam ring-inset data-[state=open]:bg-soft data-[state=open]:text-text coarse:h-8 coarse:pr-2.5 coarse:pl-1.5 coarse:after:absolute coarse:after:inset-x-0 coarse:after:top-1/2 coarse:after:h-11 coarse:after:-translate-y-1/2"
    >
      {!hydrated && words.length === 0 ? (
        <StatusMark tone="neutral" size={12} className="ml-0.5" />
      ) : words.length === 0 ? (
        <span className="flex items-center gap-1.25 pl-0.5 text-ui-sm">
          <StatusMark tone="neutral" mark="sleep" size={12} />
          <span className={hidden}>All quiet</span>
        </span>
      ) : words.slice(0, urgent ? 1 : undefined).map(({ key, count, noun }) => (
        <StateBadge key={key === 'needs' ? `needs-${pops}` : key} tone={tones[key]} className={cn('tabular-nums', key === 'needs' && pops > 0 && 'animate-count-pop motion-reduce:animate-none')}>
          {count}
          <span className={hidden}> {noun}</span>
        </StateBadge>
      ))}
      {until && <Badge tone="warning"><span className={hidden}>Until </span>{until}</Badge>}
      <ChevronDown aria-hidden className="size-3 text-icon-faint" />
    </Button>
  )
  const closeKey = (event: React.KeyboardEvent) => {
    if (!isPress(event.nativeEvent, 'status-panel')) return
    event.preventDefault()
    setOpen(false)
  }
  return (
    <div className="relative flex shrink-0">
      {mobile ? (
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogTrigger asChild>{button}</DialogTrigger>
          <DialogContent variant="bottom" aria-describedby={undefined} className="gap-0 p-0" onKeyDown={closeKey}>
            <DialogHeader className="mx-4 min-h-11 justify-center pt-2">
              <DialogTitle>Status</DialogTitle>
            </DialogHeader>
            <StatusPanel />
          </DialogContent>
        </Dialog>
      ) : (
        <Popover open={open} onOpenChange={setOpen}>
          <PopoverTrigger asChild>{button}</PopoverTrigger>
          <PopoverContent aria-label="Status" align="end" className="w-[min(480px,calc(100vw-16px))] p-0" onKeyDown={closeKey}>
            <StatusPanel />
          </PopoverContent>
        </Popover>
      )}
      {/* A phone's pill sits mid-bar, where a flag would run off the screen; its count and the live region carry it. */}
      {arrival && !open && !mobile && <ArrivalFlag key={arrival.runId + arrival.kind} arrival={arrival} />}
    </div>
  )
})
