import { useEffect, useState } from 'react'
import { toast } from 'sonner'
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
import { PackageX } from '@/components/icons'
import { Callout } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { Spinner } from '@/components/ui/spinner'
import { keptReason } from '@/components/unpublished-branches'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { useReturnFocus } from '@/lib/hooks'
import { runLabel } from '@/lib/status'
import type { PublishRefusal } from '@/lib/types'
import { focusRingShown } from '@/lib/utils'
import { sameIdentity, useStore } from '@/store'

// Mirrors publishOutcomeWords in cmd/cloudfield/runs.go.
const kept: Record<PublishRefusal['outcome'], string> = {
  'commit-failed': 'the final commit failed',
  'publish-failed': 'the final publish failed',
  refused: 'refused: over the workspace’s size bound',
  'branch-moved': 'a member moved the branch',
  'branch-deleted': 'a member deleted the branch',
  'checkout-kept': 'the server keeps its checkout',
}

/** Deletes the checkout Cloudfield kept for a session, after a fresh read lists each branch's kept work and why. */
export function DiscardDialog() {
  const returnFocus = useReturnFocus()
  const runID = useStore((s) => s.paletteRunID)
  const run = useStore((s) => (s.paletteRunID ? s.runs[s.paletteRunID] : undefined))
  const close = useStore((s) => s.closePaletteDialog)
  const [held, setHeld] = useState<PublishRefusal[]>()
  const [readError, setReadError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()

  useEffect(() => {
    if (!runID) return
    let live = true
    api.runGet(runID).then(
      (fresh) => live && setHeld(fresh.publish_refusals?.filter((refusal) => refusal.kept) ?? []),
      (err: unknown) => live && setReadError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [runID])

  const discard = async () => {
    if (!runID) return
    const same = sameIdentity()
    setBusy(true)
    setError(undefined)
    try {
      await api.runDiscard(runID)
      if (!same()) return
      useStore.getState().patchRun(runID, { publish_refusals: undefined })
      toast.success('Discarded the kept checkout', { description: run && runLabel(run) })
      close()
    } catch (err) {
      setError(`Discard failed: ${errorSentence(err)}`)
    } finally {
      setBusy(false)
    }
  }

  return (
    <AlertDialog open onOpenChange={(open) => !open && !busy && close()}>
      <AlertDialogContent {...returnFocus} size="md" className="grid-rows-[auto_minmax(0,1fr)_auto]">
        <AlertDialogHeader className="min-w-0" icon={<PackageX />}>
          <AlertDialogTitle>Discard this session’s kept checkout?</AlertDialogTitle>
          {run && <p className="truncate text-ui font-medium text-text" title={runLabel(run)}>{runLabel(run)}</p>}
          <AlertDialogDescription>
            Discard deletes every kept checkout for this session. Any work saved only there will be lost. Workspace branches and session history stay.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <div className="flex min-h-0 min-w-0 flex-col gap-2 overflow-y-auto text-ui-sm">
          {!held && !readError && <p className="flex items-center gap-2 text-muted"><Spinner />Reading what the checkout holds…</p>}
          {readError && <Callout role="alert" tone="failed">Could not read what the checkout holds: {readError}</Callout>}
          {held?.length === 0 && <p className="text-ui text-text">Cloudfield keeps no checkout for this session now, so there is nothing to discard.</p>}
          {held && held.length > 0 && (
            <ul aria-label="What discarding deletes" className="flex flex-col gap-2">
              {held.map((refusal, index) => (
                <li key={index} className="flex min-w-0 flex-col gap-1">
                  <span className="break-words">
                    {refusal.outcome === 'checkout-kept'
                      ? <>In the checkout of <Code>{refusal.branch}</Code>:</>
                      : <>Branch <Code>{refusal.branch}</Code>: {kept[refusal.outcome]}{refusal.head && <>, commit <Code>{refusal.head}</Code></>}</>}
                  </span>
                  {refusal.error && <CodeBlock className="max-h-40 overflow-y-auto px-2 py-1.5 break-words whitespace-pre-wrap">{keptReason(refusal.error)}</CodeBlock>}
                </li>
              ))}
            </ul>
          )}
          {error && <Callout role="alert" tone="failed">{error}</Callout>}
        </div>
        <AlertDialogFooter escapeHint={!busy}>
          {/* Radix AlertDialog focuses Cancel when the confirmation opens. */}
          <AlertDialogCancel className={focusRingShown} disabled={busy}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="danger"
            aria-busy={busy || undefined}
            aria-disabled={busy || undefined}
            disabled={!held?.length}
            onClick={(event) => {
              event.preventDefault()
              if (!busy) void discard()
            }}
          >
            {busy && <Spinner className="text-current" />}
            Discard
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
