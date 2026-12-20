import { useEffect, useId, useRef } from 'react'
import { ChevronRight, FileDiff } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { chevronTurn, cn } from '@/lib/utils'
import { ChangedFileRow } from '@/routes/diff/file-list'
import { Counts } from '@/routes/diff/patch-view'
import { SessionReported } from '@/routes/diff/session-reported'
import type { RunNavigation } from '@/routes/run/header'
import { toggleSessionBar, trayItem, trayList } from '@/routes/run/session-bars'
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
      <div role="alert" className="col-span-full row-start-2 flex items-center gap-2 px-2 pt-1.5 text-ui-sm text-state-failed">
        <span className="min-w-0 flex-1 break-words">Changes could not be read: {error}</span>
        <Button variant="quiet" onClick={() => void readPersistedDiff(useStore, api, run)}>Retry</Button>
      </div>
    )
  }
  const open = (params: Record<string, string>) => go('changes', undefined, params)
  if (snapshot?.notCurrent) {
    return (
      <div role="status" className="col-span-full row-start-2 flex items-center gap-2 px-2 pt-1.5 text-ui-sm text-state-failed">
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
      className="contents"
    >
      <ul id={listID} hidden={!expanded} className={cn(trayList, 'py-1')}>
        {expanded && files.map((file) => (
          <li key={file.path}>
            <ChangedFileRow inset file={file} counts={!truncated} onOpen={(path) => open({ file: path })} />
          </li>
        ))}
      </ul>
      <div className="col-start-5 row-start-3 flex min-w-0 items-center">
        <Button
          variant="ghost"
          size="card"
          aria-label={`${files.length} ${files.length === 1 ? 'file' : 'files'} changed${truncated ? '' : ` +${totals.additions} −${totals.deletions}`}`}
          aria-expanded={expanded}
          aria-controls={listID}
          className={trayItem}
          onClick={() => toggleSessionBar(run.id, 'changes', !expanded)}
        >
          <FileDiff className="text-icon-faint" />
          <span className="tabular-nums">
            <span className="font-medium text-text">{files.length}</span>
            <span className="@max-[520px]/composer:hidden"> {files.length === 1 ? 'file' : 'files'}</span>
          </span>
          {!truncated && <span className="@max-[420px]/composer:hidden"><Counts {...totals} /></span>}
          <ChevronRight aria-hidden className={cn('size-3 text-icon-faint @max-[420px]/composer:hidden', chevronTurn, expanded && '-rotate-90')} />
        </Button>
        <Button variant="ghost" size="card" className="h-6.5 px-2 text-text coarse:h-11" onClick={() => open({ diff: 'current' })}>Review</Button>
      </div>
    </section>
  )
}
