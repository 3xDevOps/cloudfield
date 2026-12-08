import type { ReactNode } from 'react'
import { ChevronRight, FilePlus, FolderTree, Upload } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { useIsMobile } from '@/lib/breakpoints'
import { useElementSize } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { dropTargetClass } from '@/routes/files/explorer'
import { useExplorer } from '@/routes/files/explorer-provider'
import { UploadButton } from '@/routes/files/explorer-toolbar'
import { type Selection, baseName, sourceKey } from '@/routes/files/sources'
import { TransferStatus } from '@/routes/files/transfer-status'
import { useStore } from '@/store'

/** Below this the tree and an editor do not both fit in the pane. */
const besideWidth = 640

/** The tree beside the editor. A narrow pane, a panel or a phone, shows one
 * at a time in the same place, both kept mounted: the tree until a file is
 * open, then the editor, whose Files button goes back to the tree. */
export function FilesPane({
  tree,
  editor,
  open,
  browsing,
  onBrowsing,
}: {
  tree: ReactNode
  /** Given the way back to the tree when the pane is narrow. */
  editor: (browse?: () => void) => ReactNode
  open: Selection | null
  browsing: boolean
  onBrowsing: (browsing: boolean) => void
}) {
  const mobile = useIsMobile()
  const [pane, size] = useElementSize<HTMLDivElement>()
  const narrow = mobile || (size.width > 0 && size.width < besideWidth)
  const editing = narrow && open !== null && !browsing
  return (
    <div ref={pane} className="flex min-h-0 min-w-0 flex-1 flex-col">
      <div className="flex min-h-0 min-w-0 flex-1">
        <aside
          aria-label="Files"
          hidden={editing}
          className={cn('flex min-h-0 flex-col bg-chrome', narrow ? 'min-w-0 flex-1' : 'w-[280px] shrink-0 border-r border-seam pt-tab-0')}
        >
          {/* Beside the editor, the tree's column starts under the tab: its toolbar does not fit in 280px beside it. */}
          <div className={cn('tab-room-first flex min-h-0 flex-1 flex-col overflow-y-auto', !narrow && 'clear-of-tab')}>
            {narrow && open && (
              <Button variant="ghost" size="sm" className="m-1 max-w-[calc(100%-0.5rem-var(--main-tab-w,0px)*var(--tab-room,1))] self-end" aria-label={`Back to ${baseName(open.path)}`} onClick={() => onBrowsing(false)}>
                <span className="truncate">{baseName(open.path)}</span>
                <ChevronRight />
              </Button>
            )}
            {tree}
          </div>
          {!narrow && <TransferStatus />}
        </aside>
        {open ? (
          <div hidden={narrow && !editing} className={cn('flex min-h-0 min-w-0 flex-1', !narrow && 'clear-of-tab')}>
            {editor(narrow ? () => onBrowsing(true) : undefined)}
          </div>
        ) : (
          !narrow && <NoFileOpen />
        )}
      </div>
      {narrow && <TransferStatus />}
    </div>
  )
}

/** The editor's place while no file is open: where uploading works, a drop
 * target for the folder the toolbar acts in. */
function NoFileOpen() {
  const explorer = useExplorer()
  const { ops, target } = explorer
  if (!ops.can.upload) {
    return (
      <div className="flex min-w-0 flex-1 items-center justify-center">
        <EmptyState icon={<FolderTree />} title="Select a file to view it" />
      </div>
    )
  }
  return (
    <div
      data-dir={target}
      data-uploads-only
      className={cn('m-2 flex min-w-0 flex-1 items-center justify-center rounded-panel', explorer.dropTarget === target && dropTargetClass)}
      {...explorer.dropHandlers}
    >
      <EmptyState
        icon={<Upload />}
        title={<span className="[overflow-wrap:anywhere]">Drop files here to upload to {explorer.where(target)}</span>}
        action={
          <div className="flex flex-wrap justify-center gap-2">
            <UploadButton dir={target} />
            {ops.can.create && (
              <Button variant="secondary" size="sm" onClick={() => explorer.create(target, 'file')}>
                <FilePlus />
                New file
              </Button>
            )}
          </div>
        }
      />
    </div>
  )
}

/** Closes an open file, asking first when it has unsaved edits, and moves to
 * its neighbour among the tabs the view shows. True when the shown file changed. */
export function closeTab(tab: Selection, shown: Selection[]): boolean {
  const key = sourceKey(tab, tab.path)
  const state = useStore.getState()
  const draft = state.drafts[key]
  const dirty = Boolean(draft && (draft.content !== draft.baseContent || draft.saving))
  if (dirty && !window.confirm(`Discard unsaved changes to ${tab.path}?`)) return false
  if (dirty) state.clearDraft(key)
  const keys = shown.map((item) => sourceKey(item, item.path))
  const index = keys.indexOf(key)
  const wasActive = state.activeFileKey === key
  state.closeFileTab(key)
  if (!wasActive) return false
  const remaining = keys.filter((item) => item !== key)
  state.setActiveFileKey(remaining[Math.min(index, remaining.length - 1)] ?? null)
  return true
}
