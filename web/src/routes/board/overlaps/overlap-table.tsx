import { useLayoutEffect, useState, type ReactNode } from 'react'
import { ChevronsDownUp, ChevronsUpDown } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { StatusMark } from '@/components/ui/status-dot'
import { Tooltip } from '@/components/ui/tooltip'
import { useIsMobile } from '@/lib/breakpoints'
import { markOf, presentRun, runLabel, stateLabel, stateTone } from '@/lib/status'
import type { Member } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import type { SharedFile } from '@/routes/board/overlaps/model'
import { Counts, PathName } from '@/routes/diff/patch-view'
import { useStateContext } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

/** One column: a session, or an owner's folded sessions. */
export interface Column {
  key: string
  runs: RunRecord[]
}

/** An owner's sessions over their columns. */
export interface Band {
  owner: string
  name: string
  /** "your" or "Bob’s", for the fold button's name. */
  whose: string
  /** The viewer's own band, which shows no avatar. */
  you: boolean
  member?: Member
  columns: number
  folded: boolean
  sessions: number
}

const sticky = 'sticky left-0 z-1 bg-canvas'
// An opaque fill over the canvas, so cells scrolled under the sticky file column stay hidden.
const selectedFill = 'bg-canvas bg-[linear-gradient(var(--selection),var(--selection))]'

/**
 * The small table of shared files by sessions, the same wherever an overlap shows: one row per file, its folder
 * dimmed; one column per session; a cell draws that session's edit as a sky bar as long as its share of the
 * largest edit, over `+a -d`. The file column stays put while the sessions scroll sideways.
 */
