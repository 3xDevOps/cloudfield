import { useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode } from 'react'
import { ChevronRight, FileSymlink, Folder, FolderOpen, Lock } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { ListRow } from '@/components/ui/list-row'
import { useMediaQuery, coarsePointer } from '@/lib/hooks'
import { chevronTurn, cn } from '@/lib/utils'
import { EntryMenu } from '@/routes/files/entry-menu'
import { ExplorerToolbar } from '@/routes/files/explorer-toolbar'
import { type Entry, useExplorer } from '@/routes/files/explorer-provider'
import { indent, useExpansion, useListing } from '@/routes/files/explorer-state'
import { FileIcon } from '@/routes/files/file-icon'
import { NameRow } from '@/routes/files/name-row'
import { Counts } from '@/routes/diff/patch-view'
import { childPath, isBaseBranch, parentPath } from '@/routes/files/sources'
import { useStore } from '@/store'

const lockedHint = 'Credential file. Files lists it but does not open, rename or move it; use the Environment terminal.'
const linkHint = 'Symlink. Files does not follow links; use the Environment terminal.'
const pendingHint = 'Empty folder: saved when a file is added'
const pageSize = 500
export const dropTargetClass = 'bg-accent-soft outline-1 -outline-offset-1 outline-accent'
const spacer = <span className="w-3.5 shrink-0" />
const noPaths: Touched = new Map()
// The row's `…` takes the place of what trails its name while the row is hovered or holds focus; a screen reader
// still hears it as part of the row's name.
const givesWay = 'flex items-center gap-1 pointer-fine:group-focus-within/row:sr-only pointer-fine:group-hover/row:sr-only'

/** The files this session changed, with their line counts. */
export type Touched = Map<string, { additions: number; deletions: number }>

interface View {
  openPath: string | null
  touched: Touched
  /** The one row Tab reaches. Empty: the first row, also when this path has no row. */
  tabStop: string
  coarse: boolean
}

/** One scope's files as a tree: the toolbar, then every folder read lazily
 * from the store's listings. The provider above owns what changes them. */
export function Explorer({ openPath, touched = noPaths, actions }: { openPath: string | null; touched?: Touched; actions?: ReactNode }) {
  const explorer = useExplorer()
  const { ops } = explorer
  const expansion = useExpansion()
  const coarse = useMediaQuery(coarsePointer)
  const focusPath = explorer.anchor ?? openPath
  const stop = focusPath === null ? '' : explorer.rowOf(focusPath)
  const tabStop = useStore((s) => (stop && explorer.isListed(s.trees, stop) ? stop : ''))
  useEffect(() => {
    if (openPath !== null) explorer.select(openPath)
  }, [openPath, ops.key('')])

  const keys = (event: KeyboardEvent<HTMLDivElement>) => {
    const row = event.target as HTMLElement
    if (row.getAttribute('role') !== 'treeitem') return
    const rows = [...event.currentTarget.querySelectorAll<HTMLElement>('[role=treeitem]')]
    const index = rows.indexOf(row)
    const path = row.dataset.path!
    const expanded = row.getAttribute('aria-expanded')
    const go = (next: HTMLElement | undefined) => {
      if (!next) return
      next.focus()
      explorer.select(next.dataset.path!, event.shiftKey ? 'range' : 'only')
    }
    const paths = explorer.selected.has(path) ? [...explorer.selected] : [path]
    const item = explorer.entry(path)
    switch (event.key) {
      case 'ArrowDown': go(rows[index + 1]); break
      case 'ArrowUp': go(rows[index - 1]); break
      case 'Home': go(rows[0]); break
      case 'End': go(rows.at(-1)); break
      case 'ArrowRight':
        if (expanded === 'false') expansion.set(ops.key(path), true)
        else if (expanded === 'true') go(rows[index + 1])
        break
      case 'ArrowLeft':
        if (expanded === 'true') expansion.set(ops.key(path), false)
        else go(rows.find((other) => other.dataset.path === parentPath(path)))
        break
      case 'F2':
        if (item && explorer.renamable(item)) explorer.rename(path)
        break
      case 'Delete':
        if (ops.can.remove || paths.every((each) => explorer.entry(each)?.pending)) explorer.remove(paths)
        break
      case 'Escape': explorer.clearSelection(); break
      case 'F10':
        if (!event.shiftKey) return
        row.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }))
        break
      case 'ContextMenu': row.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true })); break
      default: return
    }
    event.preventDefault()
  }

  return (
    <div data-dir="" className="flex min-h-full shrink-0 flex-col" {...explorer.dropHandlers}>
      <ExplorerToolbar actions={actions} />
      <div
        ref={explorer.tree}
        role="tree"
        aria-label={ops.rootLabel}
        aria-multiselectable
        className={cn('flex-1 rounded-control px-1 pb-2', explorer.dropTarget === '' && dropTargetClass)}
        onKeyDown={keys}
      >
        <Directory path="" depth={-1} view={{ openPath, touched, tabStop, coarse }} />
      </div>
    </div>
  )
}

