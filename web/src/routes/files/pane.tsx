import type { ReactNode } from 'react'
import { ArrowLeft, FolderTree } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { useIsMobile } from '@/lib/breakpoints'
import { useElementSize } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { type Selection, baseName, sourceKey } from '@/routes/files/sources'
import { TransferStatus } from '@/routes/files/transfer-status'
import { useStore } from '@/store'

/** Below this the tree and an editor do not both fit in the pane. */
const besideWidth = 640

/** The tree beside the editor. A narrow pane, a panel or a phone, shows one
 * at a time in the same place, both kept mounted: the tree until a file is
 * open, then the editor, whose Browse goes back to the tree. */
export function FilesPane({
  tree,
  editor,
  open,
  browsing,
  onBrowsing,
}: {
  tree: ReactNode
  /** Given Browse when the pane is narrow. */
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
          className={cn('flex min-h-0 flex-col overflow-y-auto bg-chrome', narrow ? 'min-w-0 flex-1' : 'w-[280px] shrink-0 border-r border-seam')}
        >
          {narrow && open && (
            <Button variant="ghost" size="sm" className="m-1 self-start" onClick={() => onBrowsing(false)}>
              <ArrowLeft />
              <span className="truncate">Back to {baseName(open.path)}</span>
            </Button>
          )}
          {tree}
        </aside>
        {open ? (
          <div hidden={narrow && !editing} className="flex min-h-0 min-w-0 flex-1">
            {editor(narrow ? () => onBrowsing(true) : undefined)}
          </div>
        ) : (
          !narrow && (
            <div className="flex min-w-0 flex-1 items-center justify-center">
              <EmptyState icon={<FolderTree />} title="No file open">Pick a file in the tree to read or edit it.</EmptyState>
            </div>
          )
        )}
      </div>
      <TransferStatus />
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
