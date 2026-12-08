import { createContext, type ReactNode, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { matchKeybindingPress, parseKeybinding } from 'tinykeys'
import { ChevronRight, FilePlus, FileSearch as GoToFileIcon, FolderTree, Upload } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { Kbd } from '@/components/ui/kbd'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useIsMobile } from '@/lib/breakpoints'
import { useElementSize } from '@/lib/hooks'
import { formatKeys } from '@/lib/keybindings'
import { inModal } from '@/lib/keys'
import { cn, field } from '@/lib/utils'
import { dropTargetClass } from '@/routes/files/explorer'
import { useExplorer } from '@/routes/files/explorer-provider'
import { UploadButton } from '@/routes/files/explorer-toolbar'
import { QuickOpen } from '@/routes/files/quick-open'
import { FileSearch } from '@/routes/files/search'
import { type Selection, baseName, sourceKey } from '@/routes/files/sources'
import { TransferStatus } from '@/routes/files/transfer-status'
import { useStore } from '@/store'

/** Below this the tree and an editor do not both fit in the pane. */
const besideWidth = 640

export const goToFile = '$mod+P'
const findInFiles = '$mod+Shift+F'
// The key's code: on macOS Alt+Z types Ω.
export const wordWrap = 'Alt+KeyZ'
const pressed = (event: KeyboardEvent, keys: string) => matchKeybindingPress(event, parseKeybinding(keys)[0]!)

/** Opens Go to file, where the location can be searched. */
export const GoToFile = createContext<(() => void) | undefined>(undefined)

/** The tree beside the editor. A narrow pane, a panel or a phone, shows one
 * at a time in the same place, both kept mounted: the tree until a file is
 * open, then the editor, whose Files button goes back to the tree. Where the
 * location can be searched, Go to file and the Search side sit above the tree. */
export function FilesPane({
  location,
  tree,
  editor,
  open,
  browsing,
  onBrowsing,
  page = false,
}: {
  /** What picks the location, above both the tree and Search. */
  location?: ReactNode
  tree: ReactNode
  /** Given the way back to the tree when the pane is narrow. */
  editor: (browse?: () => void) => ReactNode
  open: Selection | null
  browsing: boolean
  onBrowsing: (browsing: boolean) => void
  /** Its keys answer anywhere on the page, not only while focus is inside it. */
  page?: boolean
}) {
  const explorer = useExplorer()
  const mobile = useIsMobile()
  const [pane, size] = useElementSize<HTMLDivElement>()
  const [side, setSide] = useState('tree')
  const [finding, setFinding] = useState(false)
  const query = useRef<HTMLInputElement>(null)
  const editorBox = useRef<HTMLDivElement>(null)
  const narrow = mobile || (size.width > 0 && size.width < besideWidth)
  const editing = narrow && open !== null && !browsing
  const searches = Boolean(explorer.ops.find && explorer.ops.search)
  const showSearch = () => {
    setSide('search')
    onBrowsing(true)
    // After a click's own focus move.
    requestAnimationFrame(() => {
      query.current?.focus()
      query.current?.select()
    })
  }
  const keys = (event: KeyboardEvent) => {
    if (finding || event.defaultPrevented || inModal(event.target)) return
    if (searches && pressed(event, goToFile)) setFinding(true)
    else if (searches && pressed(event, findInFiles)) showSearch()
    else if (pressed(event, wordWrap)) useStore.getState().toggleEditorWrap()
    else return
    event.preventDefault()
  }
  // The editor takes focus itself once it shows the file; a viewer leaves it on the file's pane.
  const focusOpened = () => {
    if (!editorBox.current?.contains(document.activeElement)) editorBox.current?.focus()
  }
  const latestKeys = useRef(keys)
  useLayoutEffect(() => {
    latestKeys.current = keys
  })
  useEffect(() => {
    if (!page) return
    const listen = (event: KeyboardEvent) => latestKeys.current(event)
    window.addEventListener('keydown', listen)
    return () => window.removeEventListener('keydown', listen)
  }, [page])
  return (
    <div ref={pane} className="flex min-h-0 min-w-0 flex-1 flex-col" onKeyDown={page ? undefined : (event) => keys(event.nativeEvent)}>
      <div className="flex min-h-0 min-w-0 flex-1">
        <aside
          aria-label="Files"
          hidden={editing}
          className={cn('flex min-h-0 flex-col bg-chrome', narrow ? 'tab-room-first min-w-0 flex-1' : 'w-[280px] shrink-0 border-r border-seam pt-tab-0 *:clear-of-tab')}
        >
          {/* Beside the editor, the column starts under the tab: its rows do not fit in 280px beside it. */}
          {narrow && open && (
            <Button variant="ghost" size="sm" className="m-1 max-w-[calc(100%-0.5rem-var(--main-tab-w,0px)*var(--tab-room,1))] self-end" aria-label={`Back to ${baseName(open.path)}`} onClick={() => onBrowsing(false)}>
              <span className="truncate">{baseName(open.path)}</span>
              <ChevronRight />
            </Button>
          )}
          {location}
          {searches && (
            <div className="flex shrink-0 items-center gap-1.5 pt-2 pr-2 pl-tab-2">
              <Button
                variant="ghost"
                hint={`Go to file · ${formatKeys(goToFile)}`}
                onClick={() => setFinding(true)}
                className={cn(field, 'min-w-0 flex-1 justify-start font-normal')}
              >
                <GoToFileIcon />
                <span className="flex h-5 min-w-0 flex-1 flex-wrap items-center justify-between gap-x-1.5 overflow-hidden">
                  <span className="truncate">Go to file</span>
                  <Kbd aria-hidden className="coarse:hidden">{formatKeys(goToFile)}</Kbd>
                </span>
              </Button>
              <Tabs value={side} onValueChange={(value) => (value === 'search' ? showSearch() : setSide(value))}>
                <TabsList look="segmented" aria-label="Side column">
                  <TabsTrigger value="tree">Files</TabsTrigger>
                  <TabsTrigger value="search" title={`Find in files · ${formatKeys(findInFiles)}`}>Search</TabsTrigger>
                </TabsList>
              </Tabs>
            </div>
          )}
          {/* Scroll padding as tall as the toolbar stuck at its top, so a row scrolled into view is not left under it. */}
          <div hidden={searches && side === 'search'} className="flex min-h-0 flex-1 scroll-pt-8 flex-col overflow-y-auto coarse:scroll-pt-12">{tree}</div>
          {searches && (
            <FileSearch ops={explorer.ops} hidden={side !== 'search'} input={query} onOpen={(target) => explorer.open(target.path, target, false)} />
          )}
          {!narrow && <TransferStatus />}
        </aside>
        {open ? (
          <div ref={editorBox} tabIndex={-1} hidden={narrow && !editing} className={cn('flex min-h-0 min-w-0 flex-1 outline-none', !narrow && 'clear-of-tab')}>
            <GoToFile.Provider value={searches ? () => setFinding(true) : undefined}>
              {editor(narrow ? () => onBrowsing(true) : undefined)}
            </GoToFile.Provider>
          </div>
        ) : (
          !narrow && <NoFileOpen />
        )}
      </div>
      {narrow && <TransferStatus />}
      {searches && (
        <QuickOpen
          open={finding}
          onOpenChange={setFinding}
          ops={explorer.ops}
          onOpen={(path) => explorer.open(path, { path }, false)}
          onOpened={focusOpened}
        />
      )}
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
