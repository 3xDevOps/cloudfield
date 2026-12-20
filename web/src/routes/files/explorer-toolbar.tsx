import type { ReactNode } from 'react'
import { ChevronsDownUp, Download, FilePlus, FolderPlus, RefreshCw, Upload } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { coarsePointer, tabRoomWhileUp, useMediaQuery } from '@/lib/hooks'
import { useExplorer } from '@/routes/files/explorer-provider'
import { useExpansion } from '@/routes/files/explorer-state'
import { baseName, isBaseBranch } from '@/routes/files/sources'

const baseHint = 'The base branch is view and edit only. Add files in My files or a session.'

/** Uploads into `dir`: a menu of files or a folder, or on touch straight to
 * the file picker. `blocked` shows it disabled, saying why. */
export function UploadButton({ dir, blocked, className }: { dir: string; blocked?: string; className?: string }) {
  const explorer = useExplorer()
  const coarse = useMediaQuery(coarsePointer)
  const button = (onClick?: () => void) => (
    <Button
      variant="secondary"
      size="sm"
      className={className}
      hint={blocked ?? `Upload to ${explorer.where(dir)}`}
      aria-disabled={blocked !== undefined || undefined}
      disabled={explorer.transfers.busy}
      onClick={onClick}
    >
      <Upload />
      Upload
    </Button>
  )
  if (blocked !== undefined) return button()
  if (coarse) return button(() => explorer.pickUpload(dir, false))
  return (
    <Menu>
      <MenuTrigger asChild>{button()}</MenuTrigger>
      <MenuContent align="start">
        <MenuItem onSelect={() => explorer.pickUpload(dir, false)}>Files…</MenuItem>
        <MenuItem onSelect={() => explorer.pickUpload(dir, true)}>Folder…</MenuItem>
      </MenuContent>
    </Menu>
  )
}

/** The actions on the selection, or on the root when nothing is selected;
 * with several rows selected, their count takes the place of New file and New
 * folder. A base branch shows the ones that add files disabled, saying where they work. */
export function ExplorerToolbar({ actions }: { actions?: ReactNode }) {
  const explorer = useExplorer()
  const { ops, target, selected, transfers } = explorer
  const expansion = useExpansion()
  const coarse = useMediaQuery(coarsePointer)
  const where = explorer.where(target)
  const paths = [...selected]
  const download = paths.length === 0 ? 'Select a file or folder' : `Download ${paths.length === 1 ? baseName(paths[0]!) : `${paths.length} items`}`
  const blocked = isBaseBranch(ops.source) ? baseHint : undefined
  return (
    <div ref={tabRoomWhileUp} role="toolbar" aria-label="File actions" className="sticky top-0 z-10 flex h-8 shrink-0 items-center gap-0.5 bg-chrome pr-1.5 pl-tab-1.5 coarse:h-12">
      {(ops.can.upload || blocked) && <UploadButton dir={target} blocked={blocked} className="mr-1" />}
      {paths.length > 1 ? (
        <span className="flex min-w-0 items-center gap-1.5 pl-1">
          <span className="truncate text-ui-sm text-muted">{paths.length} selected</span>
          <Button variant="quiet" size="sm" onClick={explorer.clearSelection}>Clear</Button>
        </span>
      ) : (
        <>
          {(ops.can.create || blocked) && (
            <Button
              variant="ghost"
              size="icon-sm"
              label="New file"
              hint={blocked ?? `New file in ${where}`}
              aria-disabled={blocked !== undefined || undefined}
              onClick={() => !blocked && explorer.create(target, 'file')}
            >
              <FilePlus />
            </Button>
          )}
          {(ops.can.mkdir || blocked) && (
            <Button
              variant="ghost"
              size="icon-sm"
              label="New folder"
              hint={blocked ?? `New folder in ${where}`}
              aria-disabled={blocked !== undefined || undefined}
              onClick={() => !blocked && explorer.create(target, 'dir')}
            >
              <FolderPlus />
            </Button>
          )}
        </>
      )}
      <span className="flex-1" />
      {ops.can.download && !coarse && (
        <Button
          variant="ghost"
          size="icon-sm"
          label="Download"
          hint={download}
          aria-disabled={paths.length === 0 || transfers.busy || undefined}
          onClick={() => paths.length > 0 && !transfers.busy && explorer.download(paths)}
        >
          <Download />
        </Button>
      )}
      <Button variant="ghost" size="icon-sm" label="Refresh" onClick={ops.refresh}>
        <RefreshCw />
      </Button>
      {!coarse && (
        <Button variant="ghost" size="icon-sm" label="Collapse all" onClick={expansion.collapseAll}>
          <ChevronsDownUp />
        </Button>
      )}
      {actions}
    </div>
  )
}
