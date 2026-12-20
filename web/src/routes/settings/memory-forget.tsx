import { useEffect, useState } from 'react'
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
import { Callout } from '@/components/ui/callout'
import { stickyFooterClass } from '@/components/ui/dialog'
import { errorSentence } from '@/lib/format'
import type { MemoryForgetPreview, MemoryForgetResult } from '@/lib/memory-types'
import { cn } from '@/lib/utils'

export type ForgetTarget = {
  path: string
  /** Forget, or Drop for a quarantined entry. */
  verb: 'Forget' | 'Drop'
  /** What goes, from the server's preview (`confirm: false`). */
  preview: () => Promise<MemoryForgetResult>
  confirm: () => Promise<void>
}

function Lines({ lines }: { lines: string[] | null }) {
  if (!lines) return <p className="text-ui-sm text-muted">…</p>
  return (
    <ul className="flex flex-col gap-1 text-ui-sm text-muted">
      {lines.map((line) => <li key={line}>{line}</li>)}
    </ul>
  )
}

/** Forget is a purge with no Undo: the dialog names what goes and what stays before it runs. Rules uses it for a rule's words. */
export function ForgetDialog({ target, onClose, onCancel }: { target: ForgetTarget | null; onClose: () => void; onCancel: () => void }) {
  const [preview, setPreview] = useState<MemoryForgetPreview | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    setPreview(null)
    setError(null)
    if (!target) return
    let live = true
    target.preview().then((p) => live && setPreview(p.preview ?? null), (err: unknown) => live && setError(errorSentence(err)))
    return () => {
      live = false
    }
  }, [target])

  const run = async () => {
    if (!target) return
    setBusy(true)
    setError(null)
    try {
      await target.confirm()
      onClose()
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }

  const goes = preview && [
    `The entry and its ${preview.versions} ${preview.versions === 1 ? 'version' : 'versions'}.`,
    'Its search rows.',
    'Its lines in your log.',
    'The server keeps only its id and the time it was forgotten.',
    preview.earlier_wordings ? `Its earlier wordings (${preview.earlier_wordings}), from before each Edit.` : null,
    preview.shareable ? "Teammates' Assistants can no longer read it." : null,
  ].filter((line): line is string => line !== null)
  const stays = preview && [
    'Your current conversation keeps it until New conversation.',
    'The conversation where it was said keeps it until you delete that history.',
    'Sessions already started keep the text they were given.',
    'Copies a connected app or agent made.',
    'Server backups taken earlier; restoring one forgets it again.',
    preview.keeps_restriction ? 'The restriction: it shows on Rules as "Restriction kept" until you lift it.' : null,
  ].filter((line): line is string => line !== null)

  return (
    <AlertDialog open={target !== null} onOpenChange={(open) => !open && !busy && onCancel()}>
      <AlertDialogContent
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          ;(event.currentTarget as HTMLElement).querySelector<HTMLElement>('[data-slot=alert-dialog-cancel]')?.focus()
        }}
        onCloseAutoFocus={(event) => event.preventDefault()}
      >
        <AlertDialogHeader>
          <AlertDialogTitle className="break-all">{target ? `${target.verb} ${target.path}?` : ''}</AlertDialogTitle>
          <AlertDialogDescription asChild>
            <div className="flex flex-col gap-3">
              {target?.verb === 'Forget' && <p className="text-ui text-text">This cannot be undone. Forgotten entries are gone for good.</p>}
              <div className="flex flex-col gap-1">
                <h4 className="text-ui font-medium text-text">What goes</h4>
                <Lines lines={goes} />
              </div>
              <div className="flex flex-col gap-1">
                <h4 className="text-ui font-medium text-text">What stays</h4>
                <Lines lines={stays} />
              </div>
            </div>
          </AlertDialogDescription>
        </AlertDialogHeader>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <AlertDialogFooter escapeHint={!busy} className={cn(stickyFooterClass, 'max-sm:flex-col max-md:[&>button]:h-11')}>
          <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="danger"
            disabled={busy || preview === null}
            onClick={(event) => {
              event.preventDefault()
              void run()
            }}
          >
            {target?.verb === 'Drop' ? 'Drop for good' : 'Forget for good'}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
