import { useEffect, useId, useRef } from 'react'
import { ChevronRight, FileDiff } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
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

/** Above the composer, so the box under it never moves: the diff is not current, or could not be read. */
export function ChangesNote({ run, go }: { run: RunRecord; go: RunNavigation['go'] }) {
  const snapshot = useStore((s) => s.diffs[run.id]?.snapshots[0] ?? s.diffs[run.id]?.persisted)
  const error = useStore((s) => s.diffs[run.id]?.persistedError)
  if (run.status === 'merged' || run.status === 'abandoned') return null
  if (!snapshot && error) {
    return (
      <Callout role="alert" tone="failed" actions={<Button size="sm" variant="secondary" onClick={() => void readPersistedDiff(useStore, api, run)}>Retry</Button>}>
        Changes could not be read: {error}
      </Callout>
    )
  }
  if (!snapshot?.notCurrent) return null
  return (
    <Callout role="status" tone="failed" actions={<Button size="sm" variant="secondary" onClick={() => go('changes', undefined, { diff: 'current' })}>Review</Button>}>
      <span className="[text-wrap:pretty]">{notCurrentLine(snapshot.notCurrent)}</span>
      <SessionReported text={snapshot.notCurrent.reported} />
    </Callout>
  )
}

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

  const snapshot = latest ?? persisted
  if (!checkout || snapshot?.notCurrent || !snapshot?.files.length) return null
  const open = (params: Record<string, string>) => go('changes', undefined, params)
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
      <div className="col-start-5 row-start-2 flex min-w-0 items-center">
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
