import { memo, type ReactNode } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Callout } from '@/components/ui/callout'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { ProgressBar } from '@/components/ui/progress-bar'
import { RelativeTime } from '@/components/ui/relative-time'
import { formatBytes, nearDiskLimit } from '@/lib/format'
import type { DiskSession, DiskUsage } from '@/lib/types'
import { cn } from '@/lib/utils'
import { Swatch } from '@/routes/insights/activity-chart'
import { Panel, Section } from '@/routes/insights/sections'
import { useNames } from '@/routes/insights/system/names'
import { useStore } from '@/store'

function known(bytes: number | undefined): string {
  return bytes === undefined ? 'unknown' : formatBytes(bytes)
}

function HowItWorks({ children }: { children: ReactNode }) {
  return (
    <Collapsible>
      <CollapsibleTrigger className="w-auto text-ui-sm text-muted">How it works</CollapsibleTrigger>
      <CollapsibleContent>
        <div className="flex max-w-145 flex-col gap-1.5 pt-1 pb-0.5 pl-5 text-ui-sm text-muted">{children}</div>
      </CollapsibleContent>
    </Collapsible>
  )
}

const categoryFill = ['bg-series-1', 'bg-series-4', 'bg-series-3', 'bg-series-5', 'bg-series-7']

function categories(disk: DiskUsage): { name: string; bytes?: number }[] {
  return [
    { name: 'Worktrees', bytes: disk.worktree_bytes },
    { name: 'Transcripts', bytes: disk.transcript_bytes },
    { name: 'Database', bytes: disk.database_bytes },
    ...(disk.repo_bytes === undefined ? [] : [{ name: 'Repositories', bytes: disk.repo_bytes }]),
    { name: 'Homes', bytes: disk.home_bytes },
    { name: 'Caches', bytes: disk.cache_bytes },
    { name: 'Evidence', bytes: disk.evidence_bytes },
    { name: 'Scratch', bytes: disk.scratch_bytes },
    ...(disk.vm_bytes ? [{ name: 'VMs', bytes: disk.vm_bytes }] : []),
    { name: 'Other', bytes: disk.other_bytes },
  ].sort((a, b) => (b.bytes ?? -1) - (a.bytes ?? -1))
}

function BarList({ items }: { items: { name: string; bytes?: number }[] }) {
  const max = Math.max(1, ...items.map((i) => i.bytes ?? 0))
  return (
    <ul aria-label="Cloudfield data" className="grid min-w-0 grid-cols-1 gap-x-6 gap-y-1 @min-[40rem]/insights:grid-cols-2">
      {items.map((item, i) => (
        <li key={item.name} className="grid h-7 min-w-0 grid-cols-[auto_minmax(0,1fr)_minmax(3rem,8rem)_4.5rem] items-center gap-2 text-ui-sm">
          <Swatch fill={categoryFill[i] ?? 'bg-series-other'} />
          <span className="truncate text-text">{item.name}</span>
          <span aria-hidden className="h-1 overflow-hidden rounded-full bg-text/6">
            <span className={cn('block h-full rounded-full', categoryFill[i] ?? 'bg-series-other')} style={{ width: `${((item.bytes ?? 0) / max) * 100}%` }} />
          </span>
          <span className="text-right text-text tabular-nums">{known(item.bytes)}</span>
        </li>
      ))}
    </ul>
  )
}

function Docker({ docker }: { docker: DiskUsage['docker'] }) {
  if (!docker) return <p className="text-ui-sm text-muted">Docker accounting unavailable.</p>
  const parts: [string, number | undefined][] = [
    ['Images', docker.images_bytes],
    ['Containers', docker.containers_bytes],
    ['Volumes', docker.volumes_bytes],
    ['Build cache', docker.build_cache_bytes],
  ]
  const max = Math.max(1, ...parts.map(([, bytes]) => bytes ?? 0))
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <dl className="flex min-w-0 flex-col">
        {parts.map(([name, bytes]) => (
          <div key={name} className="grid h-8 grid-cols-[6rem_minmax(0,1fr)_4.5rem] items-center gap-3 text-ui-sm">
            <dt className="text-muted">{name}</dt>
            <span aria-hidden className="h-1 overflow-hidden rounded-full bg-text/6">
              <span className="block h-full rounded-full bg-series-1" style={{ width: `${((bytes ?? 0) / max) * 100}%` }} />
            </span>
            <dd className="text-right text-text tabular-nums">{known(bytes)}</dd>
          </div>
        ))}
      </dl>
      <dl className="flex flex-col gap-1 border-t border-seam pt-3 text-ui-sm">
        <div className="flex justify-between gap-3"><dt className="text-muted">Reclaimable</dt><dd className="font-medium tabular-nums">{known(docker.reclaimable_bytes)}</dd></div>
        <div className="flex justify-between gap-3"><dt className="text-muted">Docker filesystem</dt><dd className="text-right tabular-nums">{known(docker.used_bytes)} used, {known(docker.total_bytes)} total, {known(docker.free_bytes)} free</dd></div>
      </dl>
      <HowItWorks>
        <p>
          These figures cover the whole Docker daemon, including workloads outside Cloudfield; bind-backed homes count under Cloudfield homes. Reclaimable is Docker&apos;s own unused classification, not
          permission to delete saved images.
        </p>
      </HowItWorks>
      {docker.error && <p className="text-ui-sm whitespace-pre-wrap break-words text-muted">{docker.error}</p>}
    </div>
  )
}

