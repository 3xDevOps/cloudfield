import { useEffect, useId, useRef } from 'react'
import { Button } from '@/components/ui/button'
import { WorkGroup } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import { cn } from '@/lib/utils'
import { ChangedFileRow } from '@/routes/diff/file-list'
import { Counts } from '@/routes/diff/patch-view'
import { SessionReported } from '@/routes/diff/session-reported'
import type { RunNavigation } from '@/routes/run/header'
import { sessionColumn } from '@/routes/run/session-rows'
import { useStore } from '@/store'
import { diffTotals, notCurrentLine, readPersistedDiff } from '@/store/diff'
import type { RunRecord } from '@/store/runs'

export function ChangesBar({ run, go }: { run: RunRecord; go: RunNavigation['go'] }) {
  const latest = useStore((s) => s.diffs[run.id]?.snapshots[0])
  const persisted = useStore((s) => s.diffs[run.id]?.persisted)
  const error = useStore((s) => s.diffs[run.id]?.persistedError)
  const connected = useStore((s) => s.connection === 'live')
  const expanded = useStore((s) => s.changesOpen[run.id] === true)
  const listID = useId()
  // Closing a run removes its checkout; a failed or interrupted one keeps it until cleanup.
  const checkout = run.status !== 'merged' && run.status !== 'abandoned'
  const wasConnected = useRef(connected)
  useEffect(() => {
    // Before its first live snapshot the page may hold no replay cursor, so
    // a reconnect reads the newest one again.
    const back = connected && !wasConnected.current
    wasConnected.current = connected
    if (checkout && connected && !latest && (back || (persisted === undefined && !error))) void readPersistedDiff(useStore, api, run, back)
  }, [checkout, connected, latest, persisted, error, run])

  if (!checkout) return null
  const snapshot = latest ?? persisted
  if (!snapshot && error) {
    return (
      <div role="alert" className={cn(sessionColumn, 'flex shrink-0 items-center gap-2 pb-2 text-ui-sm text-state-failed')}>
        <span className="min-w-0 flex-1 break-words">Changes could not be read: {error}</span>
        <Button variant="quiet" onClick={() => void readPersistedDiff(useStore, api, run)}>Retry</Button>
      </div>
    )
  }
  const open = (params: Record<string, string>) => go('changes', undefined, params)
  if (snapshot?.notCurrent) {
    return (
      <div role="status" className={cn(sessionColumn, 'flex shrink-0 items-center gap-2 pb-2 text-ui-sm text-state-failed')}>
        <div className="min-w-0 flex-1 break-words [text-wrap:pretty]">
          <span>{notCurrentLine(snapshot.notCurrent)}</span>
          <SessionReported text={snapshot.notCurrent.reported} />
        </div>
        <Button variant="link" size="sm" onClick={() => open({ diff: 'current' })}>Review</Button>
      </div>
    )
  }
  if (!snapshot?.files.length) return null
  const { files, truncated } = snapshot
  const totals = diffTotals(files)!
  return (
    <section
      aria-label="Changes"
      title="Files changed in this session's worktree since its fork point"
      data-slot="changes-bar"
      className={cn(sessionColumn, 'flex shrink-0 flex-col pb-2')}
    >
      <div className="flex flex-col rounded-control border border-seam bg-chrome px-2">
        <ul id={listID} hidden={!expanded} className="max-h-48 overflow-y-auto border-b border-seam py-1 max-md:max-h-[30dvh]">
          {expanded && files.map((file) => (
            <li key={file.path}>
              <ChangedFileRow inset file={file} counts={!truncated} onOpen={(path) => open({ file: path })} />
            </li>
          ))}
        </ul>
        <div className="flex min-w-0 items-center gap-3">
          <div className="min-w-0 flex-1">
            <WorkGroup
              summary={`${files.length} ${files.length === 1 ? 'file' : 'files'} changed`}
              trailing={truncated ? undefined : <Counts {...totals} />}
              expanded={expanded}
              controls={listID}
              opensUp
              onToggle={() => useStore.getState().toggleChanges(run.id)}
            />
          </div>
          <Button variant="link" size="sm" onClick={() => open({ diff: 'current' })}>Review</Button>
        </div>
      </div>
    </section>
  )
}
