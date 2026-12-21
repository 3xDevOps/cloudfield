import { Fragment, memo, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { flushSync } from 'react-dom'
import { VList } from 'virtua'
import { ChevronRight, MessageSquare } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { LineGutter } from '@/components/ui/line-gutter'
import { coarsePointer, useDrag, useMediaQuery } from '@/lib/hooks'
import { chevronTurn, cn } from '@/lib/utils'
import { CommentCard } from '@/routes/diff/comment-card'
import { linePrefix, type FileStatus, type PatchFile, type PatchLine } from '@/routes/diff/parse'
import { addComment, commentable, growComment, placeComments, reach, useFileComments, written, type ReviewComment } from '@/routes/diff/review'
import { FileIcon } from '@/routes/files/file-icon'

const largeFile = 500
/** A file whose patch text is longer than this starts closed, whatever its line count. */
const largeText = 256 * 1024

export function collapsedByDefault(file: PatchFile): boolean {
  return file.contentLines > largeFile || file.size > largeText || file.status === 'binary' || file.status === 'deleted'
}
const longLine = 3000
const noLines: PatchLine[] = []

const statusTag: Record<FileStatus, { word: string; tint: string } | undefined> = {
  added: { word: 'Added', tint: 'bg-diff-add-bg text-diff-add' },
  deleted: { word: 'Deleted', tint: 'bg-diff-del-bg text-diff-del' },
  modified: undefined,
  binary: { word: 'Binary', tint: '' },
}

const lineTint = {
  add: 'bg-diff-add-bg',
  del: 'bg-diff-del-bg',
  hunk: 'bg-accent/(--tone-wash) py-1.5 text-muted select-none',
  meta: 'text-muted select-none',
  context: '',
}

const signTint = { add: 'text-diff-add', del: 'text-diff-del', hunk: '', meta: '', context: '' }

const numberTint = { add: 'bg-diff-add-bg', del: 'bg-diff-del-bg', hunk: '', meta: '', context: '' }

// A picked or commented line keeps its add or remove tint under the accent's.
const markedTint = 'bg-[linear-gradient(var(--color-accent-soft),var(--color-accent-soft))]'

export function Counts({ additions, deletions }: { additions: number; deletions: number }) {
  return (
    <span className="shrink-0 tabular-nums">
      <span className="text-diff-add">+{additions}</span> <span className="text-diff-del">−{deletions}</span>
    </span>
  )
}

/** A path with its folder in `text-muted`; the folder gives way first, so the file's own name stays in sight. */
export function PathName({ path, className }: { path: string; className?: string }) {
  const slash = path.lastIndexOf('/') + 1
  return (
    <span className={cn('flex min-w-0 items-center', className)}>
      {slash > 0 && <span className="min-w-0 shrink-[1000] truncate text-muted">{path.slice(0, slash)}</span>}
      <span className="max-w-full shrink-0 truncate text-text">{path.slice(slash)}</span>
    </span>
  )
}

/** The run whose review a file's lines join, and the comparison on screen: '' for All changes, else its scope. */
interface ReviewTarget {
  runID: string
  scope: string
}

/** Without `onCollapsedChange` the file is always open and has no chevron. With `review` its lines take comments.
 * With `card` it is a card of its own; without, a plain block inside a box of the caller's. */
export const FilePatch = memo(function FilePatch({
  file,
  wrap,
  wrapWords = false,
  lineNumbers = false,
  collapsed = false,
  onCollapsedChange,
  onOpen,
  id,
  review,
  card = false,
}: {
  file: PatchFile
  wrap: boolean
  /** With `wrap`, lines break between words; only a token longer than the line breaks inside. */
  wrapWords?: boolean
  lineNumbers?: boolean
  collapsed?: boolean
  onCollapsedChange?: (path: string, collapsed: boolean) => void
  onOpen?: (path: string) => void
  id?: string
  review?: ReviewTarget
  card?: boolean
}) {
  const open = !onCollapsedChange || !collapsed
  const body = id ? `${id}-body` : undefined
  const last = useMemo(() => (open && lineNumbers ? lastLine(file.lines) : 0), [file, open, lineNumbers])
  const gutter = lineNumbers ? `calc(${Math.max(String(last).length, 2)}ch + 1rem)` : undefined
  const size = file.contentLines
  const runID = review?.runID ?? ''
  const comments = useFileComments(runID, file.path)
  const picker = useLinePicker(file, review, comments, open)
  // A long file's lines are virtual; its tab stop has to exist wherever the list is scrolled.
  const kept = useMemo(() => [picker.tab], [picker.tab])
  const noted = written(comments).length
  const tag = statusTag[file.status]
  // Comments start where the code does: after both number columns, the room for the `+` and the sign. A narrow
  // panel has no room to spare for that.
  const codeStart = gutter ? `calc(2 * ${gutter} + ${review ? '0.75rem + ' : ''}1.625rem)` : '1.625rem'

  const thread = (cards: React.ReactNode) => (
    <div
      className={cn('flex flex-col gap-2 py-2 pr-3 pl-(--code-start) font-sans whitespace-normal @max-[480px]:pl-3', !wrap && 'sticky left-0 w-[100cqw]')}
      style={{ '--code-start': codeStart } as React.CSSProperties}
    >
      {cards}
    </div>
  )
  const row = (line: PatchLine, index: number) => {
    const pinned = picker.threads.get(index)
    return (
      <Fragment key={index}>
        <Line
          line={line}
          index={index}
          wrap={wrap}
          wrapWords={wrapWords}
          gutter={gutter}
          review={review !== undefined}
          marked={picker.marked.has(index)}
          tab={index === picker.tab}
        />
        {pinned && thread(pinned.map(({ comment, start, end }) => (
          <CommentCard
            key={comment.id}
            runID={runID}
            comment={comment}
            lines={file.lines.slice(start, end + 1)}
            onRemoved={() => picker.focusLine(end)}
          />
        )))}
      </Fragment>
    )
  }

  const name = <PathName path={file.path} />
  return (
    <section id={id} aria-label={file.path} className={cn('scroll-mt-[var(--diff-top,0px)]', card ? 'px-2 pt-2' : 'border-b border-seam last:border-b-0')}>
      <div className={cn(card && 'rounded-card bg-canvas shadow-card overflow-clip forced-colors:outline-1 forced-colors:outline-solid')}>
      <header className={cn('sticky top-[var(--diff-top,0px)] z-10 flex h-10.5 min-w-0 items-center gap-1.5 bg-canvas pr-3 pl-2 text-ui coarse:h-11', open && 'border-b border-seam', !onCollapsedChange && 'pl-3')}>
        {onCollapsedChange && (
          <Button
            variant="ghost"
            size="icon-sm"
            label={open ? `Collapse ${file.path}` : `Expand ${file.path}`}
            aria-expanded={open}
            aria-controls={body}
            onClick={() => onCollapsedChange(file.path, open)}
          >
            <ChevronRight className={cn(chevronTurn, open && 'rotate-90')} />
          </Button>
        )}
        <span className="flex shrink-0 [&_svg]:size-3.5 [&_svg:not([class*='text-'])]:text-icon-faint"><FileIcon name={file.path} /></span>
        {onOpen ? (
          <Button variant="ghost" size="sm" hint="Open in Files" onClick={() => onOpen(file.path)} className="-ml-1 min-w-0 shrink px-1.5 font-normal">
            {name}
          </Button>
        ) : (
          <span className="ml-0.5 min-w-0 coarse:ml-2" title={file.path}>
            {name}
          </span>
        )}
        {tag && <Badge className={tag.tint}>{tag.word}</Badge>}
        <span className="ml-auto flex shrink-0 items-center gap-3 text-ui-sm">
          {noted > 0 && (
            <span className="flex items-center gap-1 text-muted tabular-nums">
              <MessageSquare aria-hidden className="size-3.5" />
              {noted}
              <span className="sr-only">{noted === 1 ? ' comment' : ' comments'}</span>
            </span>
          )}
          {!open && size > largeFile && (
            <span className="text-muted tabular-nums">{size} lines</span>
          )}
          {!open && size <= largeFile && file.size > largeText && (
            <span className="text-muted tabular-nums">{Math.round(file.size / 1024).toLocaleString('en-US')} KiB</span>
          )}
          <Counts additions={file.additions} deletions={file.deletions} />
        </span>
      </header>
      {open && (
        <div
          id={body}
          ref={picker.body}
          className={cn('font-code text-ui-sm', review && '@container', !wrap && 'overflow-x-auto overscroll-x-contain', picker.picking && 'select-none')}
          {...picker.handlers}
        >
          {picker.outdated.length > 0 && thread(picker.outdated.map((comment) => (
            <CommentCard key={comment.id} runID={runID} comment={comment} lines={comment.lines} outdated />
          )))}
          {size > largeFile ? (
            <VList data-slot="patch-lines" style={{ height: 'min(70dvh, 40rem)' }} data={file.lines} keepMounted={review ? kept : undefined}>
              {row}
            </VList>
          ) : (
            <div data-slot="patch-lines" className={cn('py-2', !wrap && 'w-max min-w-full')}>
              {file.lines.map(row)}
            </div>
          )}
        </div>
      )}
      </div>
    </section>
  )
})

interface Picked {
  anchor: number
  head: number
}

function lineOf(target: EventTarget): number {
  return Number((target as HTMLElement).closest<HTMLElement>('[data-line]')?.dataset.line ?? -1)
}

function inGutter(target: EventTarget): boolean {
  return (target as HTMLElement).closest('[data-slot="line-gutter"]') !== null
}

/** A range never leaves its hunk. `cursor` is the one line per file whose gutter the keyboard can reach. */
function useLinePicker(file: PatchFile, review: ReviewTarget | undefined, comments: ReviewComment[], open: boolean) {
  const coarse = useMediaQuery(coarsePointer)
  const body = useRef<HTMLDivElement>(null)
  const [picked, setPicked] = useState<Picked | null>(null)
  const live = useRef<Picked | null>(null)
  const dragging = useRef(false)
  const beginDrag = useDrag()
  const [cursor, setCursor] = useState(-1)
  const scope = review?.scope ?? ''
  // A closed file is never split into lines.
  const lines = open ? file.lines : noLines
  const { placed, outdated } = useMemo(() => placeComments(lines, comments, scope), [lines, comments, scope])
  const latest = useRef({ file, placed, review })
  latest.current = { file, placed, review }

  const threads = useMemo(() => {
    const at = new Map<number, typeof placed>()
    for (const entry of placed) at.set(entry.end, [...(at.get(entry.end) ?? []), entry])
    return at
  }, [placed])
  const marked = useMemo(() => {
    const lines = new Set<number>()
    const span = (a: number, b: number) => {
      for (let at = Math.min(a, b); at <= Math.max(a, b); at++) lines.add(at)
    }
    for (const entry of placed) span(entry.start, entry.end)
    if (picked) span(picked.anchor, picked.head)
    return lines
  }, [placed, picked])

  const pick = (next: Picked | null) => {
    live.current = next
    setPicked(next)
  }
  const focusLine = (index: number) => {
    flushSync(() => setCursor(index))
    body.current?.querySelector<HTMLElement>(`[data-line="${index}"] > [data-slot="line-gutter"]`)?.focus()
  }
  const comment = ({ anchor, head }: Picked) => {
    const { file: current, review: target } = latest.current
    if (!target) return
    addComment(target.runID, {
      path: current.path,
      scope: target.scope,
      lines: current.lines.slice(Math.min(anchor, head), Math.max(anchor, head) + 1),
    })
  }

  const handlers: React.HTMLAttributes<HTMLDivElement> | undefined = review && {
    onPointerDown: (event) => {
      if (event.button !== 0 || event.pointerType === 'touch' || !inGutter(event.target)) return
      const index = lineOf(event.target)
      const drag = beginDrag()
      dragging.current = true
      pick({ anchor: index, head: index })
      const end = (keep: boolean) => {
        const range = live.current
        drag.abort()
        dragging.current = false
        pick(null)
        if (keep && range && range.head !== range.anchor) comment(range)
      }
      window.addEventListener('pointerup', () => end(true), { signal: drag.signal })
      window.addEventListener('pointercancel', () => end(false), { signal: drag.signal })
    },
    onPointerOver: (event) => {
      const range = live.current
      if (!range || !dragging.current) return
      const index = lineOf(event.target)
      if (index < 0) return
      const head = reach(latest.current.file.lines, range.anchor, index)
      if (head !== range.head) pick({ anchor: range.anchor, head })
    },
    onClick: (event) => {
      const index = lineOf(event.target)
      if (index < 0) return
      if (!inGutter(event.target)) {
        if (coarse && commentable(file.lines[index])) focusLine(index)
        return
      }
      const range = live.current
      pick(null)
      setCursor(index)
      if (range) return comment(range)
      const growing = placed
        .filter((entry) => entry.comment.draft !== undefined && (event.shiftKey || (coarse && !entry.comment.body && !entry.comment.draft)))
        .at(-1)
      if (!growing) return comment({ anchor: index, head: index })
      const to = reach(file.lines, index < growing.start ? growing.start : growing.end, index)
      growComment(review.runID, growing.comment.id, {
        scope: review.scope,
        lines: file.lines.slice(Math.min(growing.start, to), Math.max(growing.end, to) + 1),
      })
    },
    onKeyDown: (event) => {
      if (!inGutter(event.target)) return
      if (event.key === 'Escape' && live.current) {
        event.preventDefault()
        pick(null)
      }
      if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
      event.preventDefault()
      const step = event.key === 'ArrowDown' ? 1 : -1
      const from = lineOf(event.target)
      let to = from + step
      if (event.shiftKey) {
        if (!commentable(file.lines[to])) return
        pick({ anchor: live.current?.anchor ?? from, head: to })
      } else {
        while (file.lines[to] && !commentable(file.lines[to])) to += step
        if (!file.lines[to]) return
        pick(null)
      }
      focusLine(to)
    },
    onBlur: (event) => {
      if (!dragging.current && !event.currentTarget.contains(event.relatedTarget)) pick(null)
    },
  }

  const tab = useMemo(() => (commentable(lines[cursor]) ? cursor : lines.findIndex(commentable)), [lines, cursor])

  return {
    body,
    handlers,
    threads,
    marked,
    outdated,
    picking: picked !== null,
    tab,
    focusLine,
  }
}

const Line = memo(function Line({
  line,
  index,
  wrap,
  wrapWords,
  gutter,
  review,
  marked,
  tab,
}: {
  line: PatchLine
  index: number
  wrap: boolean
  wrapWords: boolean
  gutter?: string
  /** The gutter keeps room for the `+`, and takes a click on a line that takes comments. */
  review: boolean
  marked: boolean
  /** This line's gutter is its file's tab stop. */
  tab: boolean
}) {
  const numbers = gutter && (
    <>
      <LineNumber value={line.old} width={gutter} marked={marked} className={numberTint[line.kind]} />
      <LineNumber value={line.new} width={review ? `calc(${gutter} + 0.75rem)` : gutter} marked={marked} className={cn(numberTint[line.kind], review && 'pr-5')} />
    </>
  )
  return (
    <div data-line={index} className={cn('group/line flex leading-5', !wrap && 'min-w-max', lineTint[line.kind], marked && markedTint)}>
      {review && commentable(line) ? (
        <LineGutter className="scroll-mb-14 coarse:scroll-mb-16" focusable={tab} label={`Comment on ${line.new === undefined ? `removed line ${line.old}` : `line ${line.new}`}`}>
          {numbers}
        </LineGutter>
      ) : numbers}
      {/* The sign sits in its own 18px column; a wrapped line hangs under the code, not under the sign. */}
      <code className={cn('min-w-0 flex-1 pr-2 pl-6.5 -indent-4.5', wrap ? cn('whitespace-pre-wrap', wrapWords ? '[overflow-wrap:anywhere]' : 'break-all') : 'whitespace-pre')}>
        <span className={cn('inline-block w-4.5 indent-0 select-none', signTint[line.kind])}>{linePrefix[line.kind]}</span>
        {line.text.length > longLine ? line.text.slice(0, longLine) : line.text || <br />}
        {line.text.length > longLine && (
          <span className="text-muted select-none"> … {(line.text.length - longLine).toLocaleString('en-US')} more characters</span>
        )}
      </code>
    </div>
  )
})

function LineNumber({ value, width, marked, className }: { value?: number; width: string; marked: boolean; className?: string }) {
  return (
    <span
      aria-hidden
      className={cn('shrink-0 px-2 text-right tabular-nums select-none', marked ? 'text-text' : 'text-icon-faint', className)}
      style={{ width }}
    >
      {value ?? ''}
    </span>
  )
}

function lastLine(lines: PatchLine[]): number {
  let last = 0
  for (const line of lines) last = Math.max(last, line.old ?? 0, line.new ?? 0)
  return last
}
