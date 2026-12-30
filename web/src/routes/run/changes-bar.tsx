import { useEffect, useId, useRef } from 'react'
import { ChevronRight, FileDiff, RotateCw, TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CalloutRow } from '@/components/ui/callout'
import { noticeFold } from '@/components/ui/notice-actions'
import { api } from '@/lib/api'
import { clockTime } from '@/lib/format'
import { chevronTurn, cn } from '@/lib/utils'
import { ChangedFileRow } from '@/routes/diff/file-list'
import { Counts } from '@/routes/diff/patch-view'
import { SessionReported } from '@/routes/diff/session-reported'
import type { RunNavigation } from '@/routes/run/header'
import { shelfFold } from '@/routes/run/composer-fold'
import { shelfItem, shelfList, toggleSessionBar } from '@/routes/run/session-bars'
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
      <CalloutRow
        mark={<TriangleAlert />}
        tone="failed"
        title="Changes could not be read"
        inline={error}
        actions={<Button fold={noticeFold} size="sm" variant="secondary" onClick={() => void readPersistedDiff(useStore, api, run)}><RotateCw aria-hidden />Retry</Button>}
      >
        <p className="font-code">{error}</p>
      </CalloutRow>
    )
  }
  if (!snapshot?.notCurrent) return null
  const { since, error: failure, reported } = snapshot.notCurrent
  return (
    <CalloutRow
      mark={<TriangleAlert />}
      tone="failed"
      title="Diff not current"
      inline={<>since {clockTime(since)}: {failure}</>}
      actions={<Button fold={noticeFold} size="sm" variant="secondary" onClick={() => go('changes', undefined, { diff: 'current' })}><FileDiff aria-hidden />Review</Button>}
    >
      <p>{notCurrentLine(snapshot.notCurrent)}</p>
      <SessionReported text={reported} />
    </CalloutRow>
  )
}

/** The session's diff while it has files to list: none once the checkout is gone, or while the diff is not current. */
function useChangedFiles(run: RunRecord) {
  const snapshot = useStore((s) => s.diffs[run.id]?.snapshots[0] ?? s.diffs[run.id]?.persisted)
  // Closing a run removes its checkout; a failed or interrupted one keeps it until cleanup.
  const checkout = run.status !== 'merged' && run.status !== 'abandoned'
  return checkout && !snapshot?.notCurrent && snapshot?.files.length ? snapshot : undefined
}

/** In the strip under the composer's box, while the session has changed files. */
export function ReviewButton({ run, go }: { run: RunRecord; go: RunNavigation['go'] }) {
  if (!useChangedFiles(run)) return null
  return <Button variant="ghost" size="card" className="ml-auto h-6.5 px-2 text-text coarse:h-11" onClick={() => go('changes', undefined, { diff: 'current' })}>Review</Button>
}

export function ChangesBar({ run, go }: { run: RunRecord; go: RunNavigation['go'] }) {
  const latest = useStore((s) => s.diffs[run.id]?.snapshots[0])
  const persisted = useStore((s) => s.diffs[run.id]?.persisted)
  const error = useStore((s) => s.diffs[run.id]?.persistedError)
  const connected = useStore((s) => s.connection === 'live')
  const expanded = useStore((s) => s.changesOpen[run.id] === true)
  const listID = useId()
  const checkout = run.status !== 'merged' && run.status !== 'abandoned'
  const wasConnected = useRef(connected)
  useEffect(() => {
    // Before its first live snapshot the page may hold no replay cursor, so
    // a reconnect reads the newest one again.
    const back = connected && !wasConnected.current
    wasConnected.current = connected
    if (checkout && connected && !latest && (back || (persisted === undefined && !error))) void readPersistedDiff(useStore, api, run, back)
  }, [checkout, connected, latest, persisted, error, run])

  const snapshot = useChangedFiles(run)
  if (!snapshot) return null
  const { files, truncated } = snapshot
  const totals = diffTotals(files)!
  return (
    <section
      aria-label="Changes"
      title="Files changed in this session's worktree since its fork point"
      data-slot="changes-bar"
      className="contents"
    >
      <ul id={listID} hidden={!expanded} className={cn(shelfList, 'py-1')}>
        {expanded && files.map((file) => (
          <li key={file.path}>
            <ChangedFileRow inset file={file} counts={!truncated} onOpen={(path) => go('changes', undefined, { file: path })} />
          </li>
        ))}
      </ul>
      <Button
        variant="ghost"
        size="card"
        aria-label={`${files.length} ${files.length === 1 ? 'file' : 'files'} changed${truncated ? '' : ` +${totals.additions} −${totals.deletions}`}`}
        aria-expanded={expanded}
        aria-controls={listID}
        className={cn(shelfItem, 'col-start-3')}
        onClick={() => toggleSessionBar(run.id, 'changes', !expanded)}
      >
        <FileDiff className="text-icon-faint" />
        <span className="tabular-nums">
          <span className="font-medium text-text">{files.length}</span>
          <span className={shelfFold.words}> {files.length === 1 ? 'file' : 'files'}</span>
        </span>
        {!truncated && <span className={shelfFold.detail}><Counts {...totals} /></span>}
        <ChevronRight aria-hidden className={cn('size-3 text-icon-faint', shelfFold.detail, chevronTurn, expanded && '-rotate-90')} />
      </Button>
    </section>
  )
}
