import { useRef, type ReactNode } from 'react'
import { Ellipsis } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import { copyText } from '@/lib/clipboard'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { type Entry, useExplorer } from '@/routes/files/explorer-provider'

const Shortcut = ({ children }: { children: string }) => <Kbd className="ml-auto coarse:hidden">{children}</Kbd>

/** A row's actions, behind its … button, a right click or a long press. With
 * several rows selected and this one among them, they act on all of them. */
export function EntryMenu({ entry, open, onOpenChange }: { entry: Entry; open: boolean; onOpenChange: (open: boolean) => void }) {
  const explorer = useExplorer()
  const { ops, selected, transfers } = explorer
  const coarse = useMediaQuery(coarsePointer)
  // A closing menu takes focus back to its button, which would close the
  // field an item has just opened; the field opens once the menu is gone.
  const afterClose = useRef<(() => void) | null>(null)
  const thenName = (start: () => void) => () => {
    afterClose.current = start
  }
  const { path } = entry
  const several = selected.size > 1 && selected.has(path)
  const paths = several ? [...selected] : [path]
  const dir = entry.kind === 'dir'
  const can = ops.can
  const renamable = explorer.renamable(entry)
  const removable = can.remove || entry.pending
  const copy = () => void copyText(paths.map(ops.shown).join('\n'), null)

  const groups: ReactNode[][] = several
    ? [
        [can.download && <MenuItem key="zip" disabled={transfers.busy} onSelect={() => explorer.download(paths)}>Download as zip</MenuItem>],
        [can.rename && <MenuItem key="move" onSelect={() => explorer.moveTo(paths)}>Move to…</MenuItem>, <MenuItem key="copy" onSelect={copy}>Copy paths</MenuItem>],
        [can.remove && <MenuItem key="delete" tone="danger" onSelect={() => explorer.remove(paths)}>Delete {paths.length} items<Shortcut>Del</Shortcut></MenuItem>],
      ]
    : [
        [
          entry.kind === 'file' && !entry.locked && <MenuItem key="open" onSelect={() => explorer.open(path)}>Open</MenuItem>,
          entry.kind === 'file' && !entry.locked && can.download && <MenuItem key="download" disabled={transfers.busy} onSelect={() => explorer.download(paths)}>Download</MenuItem>,
        ],
        dir
          ? [
              can.create && <MenuItem key="file" onSelect={thenName(() => explorer.create(path, 'file'))}>New file</MenuItem>,
              can.mkdir && !entry.pending && <MenuItem key="dir" onSelect={thenName(() => explorer.create(path, 'dir'))}>New folder</MenuItem>,
              can.upload && <MenuItem key="files" disabled={transfers.busy} onSelect={() => explorer.pickUpload(path, false)}>Upload files…</MenuItem>,
              can.upload && !coarse && !entry.pending && <MenuItem key="folder" disabled={transfers.busy} onSelect={() => explorer.pickUpload(path, true)}>Upload folder…</MenuItem>,
            ]
          : [],
        [dir && !entry.pending && can.download && <MenuItem key="zip" disabled={transfers.busy} onSelect={() => explorer.download(paths)}>Download as zip</MenuItem>],
        [
          renamable && <MenuItem key="rename" onSelect={thenName(() => explorer.rename(path))}>Rename<Shortcut>F2</Shortcut></MenuItem>,
          renamable && !entry.pending && <MenuItem key="move" onSelect={() => explorer.moveTo(paths)}>Move to…</MenuItem>,
          !entry.pending && <MenuItem key="copy" onSelect={copy}>Copy path</MenuItem>,
        ],
        [
          entry.pending
            ? <MenuItem key="discard" tone="danger" onSelect={() => explorer.discard(path)}>Discard</MenuItem>
            : removable && <MenuItem key="delete" tone="danger" onSelect={() => explorer.remove(paths)}>Delete<Shortcut>Del</Shortcut></MenuItem>,
        ],
      ]
  const shown = groups.map((group) => group.filter(Boolean)).filter((group) => group.length > 0)
  return (
    <Menu open={open} onOpenChange={onOpenChange}>
      {/* A closing menu, or a dialog it opened, focuses this button; the row takes it, since the tree's keys act on rows. */}
      <MenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" tabIndex={-1} label={`Actions for ${entry.name}`} onFocus={() => explorer.focusRow(path)}>
          <Ellipsis />
        </Button>
      </MenuTrigger>
      <MenuContent
        align="start"
        onCloseAutoFocus={(event) => {
          const start = afterClose.current
          afterClose.current = null
          if (!start) return
          event.preventDefault()
          start()
        }}
      >
        {shown.map((group, index) => [index > 0 && <MenuSeparator key={`separator-${index}`} />, ...group])}
      </MenuContent>
    </Menu>
  )
}