function Directory({ path, depth, entry, first = false, view }: { path: string; depth: number; entry?: Entry; first?: boolean; view: View }) {
  const explorer = useExplorer()
  const { ops, naming } = explorer
  const expansion = useExpansion()
  const root = path === ''
  const expanded = root || expansion.open(ops.key(path), false)
  const listing = useListing(ops, path, expanded && !entry?.pending)
  const [limit, setLimit] = useState(pageSize)
  const listed = entry?.pending ? [] : listing?.entries ?? []
  explorer.show(path, listed)
  const names = new Set(listed.map((item) => item.name))
  const pending = explorer.pendingIn(path).filter((name) => !names.has(name))
  const creating = naming !== null && naming.kind !== 'rename' && naming.parent === path ? naming.kind : null
  const children = [
    ...pending.map((name): Entry => ({ name, kind: 'dir', size: 0, path: childPath(path, name), pending: true })),
    ...listed.slice(0, limit).map((item): Entry => ({ ...item, path: childPath(path, item.name) })),
  ]
  const empty = !listing?.loading && !listing?.error && children.length === 0 && !creating
  const body = (
    <>
      {creating && (
        <NameRow
          depth={depth + 1}
          label={creating === 'dir' ? 'New folder name' : 'New file name'}
          leading={<>{spacer}{creating === 'dir' ? <Folder /> : <FileIcon name="" />}</>}
          onCommit={explorer.commitName}
          onCancel={explorer.cancelNaming}
        />
      )}
      {children.map((child, index) =>
        child.kind === 'dir' ? (
          <Directory key={child.path} path={child.path} depth={depth + 1} entry={child} first={root && index === 0} view={view} />
        ) : (
          <Row key={child.path} entry={child} depth={depth + 1} first={root && index === 0} view={view} />
        ),
      )}
      {listed.length > limit && (
        <Button variant="quiet" size="sm" className="my-1" style={indent(depth + 2)} onClick={() => setLimit((shown) => shown + pageSize)}>
          Show {Math.min(pageSize, listed.length - limit)} more (of {listed.length})
        </Button>
      )}
      {listing?.loading && <p className="py-1 text-ui-sm text-muted" style={indent(depth + 2)}>Loading files…</p>}
      {listing?.error && (
        <p role="alert" className="flex flex-wrap items-center gap-x-2 py-1 text-ui-sm text-state-failed" style={indent(depth + 2)}>
          {listing.error}
          <Button variant="link" size="sm" onClick={() => useStore.getState().invalidateTree(ops.key(path))}>Retry</Button>
        </p>
      )}
      {empty && !root && <p className="py-1 text-ui-sm text-muted" style={indent(depth + 2)}>Empty</p>}
      {empty && root && listing && <RootEmpty />}
    </>
  )
  if (root) return body
  return (
    <div data-dir={path} className={cn('rounded-control', explorer.dropTarget === path && dropTargetClass)}>
      <Row entry={entry!} depth={depth} first={first} expanded={expanded} view={view} />
      {expanded && (
        <div
          role="group"
          className="relative before:absolute before:inset-y-0 before:left-(--guide) before:w-px before:bg-seam"
          style={{ '--guide': `${indent(depth).paddingLeft + 6.5}px` } as CSSProperties}
        >
          {body}
        </div>
      )}
    </div>
  )
}

function RootEmpty() {
  const explorer = useExplorer()
  const { ops } = explorer
  if (isBaseBranch(ops.source)) return <p className="px-2 py-3 text-ui text-muted">This branch has no files.</p>
  return (
    <div className="flex flex-col items-start gap-2 px-2 py-3">
      <p className="text-ui text-muted">No files yet.</p>
      <div className="flex gap-2">
        {ops.can.create && <Button size="sm" variant="secondary" onClick={() => explorer.create('', 'file')}>New file</Button>}
        {ops.can.upload && <Button size="sm" variant="secondary" disabled={explorer.transfers.busy} onClick={() => explorer.pickUpload('', false)}>Upload</Button>}
      </div>
    </div>
  )
}

