import { type MouseEvent, useRef, useState } from 'react'
import { Confirm } from '@/components/confirm'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { errorSentence } from '@/lib/format'
import { useReturnFocus } from '@/lib/hooks'
import type { FileOps } from '@/routes/files/ops'
import { baseName, parentPath } from '@/routes/files/sources'
import { copyName, type Resolution, type TransferState } from '@/routes/files/transfers'
import { useStore } from '@/store'
import { followKey } from '@/store/files'

const Path = ({ children }: { children: string }) => <span className="font-code text-text">{children}</span>

const Paths = ({ paths }: { paths: string[] }) => (
  <ul className="max-h-40 overflow-y-auto font-code text-ui-sm text-text">
    {paths.map((path) => <li key={path}>{path}</li>)}
  </ul>
)

const named = (paths: string[]) => (paths.length === 1 ? baseName(paths[0]!) : `${paths.length} items`)

export function DeleteDialog({ ops, paths, folder, onDelete, focusAfter, onClose }: { ops: FileOps; paths: string[]; folder: boolean; onDelete: () => Promise<void>; focusAfter: () => void; onClose: () => void }) {
  const unsaved = useStore((s) => {
    const deleted = paths.map((path) => ({ from: ops.key(path) }))
    return s.fileTabs.filter((tab) => {
      const draft = s.drafts[tab.key]
      return draft && draft.content !== draft.baseContent && followKey(deleted, tab.key) === null
    }).length
  })
  const one = paths.length === 1
  return (
    <Confirm
      title={`Delete ${named(paths)}?`}
      description={
        one ? (
          <>
            <Path>{ops.shown(paths[0]!)}</Path>
            {folder ? ' and everything in it will be deleted.' : ' will be deleted.'} This cannot be undone.
          </>
        ) : (
          'These, and everything in the folders among them, will be deleted. This cannot be undone.'
        )
      }
      tone="danger"
      action="Delete"
      onConfirm={onDelete}
      focusAfter={focusAfter}
      onClose={onClose}
    >
      {!one && <Paths paths={paths.map(ops.shown)} />}
      {unsaved > 0 && (
        <p className="text-ui text-muted">
          {unsaved === 1 && one && !folder
            ? 'Its unsaved edits will be discarded.'
            : unsaved === 1
              ? 'An open file in it has unsaved edits, which will be discarded.'
              : `${unsaved} open files in it have unsaved edits, which will be discarded.`}
        </p>
      )}
    </Confirm>
  )
}

/** Moves to a folder typed as a path; folders it names that do not exist are made. */
export function MoveDialog({ ops, paths, onMove, focusAfter, onClose }: { ops: FileOps; paths: string[]; onMove: (dir: string) => Promise<void>; focusAfter: () => void; onClose: () => void }) {
  const [value, setValue] = useState(ops.shown(parentPath(paths[0]!)))
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const returnFocus = useReturnFocus()
  const moved = useRef(false)
  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent
        {...returnFocus}
        onCloseAutoFocus={(event) => {
          if (!moved.current) return returnFocus.onCloseAutoFocus(event)
          event.preventDefault()
          focusAfter()
        }}
      >
        <form
          className="contents"
          onSubmit={(event) => {
            event.preventDefault()
            setBusy(true)
            setError(null)
            const dir = value.trim().replace(/^~(?=\/|$)/, '').replace(/^\/+|\/+$/g, '')
            onMove(dir).then(() => {
              moved.current = true
              onClose()
            }, (err) => {
              setBusy(false)
              setError(errorSentence(err))
            })
          }}
        >
          <DialogHeader>
            <DialogTitle className="break-words">Move {named(paths)}</DialogTitle>
            <DialogDescription>Folders in the path that do not exist yet are made.</DialogDescription>
          </DialogHeader>
          <FormField label="To folder" error={error}>
            <Input value={value} placeholder={ops.rootLabel} autoCapitalize="none" autoComplete="off" spellCheck={false} onChange={(event) => setValue(event.target.value)} />
          </FormField>
          <DialogFooter>
            <Button type="button" variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={busy}>{busy ? 'Moving…' : 'Move'}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

export function ReplaceDialog({ conflicts, onResolve }: { conflicts: NonNullable<TransferState['conflicts']>; onResolve: (choice: Resolution) => void }) {
  const returnFocus = useReturnFocus()
  const { ops, dir, uploads } = conflicts
  const one = uploads.length === 1
  const files = one ? '1 file' : `${uploads.length} files`
  const folder = dir ? ops.shown(dir) : ops.rootLabel
  const copy = baseName(copyName(uploads[0]!.path, 1))
  // The dialog closes once the choice clears the conflicts, not on its own.
  const choose = (choice: Resolution) => (event: MouseEvent) => {
    event.preventDefault()
    onResolve(choice)
  }
  return (
    <AlertDialog open onOpenChange={() => onResolve('skip')}>
      <AlertDialogContent {...returnFocus}>
        <AlertDialogHeader>
          <AlertDialogTitle className="break-words">
            {ops.can.overwrite ? `Replace ${files} in ${folder}?` : `${files} already ${one ? 'exists' : 'exist'} in ${folder}`}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {one
              ? `Keep both saves the upload as ${copy}, or with the next free number.`
              : `Keep both saves each upload with a number added, such as ${copy}.`}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <Paths paths={uploads.map((upload) => upload.path)} />
        <AlertDialogFooter>
          <AlertDialogCancel>Skip</AlertDialogCancel>
          <AlertDialogAction autoFocus variant={ops.can.overwrite ? 'secondary' : 'primary'} onClick={choose('keep')}>Keep both</AlertDialogAction>
          {ops.can.overwrite && <AlertDialogAction variant="danger" onClick={choose('replace')}>Replace</AlertDialogAction>}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
