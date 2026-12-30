import { Activity } from '@/components/icons'
import { lazyChunk } from '@/components/lazy-chunk'
import { Callout } from '@/components/ui/callout'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusMark } from '@/components/ui/status-dot'
import type { Api } from '@/lib/api'
import { useDelayed } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { Section } from '@/routes/insights/sections'
import { Kpis } from '@/routes/insights/system/kpis'
import { ResourceMapSection } from '@/routes/insights/system/map/resource-map'
import { inRange, ranges, type RangeID } from '@/routes/insights/system/model'
import { StorageSection } from '@/routes/insights/system/storage'
import { useKeptSystemStats, type SystemStatsState } from '@/routes/insights/system/use-system-stats'

const Consumers = lazyChunk(() => import('@/routes/insights/system/consumers').then((m) => m.Consumers), <Skeleton className="h-96 rounded-card" />)
const Charts = lazyChunk(() => import('@/routes/insights/system/charts').then((m) => m.Charts), <Skeleton className="h-96 rounded-card" />)

function LiveStatus(state: SystemStatsState) {
  const { error, paused, intervalMs } = state
  return (
    <p
      role="status"
      className={cn(
        'inline-flex min-h-6 max-w-full min-w-0 items-center gap-1.5 rounded-control bg-soft px-2.5 py-0.5 text-ui-sm whitespace-pre-wrap break-words',
        error ? 'text-state-failed' : 'text-muted',
      )}
    >
      {error ? <StatusMark tone="failed" size={12} /> : paused ? <StatusMark tone="paused" mark="pause" size={12} /> : <Activity aria-hidden className="size-3.25 shrink-0 text-state-done" />}
      {error || (paused === 'hidden' ? 'Paused while this tab is hidden' : paused === 'offline' ? 'Paused while the server is unreachable' : `Live / every ${intervalMs / 1000} s`)}
    </p>
  )
}

export function SystemTab({ client, range }: { client: Api; range: RangeID }) {
  const connection = useStore((s) => s.connection)
  const disk = useStore((s) => s.info?.disk)
  const identity = useStore((s) => s.identityKey)
  const resourceMap = useStore((s) => s.info?.features?.includes('resource-map') === true)
  const state = useKeptSystemStats(client, connection)
  const { stats } = state
  const reading = useDelayed(!stats && !state.error)
  const rangeMs = ranges.find((r) => r.id === range)!.ms
  const stale = state.error ? 'opacity-muted' : undefined

  return (
    <div className="flex min-w-0 flex-col gap-8">
      {state.unsupported ? (
        <Callout tone="neutral" role="status">This server does not report system stats. Update the server to see them.</Callout>
      ) : (
        <>
          <Section title="Server" aside={<LiveStatus {...state} />}>
            {reading && (
              <div className="grid grid-cols-1 gap-4 @min-[30rem]/insights:grid-cols-2 @min-[48rem]/insights:grid-cols-3">
                <span role="status" className="sr-only">Reading system stats…</span>
                {[0, 1, 2, 3, 4, 5].map((tile) => <Skeleton key={tile} className="h-35.5 rounded-card" />)}
              </div>
            )}
            {stats?.hostError && <Callout tone="failed" role="alert" className="whitespace-pre-wrap">{stats.hostError}</Callout>}
            {stats && <div className={stale}><Kpis stats={stats} samples={inRange(stats.samples, rangeMs)} disk={disk} /></div>}
          </Section>
          {stats && (
            <div className={cn('flex min-w-0 flex-col gap-8', stale)}>
              <Consumers stats={stats} />
              <Charts samples={inRange(stats.samples, rangeMs)} cores={stats.host.cpu_cores} memoryTotal={stats.host.memory_total_bytes} rangeMs={rangeMs} />
            </div>
          )}
        </>
      )}
      {resourceMap && <ResourceMapSection key={identity} client={client} />}
      <StorageSection />
    </div>
  )
}
