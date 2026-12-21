import { useState, type ReactNode } from 'react'
import { Layers2, RefreshCw } from '@/components/icons'
import { SidePanel, useSidePanelDocks } from '@/components/shell/side-panel'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { RelativeTime } from '@/components/ui/relative-time'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusMark } from '@/components/ui/status-dot'
import { well } from '@/components/ui/code'
import { useDelayed } from '@/lib/hooks'
import { markOf, presentRun, runLabel, stateTone } from '@/lib/status'
import { FileDetail } from '@/routes/board/overlaps/file-detail'
import { words } from '@/routes/board/overlaps/model'
import { OverlapTable, type Band, type Column } from '@/routes/board/overlaps/overlap-table'
import { useLastEnded, useOverlaps } from '@/routes/board/overlaps/use-overlaps'
import { PathName } from '@/routes/diff/patch-view'
import { useStore } from '@/store'
import { useOwnerFilter, useStateContext } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import { cn } from '@/lib/utils'

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

/** Home's Overlaps view: the files more than one live session of the workspace changes, and by how much. */
export function BoardOverlaps({ summary, notices, agentNames }: { summary: ReactNode; notices: ReactNode; agentNames: Record<string, string> }) {
  const workspace = useStore((s) => s.activeWorkspace)
  const workspaceName = useStore((s) => s.workspaces[s.activeWorkspace]?.name ?? s.activeWorkspace)
  const owner = useOwnerFilter()
  const setOwner = useStore((s) => s.setOwnerFilter)
  const viewer = useStore((s) => s.info?.member.id ?? '')
  const names = useStore((s) => s.members)
  const picked = useStore((s) => s.overlapFile)
  const pick = useStore((s) => s.setOverlapFile)
  const { grid, error, loading, retry } = useOverlaps(workspace, owner)
  const slow = useDelayed(loading)
  const docked = useSidePanelDocks()
  const [folded, setFolded] = useState<ReadonlySet<string>>(new Set())
  const quiet = !loading && !error && grid.files.length === 0
  const ended = useLastEnded(workspace, quiet)

  const groups: { owner: string; runs: RunRecord[] }[] = []
  for (const run of grid.sessions) {
    const last = groups.at(-1)
    if (last?.owner === grid.owners[run.id]) last.runs.push(run)
    else groups.push({ owner: grid.owners[run.id], runs: [run] })
  }
  const columns: Column[] = groups.flatMap((group) => folded.has(group.owner) ? [{ key: `owner:${group.owner}`, runs: group.runs }] : group.runs.map((run) => ({ key: run.id, runs: [run] })))
  const bands: Band[] = groups.map((group) => ({
    owner: group.owner,
    name: group.owner === viewer ? 'You' : names[group.owner]?.display_name ?? group.owner,
    whose: group.owner === viewer ? 'your' : `${names[group.owner]?.display_name ?? group.owner}’s`,
    you: group.owner === viewer,
    member: names[group.owner],
    columns: folded.has(group.owner) ? 1 : group.runs.length,
    folded: folded.has(group.owner),
    sessions: group.runs.length,
  }))
  const people = groups.map((group) => (group.owner === viewer ? 'you' : names[group.owner]?.display_name ?? group.owner))
  const file = loading || error ? undefined : grid.files.find((shared) => shared.path === picked) ?? (docked ? grid.files[0] : undefined)
  const detail = file && <FileDetail file={file} sessions={grid.sessions} agentNames={agentNames} />

  let body: ReactNode
  if (error) {
    body = (
      <Callout role="alert" tone="failed" title="Cannot read overlaps" actions={<Button variant="secondary" size="sm" onClick={retry}><RefreshCw aria-hidden />Retry</Button>}>
        {error}
      </Callout>
    )
  } else if (loading) {
    body = slow && <TableSkeleton />
  } else if (grid.files.length === 0) {
    body = <NoOverlaps live={grid.live} workspace={workspaceName} hidden={grid.hidden} onShowAll={() => setOwner('')} ended={ended} />
  } else {
    body = (
      <section aria-label="Shared files" className="flex min-w-0 flex-col gap-3">
        <div className="flex min-w-0 flex-col gap-1">
          <h2 className="text-title text-text">
            {grid.files.length === 1 ? '1 file is' : `${grid.files.length} files are`} changed by more than one live session
          </h2>
          <p className="truncate text-ui-sm text-muted">
            {groups.length === 1 && groups[0].owner === viewer ? `${grid.sessions.length} of your sessions` : `${plural(grid.sessions.length, 'session', 'sessions')} of ${words.format(people)}`}
            {' '}in <span className="text-text">{workspaceName}</span>
          </p>
        </div>
        <div className="min-w-0 overflow-clip rounded-card border border-transparent bg-canvas shadow-card">
            <OverlapTable
              label="Shared files by session"
              files={grid.files}
              columns={columns}
              bands={bands}
              selected={file?.path}
              onSelect={pick}
              onEdit={(path) => pick(path)}
              editLabel={(path, run) => `${runLabel(run)} changes ${path}`}
              onFold={(key, fold) => setFolded((now) => {
                const next = new Set(now)
                if (fold) next.add(key)
                else next.delete(key)
                return next
              })}
            />
        </div>
        {grid.hidden > 0 && (
          <p className="flex flex-wrap items-center gap-x-2 text-ui-sm text-muted">
            {grid.hidden === 1 ? '1 shared file between other people is hidden.' : `${grid.hidden} shared files between other people are hidden.`}
            <Button variant="link" size="sm" onClick={() => setOwner('')}>Show everyone</Button>
          </p>
        )}
      </section>
    )
  }

  return (
    <>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-y-auto px-4 pt-3 pb-4">
        {summary}
        {notices}
        {body}
      </div>
      {docked ? (
        <SidePanel label="Shared file" tab={<><Layers2 />Shared file</>}>
          {detail || <p className="px-4 pt-4 text-ui-sm text-muted">A file two live sessions change opens here.</p>}
        </SidePanel>
      ) : detail && (
        <Dialog open onOpenChange={(open) => !open && pick('')}>
          <DialogContent aria-describedby={undefined} className="gap-0 px-0">
            <DialogHeader className="px-4"><DialogTitle>Shared file</DialogTitle></DialogHeader>
            {detail}
          </DialogContent>
        </Dialog>
      )}
    </>
  )
}