function dockerFilesystem(docker: NonNullable<DiskUsage['docker']>): string {
  if (docker.shared_filesystem === undefined) return 'Whether Docker shares the data filesystem is unknown.'
  return docker.shared_filesystem ? 'Docker shares the data filesystem.' : 'Docker uses a separate filesystem.'
}

function ContainerLayers({ disk }: { disk: DiskUsage }) {
  const names = useNames()
  const navigate = useStore((s) => s.navigate)
  const selfID = useStore((s) => s.info?.member?.id)
  const containers = disk.containers ?? []
  const total = containers.reduce((sum, c) => sum + c.bytes, 0)
  return (
    <Panel
      level="h3"
      title="Container writable layers"
      note="Files a container wrote outside its mounted home, checkout and cache, such as /tmp. They are deleted with the container and are not counted above."
    >
      <p className="text-ui-sm text-text">
        {disk.containers_measured_at
          ? <>{containers.length} {containers.length === 1 ? 'container holds' : 'containers hold'} {formatBytes(total)} <span className="text-muted">/ measured <RelativeTime at={disk.containers_measured_at} /></span></>
          : 'Not measured yet'}
      </p>
      {containers.length > 0 && (
        <InsetList>
          {containers.map((c) => {
            const name = names.owner(c.owner_kind, c.owner_id)
            return (
              <InsetListItem
                key={`${c.owner_kind}:${c.owner_id}`}
                className="text-ui-sm text-muted"
                onOpen={c.owner_kind === 'run' ? () => navigate('run', { runId: c.owner_id }) : c.owner_id === selfID ? () => navigate('environment') : undefined}
              >
                <Badge>{c.owner_kind === 'run' ? 'Session' : 'Environment'}</Badge>
                <span className="min-w-0 flex-1 break-words">
                  {name && <span className="text-ui text-text">{name} </span>}
                  <span className="font-code text-ui-xs">{c.owner_id}</span>
                </span>
                <span className="shrink-0 text-text tabular-nums">{formatBytes(c.bytes)}</span>
              </InsetListItem>
            )
          })}
        </InsetList>
      )}
      {disk.containers_error && <p className="text-ui-sm whitespace-pre-wrap break-words text-muted">{disk.containers_error}</p>}
    </Panel>
  )
}

function Sessions({ sessions }: { sessions: DiskSession[] }) {
  const names = useNames()
  const navigate = useStore((s) => s.navigate)
  return (
    <Panel
      level="h3"
      title="Sessions by size"
      note="Each session's sandbox at the last measure, and the checkout kept for a session with no sandbox. A sandbox that reaches its limit has its work saved and is removed."
    >
      <InsetList aria-label="Sessions by size">
        {sessions.map((session) => {
          const near = nearDiskLimit(session.bytes, session.limit_bytes)
          return (
            <InsetListItem key={session.run_id} className="text-ui-sm text-muted" onOpen={() => navigate('run', { runId: session.run_id })}>
              <span className="min-w-0 flex-1 break-words text-ui text-text">{names.owner('run', session.run_id) ?? session.run_id}</span>
              {session.limit_bytes && !session.kept ? (
                <ProgressBar value={session.bytes} max={session.limit_bytes} className="hidden w-30 shrink-0 @min-[36rem]/insights:block" fillClassName={near ? 'bg-state-warning' : undefined} />
              ) : null}
              <span className={cn('flex shrink-0 items-center gap-1.5 tabular-nums', near ? 'text-state-warning' : 'text-text')}>
                {near && <TriangleAlert aria-hidden className="size-3.5 shrink-0" />}
                <span>
                  {formatBytes(session.bytes, true)}
                  {session.kept ? ' checkout, sandbox removed' : session.limit_bytes ? ` of ${formatBytes(session.limit_bytes, true)}` : ''}
                </span>
              </span>
            </InsetListItem>
          )
        })}
      </InsetList>
    </Panel>
  )
}