function Row({ entry, depth, first, expanded, view }: { entry: Entry; depth: number; first: boolean; expanded?: boolean; view: View }) {
  const explorer = useExplorer()
  const { ops, naming, selected } = explorer
  const expansion = useExpansion()
  const [menu, setMenu] = useState(false)
  const row = useRef<HTMLButtonElement>(null)
  const { path, name } = entry
  const dir = entry.kind === 'dir'
  const link = entry.kind === 'link'
  const open = path === view.openPath
  useEffect(() => {
    if (open) row.current?.scrollIntoView({ block: 'nearest' })
  }, [open])
  useEffect(() => {
    if (row.current && explorer.takeFocus(path)) row.current.focus()
  })
  const icon = dir ? expanded ? <FolderOpen /> : <Folder /> : link ? <span role="img" aria-label="Symlink" title={linkHint} className="flex"><FileSymlink /></span> : <FileIcon name={name} />
  const leading = <>{dir ? <ChevronRight className={cn(chevronTurn, expanded && 'rotate-90')} /> : spacer}{icon}</>
  if (naming?.kind === 'rename' && naming.path === path) {
    return <NameRow depth={depth} label={`New name for ${name}`} initial={name} leading={leading} onCommit={explorer.commitName} onCancel={explorer.cancelNaming} />
  }
  const changed = dir ? folderCounts(view.touched, path) : view.touched.get(path)
  const draggable = !view.coarse && !entry.locked && explorer.renamable(entry)
  return (
    <ListRow
      ref={row}
      role="treeitem"
      data-path={path}
      aria-level={depth + 1}
      aria-selected={selected.has(path)}
      aria-expanded={dir ? expanded : undefined}
      aria-current={open || undefined}
      aria-keyshortcuts={[explorer.renamable(entry) && 'F2', (ops.can.remove || entry.pending) && 'Delete'].filter(Boolean).join(' ') || undefined}
      tabIndex={path === view.tabStop || (view.tabStop === '' && first) ? 0 : -1}
      selected={selected.has(path)}
      className={cn('select-none [-webkit-touch-callout:none]', open && 'font-medium')}
      style={indent(depth)}
      title={entry.pending ? pendingHint : name}
      draggable={draggable || undefined}
      onDragStart={draggable ? (event) => explorer.dragStart(path, event) : undefined}
      onDragEnd={draggable ? explorer.dragEnd : undefined}
      onClick={(event) => {
        if (event.metaKey || event.ctrlKey) return explorer.select(path, 'toggle')
        if (event.shiftKey) return explorer.select(path, 'range')
        explorer.select(path)
        if (dir) expansion.set(ops.key(path), !expanded)
        else if (!link) explorer.open(path, null, true)
      }}
      onDoubleClick={() => !dir && !link && explorer.open(path, null, false)}
      onContextMenu={(event) => {
        event.preventDefault()
        if (!selected.has(path)) explorer.select(path)
        setMenu(true)
      }}
      leading={leading}
      trailing={
        entry.locked ? (
          <span role="img" aria-label="Credential file" title={lockedHint} className={givesWay}><Lock /></span>
        ) : changed ? (
          <span
            role="img"
            aria-label={`Changed in this session: ${changed.additions} added, ${changed.deletions} removed`}
            title="Changed in this session"
            className={cn(givesWay, dir && 'text-icon-faint [&_*]:text-current')}
          >
            <Counts additions={changed.additions} deletions={changed.deletions} />
          </span>
        ) : undefined
      }
      hoverAction={<EntryMenu entry={entry} open={menu} onOpenChange={setMenu} />}
    >
      <span className={cn(entry.pending && 'text-muted italic')}>{name}</span>
    </ListRow>
  )
}

function folderCounts(touched: Touched, path: string): { additions: number; deletions: number } | undefined {
  let sum: { additions: number; deletions: number } | undefined
  for (const [file, counts] of touched) {
    if (!file.startsWith(`${path}/`)) continue
    sum = { additions: (sum?.additions ?? 0) + counts.additions, deletions: (sum?.deletions ?? 0) + counts.deletions }
  }
  return sum
}