function NoOverlaps({ live, workspace, hidden, onShowAll, ended }: {
  live: number
  workspace: string
  hidden: number
  onShowAll: () => void
  ended: ReturnType<typeof useLastEnded>
}) {
  const runs = useStore((s) => s.runs)
  const ctx = useStateContext()
  const pair = ended?.runs.map((id) => runs[id]).filter(Boolean) ?? []
  return (
    <div className="mx-auto flex w-full max-w-170 flex-col items-center gap-4">
      <EmptyState
        framed
        className="w-full"
        icon={<Layers2 />}
        title="No overlaps"
        action={hidden > 0 && <Button variant="secondary" size="sm" onClick={onShowAll}>Show everyone</Button>}
      >
        {hidden > 0
          ? `${plural(hidden, 'shared file is', 'shared files are')} only between other people.`
          : `${plural(live, 'live session', 'live sessions')} in ${workspace}. No two change the same file.`}
      </EmptyState>
      {ended && pair.length === 2 && (
        <div className={cn(well, 'flex w-full flex-col gap-1.5 rounded-panel px-3 py-2.5 text-ui-sm')}>
          <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-text">
            <span>Last overlap ended <RelativeTime at={ended.time} />:</span>
            {ended.files[0] && <PathName path={ended.files[0]} className="min-w-0" />}
            {ended.files.length > 1 && <span className="text-muted">and {plural(ended.files.length - 1, 'other file', 'other files')}</span>}
          </p>
          {pair.map((run) => {
            const shown = presentRun(run, ctx)
            return (
              <span key={run.id} className="flex min-w-0 items-center gap-2 text-muted">
                <StatusMark tone={stateTone[shown.state]} mark={markOf(shown)} size={12} />
                <span className="truncate">{runLabel(run)}</span>
              </span>
            )
          })}
        </div>
      )}
      <p className="max-w-145 text-center text-ui-sm text-muted">
        When two live sessions change the same file, it shows here and on both session cards. Their agents are told as they work.
      </p>
    </div>
  )
}

function TableSkeleton() {
  return (
    <div role="status" aria-label="Loading overlaps" className="flex flex-col gap-3">
      <Skeleton className="h-2.5 w-60 rounded-full" />
      <div className="flex flex-col overflow-clip rounded-card bg-canvas shadow-card">
        {[0, 1, 2].map((row) => (
          <div key={row} className="flex h-14 items-center gap-6 border-b border-seam px-3.5 last:border-b-0">
            <Skeleton className="h-2.5 w-48 rounded-full" />
            <Skeleton className="ml-auto h-1.5 w-12 rounded-full" />
            <Skeleton className="h-1.5 w-12 rounded-full" />
          </div>
        ))}
      </div>
    </div>
  )
}
