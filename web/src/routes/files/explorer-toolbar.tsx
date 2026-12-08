import { ChevronsDownUp, Download, FilePlus, FolderPlus, RefreshCw, Upload } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { useExplorer } from '@/routes/files/explorer-provider'
import { useExpansion } from '@/routes/files/explorer-state'
import { baseName } from '@/routes/files/sources'

/** The root's name and the actions on the selection, or on the root when
 * nothing is selected. A scope shows only the buttons it can ever use. */
export function ExplorerToolbar() {
  const explorer = useExplorer()
  const { ops, target, selected, transfers } = explorer
  const expansion = useExpansion()
  const coarse = useMediaQuery(coarsePointer)
  const where = explorer.where(target)
  const paths = [...selected]
  const download = paths.length === 0 ? 'Select a file or folder' : `Download ${paths.length === 1 ? baseName(paths[0]!) : `${paths.length} items`}`
  return (
    <div role="toolbar" aria-label="File actions" className="sticky top-0 z-10 flex h-8 shrink-0 items-center gap-0.5 bg-chrome pr-1 pl-3 coarse:h-12">
      <span className="min-w-0 flex-1 truncate text-ui-sm font-medium text-muted" title={ops.rootLabel}>{ops.rootLabel}</span>
      {ops.can.create && (
        <Button variant="ghost" size="icon-sm" label="New file" hint={`New file in ${where}`} onClick={() => explorer.create(target, 'file')}>
          <FilePlus />
        </Button>
      )}
      {ops.can.mkdir && (
        <Button variant="ghost" size="icon-sm" label="New folder" hint={`New folder in ${where}`} onClick={() => explorer.create(target, 'dir')}>
          <FolderPlus />
        </Button>
      )}
      {ops.can.upload && (coarse ? (
        <Button variant="ghost" size="icon-sm" label="Upload files" hint={`Upload to ${where}`} disabled={transfers.busy} onClick={() => explorer.pickUpload(target, false)}>
          <Upload />
        </Button>
      ) : (
        <Menu>
          <MenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" label="Upload" hint={`Upload to ${where}`} disabled={transfers.busy}>
              <Upload />
            </Button>
          </MenuTrigger>
          <MenuContent align="end">
            <MenuItem onSelect={() => explorer.pickUpload(target, false)}>Files…</MenuItem>
            <MenuItem onSelect={() => explorer.pickUpload(target, true)}>Folder…</MenuItem>
          </MenuContent>
        </Menu>
      ))}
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
    </div>
  )
}