export function OverlapTable({ label, files, columns, bands, selected, onSelect, onEdit, editLabel, head, onFold }: {
  label: string
  files: SharedFile[]
  columns: Column[]
  bands?: Band[]
  selected?: string
  onSelect?: (path: string) => void
  onEdit: (path: string, run: RunRecord) => void
  editLabel: (path: string, run: RunRecord) => string
  /** A column's heading in place of the session's title, such as "This session". */
  head?: (run: RunRecord) => ReactNode
  onFold?: (owner: string, folded: boolean) => void
}) {
  const mobile = useIsMobile()
  const largest = Math.max(1, ...files.flatMap((file) => Object.values(file.edits).map((edit) => (edit ? edit.additions + edit.deletions : 0))))
  const [scroller, setScroller] = useState<HTMLDivElement | null>(null)
  const [more, setMore] = useState(false)
  // Overlay scrollbars show nothing at rest, so the right edge fades while sessions sit past it.
  useLayoutEffect(() => {
    if (!scroller) return
    const measure = () => setMore(scroller.scrollLeft < scroller.scrollWidth - scroller.clientWidth - 1)
    measure()
    scroller.addEventListener('scroll', measure, { passive: true })
    const observer = new ResizeObserver(measure)
    observer.observe(scroller)
    if (scroller.firstElementChild) observer.observe(scroller.firstElementChild)
    return () => {
      scroller.removeEventListener('scroll', measure)
      observer.disconnect()
    }
  }, [scroller])
  if (mobile) return <PhoneList label={label} files={files} sessions={columns.flatMap((column) => column.runs)} onSelect={onSelect} onEdit={onEdit} editLabel={editLabel} />
  return (
    <div
      ref={setScroller}
      role="region"
      aria-label={label}
      tabIndex={-1}
      data-more={more || undefined}
      className="min-w-0 overflow-x-auto overscroll-x-contain [scrollbar-width:thin] data-more:[mask-image:linear-gradient(to_left,transparent,black_2rem)]"
    >
      <table className="min-w-full border-separate border-spacing-0 text-ui-sm">
        <thead>
          {bands && (
            <tr>
              <th aria-hidden className={cn(sticky, 'border-b border-seam')} />
              {bands.map((band) => (
                <th key={band.owner} colSpan={band.columns} scope="colgroup" className="h-8 border-b border-l border-seam px-2 font-normal">
                  {/* Held beside the file column, so a band wider than the view keeps its name and fold in sight. */}
                  <span className="sticky left-50 flex w-fit max-w-full min-w-0 items-center gap-1.5">
                    {!band.you && <Avatar name={band.name} member={band.member} size="header" />}
                    <span className="min-w-0 truncate text-text">{band.name}</span>
                    {band.sessions > 1 && onFold && (
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        label={band.folded ? `Show ${band.whose} ${band.sessions} sessions` : `Fold ${band.whose} sessions`}
                        aria-expanded={!band.folded}
                        onClick={() => onFold(band.owner, !band.folded)}
                      >
                        {band.folded ? <ChevronsUpDown className="rotate-90" /> : <ChevronsDownUp className="rotate-90" />}
                      </Button>
                    )}
                  </span>
                </th>
              ))}
            </tr>
          )}
          <tr>
            <th scope="col" className={cn(sticky, 'h-9 min-w-48 border-b border-seam px-3.5 text-left align-bottom font-normal text-icon-faint')}>
              <span className="block pb-2">File</span>
            </th>
            {columns.map((column) => (
              <th key={column.key} scope="col" className="w-48 min-w-36 border-b border-l border-seam px-2 py-2 align-bottom font-normal">
                {column.runs.length === 1 ? <SessionHead run={column.runs[0]} title={head?.(column.runs[0])} /> : (
                  <span className="block text-muted tabular-nums">{column.runs.length} sessions</span>
                )}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {files.map((file) => {
            const picked = file.path === selected
            const sessions = Object.keys(file.edits).length
            const meta = `${sessions} sessions / ${file.people} ${file.people === 1 ? 'person' : 'people'}`
            return (
              <tr key={file.path} className="group/row">
                <th scope="row" className={cn(sticky, 'border-b border-seam p-0 text-left font-normal group-last/row:border-b-0', picked ? selectedFill : onSelect && 'group-hover/row:bg-hover')}>
                  {/* Sized by the column, not by its path, so a long path truncates instead of pushing the sessions away. */}
                  <div className="w-0 min-w-full">
                  {onSelect ? (
                    <Button
                      variant="ghost"
                      className={cn(focusRingInset, 'h-auto w-full min-w-0 flex-col items-start gap-0.5 rounded-none px-3.5 py-2 text-left font-normal hover:not-aria-disabled:bg-transparent coarse:h-auto', picked && 'font-medium')}
                      // The folder and the name are separate boxes, which a browser would name with a space between.
                      aria-label={`${file.path}, ${meta}`}
                      hint={file.path}
                      aria-current={picked || undefined}
                      onClick={() => onSelect(file.path)}
                    >
                      <PathName path={file.path} className="max-w-full text-ui" />
                      <span className="text-ui-sm text-muted tabular-nums">{meta}</span>
                    </Button>
                  ) : (
                    <span className="flex min-h-11 min-w-0 items-center px-3.5" title={file.path}><PathName path={file.path} className="max-w-full" /></span>
                  )}
                  </div>
                </th>
                {columns.map((column) => (
                  <td key={column.key} className={cn('border-b border-l border-seam px-2 text-center group-last/row:border-b-0', picked ? 'bg-selection' : onSelect && 'group-hover/row:bg-hover')}>
                    <Cell file={file} column={column} largest={largest} onEdit={onEdit} editLabel={editLabel} />
                  </td>
                ))}
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

function Cell({ file, column, largest, onEdit, editLabel }: {
  file: SharedFile
  column: Column
  largest: number
  onEdit: (path: string, run: RunRecord) => void
  editLabel: (path: string, run: RunRecord) => string
}) {
  const editors = column.runs.filter((run) => run.id in file.edits)
  if (editors.length === 0) return null
  const edits = editors.map((run) => file.edits[run.id])
  const known = edits.every(Boolean)
  const additions = edits.reduce((n, edit) => n + (edit?.additions ?? 0), 0)
  const deletions = edits.reduce((n, edit) => n + (edit?.deletions ?? 0), 0)
  const mark = (
    <span className="flex flex-col items-center gap-1">
      <span aria-hidden className="h-1.5 rounded-full bg-accent" style={{ width: known ? `${Math.min(64, Math.max(12, Math.round(((additions + deletions) / largest) * 64)))}px` : '12px' }} />
      {known ? <Counts additions={additions} deletions={deletions} /> : <span className="text-muted">Changed</span>}
    </span>
  )
  if (editors.length > 1) return <span className="inline-flex flex-col items-center gap-1 py-2">{mark}<span className="text-muted tabular-nums">{editors.length} sessions</span></span>
  return (
    <Button
      variant="ghost"
      size="sm"
      className="h-auto py-1.5 font-normal coarse:h-auto"
      aria-label={editLabel(file.path, editors[0])}
      onClick={() => onEdit(file.path, editors[0])}
    >
      {mark}
    </Button>
  )
}

/** The phone's table: one file per row, the sessions that change it under it. A row that selects is one button; otherwise each session is. */
function PhoneList({ label, files, sessions, onSelect, onEdit, editLabel }: {
  label: string
  files: SharedFile[]
  sessions: RunRecord[]
  onSelect?: (path: string) => void
  onEdit: (path: string, run: RunRecord) => void
  editLabel: (path: string, run: RunRecord) => string
}) {
  const ctx = useStateContext()
  const row = 'h-auto w-full rounded-none font-normal coarse:h-auto'
  return (
    <ul aria-label={label} className="flex flex-col">
      {files.map((file) => {
        const lines = sessions.filter((run) => run.id in file.edits).map((run) => {
          const shown = presentRun(run, ctx)
          const edit = file.edits[run.id]
          const line = (
            <>
              <StatusMark tone={stateTone[shown.state]} mark={markOf(shown)} size={12} />
              <span className="min-w-0 flex-1 truncate text-left">{runLabel(run)}</span>
              {edit ? <Counts additions={edit.additions} deletions={edit.deletions} /> : <span>Changed</span>}
            </>
          )
          return onSelect
            ? <span key={run.id} className="flex min-w-0 items-center gap-2 text-ui-sm text-muted">{line}</span>
            : <Button key={run.id} variant="ghost" className={cn(row, 'justify-start gap-2 px-4 text-ui-sm coarse:min-h-11')} aria-label={editLabel(file.path, run)} onClick={() => onEdit(file.path, run)}>{line}</Button>
        })
        return (
          <li key={file.path} className="border-b border-seam last:border-b-0">
            {onSelect ? (
              <Button variant="ghost" className={cn(row, 'flex-col items-stretch gap-1.5 px-4 py-3 text-left')} aria-label={file.path} onClick={() => onSelect(file.path)}>
                <PathName path={file.path} className="text-ui font-medium" />
                {lines}
              </Button>
            ) : (
              <>
                <PathName path={file.path} className="px-4 pt-3 pb-1 text-ui" />
                {lines}
              </>
            )}
          </li>
        )
      })}
    </ul>
  )
}

/** A session's column heading: its title on two lines at most, then its state and agent. */
export function SessionHead({ run, title }: { run: RunRecord; title?: ReactNode }) {
  const ctx = useStateContext()
  const shown = presentRun(run, ctx)
  const name = runLabel(run)
  return (
    <span className="flex min-w-0 flex-col items-center gap-1">
      <Tooltip content={name}>
        <span className="line-clamp-2 text-center font-medium text-text">{title ?? name}</span>
      </Tooltip>
      <span className="flex min-w-0 items-center gap-1.5 text-muted">
        <StatusMark tone={stateTone[shown.state]} mark={markOf(shown)} size={12} />
        <span className="truncate">{stateLabel[shown.state]}</span>
        <AgentGlyph agent={run.harness} className="size-3.25 shrink-0 text-muted" />
      </span>
    </span>
  )
}