function Owners({ disk }: { disk: DiskUsage }) {
  const names = useNames()
  const navigate = useStore((s) => s.navigate)
  const count = disk.entries?.length ?? 0
  return (
    <Panel level="h3" title="Largest storage owners" note="Attribution overlaps the categories above; these bytes are not additional totals.">
      <Collapsible>
        <CollapsibleTrigger className="w-auto text-ui-sm">
          {count === 1 ? '1 owner' : `${count} owners`} shown{disk.truncated ? ' / Truncated to the largest 50 entries' : ''}
        </CollapsibleTrigger>
        <CollapsibleContent>
          <InsetList className="mt-2">
            {disk.entries?.map((entry, index) => {
              const id = entry.owner_id
              const name = id && names.owner(entry.owner_kind, id)
              return (
                <InsetListItem
                  key={index}
                  className="flex-col items-stretch gap-0.5 text-ui-sm text-muted"
                  onOpen={entry.owner_kind === 'run' && id ? () => navigate('run', { runId: id }) : undefined}
                >
                  <span className="flex min-w-0 items-baseline gap-3">
                    <span className="min-w-0 flex-1 break-words text-ui text-text">
                      {entry.owner_kind}{name ? ` ${name}` : ''}{id ? <span className="font-code text-ui-xs text-muted"> {id}</span> : ''}
                    </span>
                    <span className="shrink-0 text-text tabular-nums">{formatBytes(entry.bytes)}</span>
                  </span>
                  <span>{entry.kind}{entry.pool ? ` (${entry.pool})` : ''} / {entry.reason}</span>
                  {entry.retained_until && (
                    <span>
                      {entry.kind === 'cache' ? 'Age target' : 'Retained until'} <time dateTime={entry.retained_until}>{new Date(entry.retained_until).toLocaleString()}</time>
                    </span>
                  )}
                  {entry.error && <span className="whitespace-pre-wrap text-state-failed">{entry.error}</span>}
                </InsetListItem>
              )
            })}
          </InsetList>
        </CollapsibleContent>
      </Collapsible>
    </Panel>
  )
}

/** Storage changes only when the server reads it again, so a 5 s poll does not redraw it. */
export const StorageSection = memo(function StorageSection() {
  const disk = useStore((s) => s.info?.disk)
  const diskError = useStore((s) => s.info?.diskError)
  if (!disk) {
    return (
      <Section title="Storage">
        <p className="text-ui-sm text-muted">Storage accounting unavailable.</p>
        {diskError && <p className="text-ui-sm whitespace-pre-wrap break-words text-muted">{diskError}</p>}
      </Section>
    )
  }
  const used = disk.total_bytes > 0 ? (disk.used_bytes / disk.total_bytes) * 100 : undefined
  const near = used !== undefined && used >= 80
  const cloudfield = categories(disk).reduce((sum, c) => sum + (c.bytes ?? 0), 0)
  return (
    <Section title="Storage">
      <Panel level="h3" title="Disk" note="The filesystem that holds the data directory">
        <div role="group" aria-label="Disk usage" className="flex min-w-0 flex-col gap-2">
          {used === undefined ? (
            <p className="text-ui text-muted">Data filesystem usage unavailable.</p>
          ) : (
            <>
              <p className="flex flex-wrap items-baseline gap-x-2">
                <span className={cn('text-stat tabular-nums', near ? 'text-state-warning' : 'text-text')}>{Math.round(used)}%</span>
                <span className="text-ui text-muted">used</span>
                <span className="text-ui-sm text-muted tabular-nums">
                  {formatBytes(disk.used_bytes)} of {formatBytes(disk.total_bytes)}, {formatBytes(disk.free_bytes)} free for an unprivileged writer
                </span>
              </p>
              <ProgressBar role="meter" aria-label="Disk used" value={disk.used_bytes} max={disk.total_bytes} className="h-1.5" fillClassName={near ? 'bg-state-warning' : undefined} />
            </>
          )}
        </div>
        <div className="flex min-w-0 flex-col gap-2 pt-1">
          <p className="text-ui-sm text-muted">
            <span className="text-eyebrow">Cloudfield data</span> <span className="tabular-nums">/ {formatBytes(cloudfield)}</span>
          </p>
          <BarList items={categories(disk)} />
          <p className="text-ui-sm text-muted">
            Snapshots <span className="text-text tabular-nums">{known(disk.snapshot_bytes)}</span>, in worktrees
            {disk.vm_state_bytes ? <>; memory files of sleeping and woken VMs <span className="text-text tabular-nums">{formatBytes(disk.vm_state_bytes)}</span>, in VMs</> : ''}
          </p>
          <HowItWorks>
            <p>
              These categories attribute Cloudfield data, not the whole filesystem or guaranteed reclaimable space. Session and terminal pools belong to the launching member. Automatic cleanup protects
              active, retained and uncertain owners.
            </p>
          </HowItWorks>
          {disk.warnings && disk.warnings.length > 0 && (
            <Callout tone="warning" title="Partial measurement; affected categories may be incomplete.">
              <ul className="mt-1 flex flex-col gap-0.5">
                {disk.warnings.map((warning, index) => <li key={index} className="whitespace-pre-wrap break-words">{warning}</li>)}
              </ul>
            </Callout>
          )}
        </div>
      </Panel>
      {disk.sessions && <Sessions sessions={disk.sessions} />}
      <div className="grid min-w-0 grid-cols-1 gap-4 @min-[56rem]/insights:grid-cols-2">
        <Panel level="h3" title="Docker storage" note={disk.docker && dockerFilesystem(disk.docker)}>
          <Docker docker={disk.docker} />
        </Panel>
        {(disk.containers_measured_at || disk.containers_error) && <ContainerLayers disk={disk} />}
      </div>
      {disk.entries && <Owners disk={disk} />}
    </Section>
  )
})
