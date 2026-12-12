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

// Mirrors publishOutcomeWords in cmd/aether/runs.go.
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
      toast.success('Discarded the kept checkout')
      close()
    } catch (err) {
      setError(`Discard failed: ${errorSentence(err)}`)
    } finally {
      setBusy(false)
    }
  }

  return (
    <AlertDialog open onOpenChange={(open) => !open && !busy && close()}>
      <AlertDialogContent {...returnFocus} className="max-h-[calc(100dvh-2rem)] max-w-[min(520px,calc(100%-2rem))] grid-rows-[auto_minmax(0,1fr)_auto]">
        <AlertDialogHeader className="min-w-0">
          <AlertDialogTitle>Discard this session’s kept checkout?</AlertDialogTitle>
          {run && <p className="truncate text-ui-sm font-medium" title={runLabel(run)}>{runLabel(run)}</p>}
          <AlertDialogDescription>
            Discarding deletes the session’s kept checkout and the work below, which no branch holds. The branches and the session’s history stay, and Resume then starts a new sandbox on the branch, without this work.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <div className="flex min-h-0 min-w-0 flex-col gap-2 overflow-y-auto text-ui-sm">
          {!held && !readError && <p className="flex items-center gap-2 text-muted"><Spinner className="size-3" />Reading what the checkout holds…</p>}
          {readError && <p role="alert" className="break-words text-state-failed">Could not read what the checkout holds: {readError}</p>}
          {held?.length === 0 && <p>Cloudfield keeps no checkout for this session now, so there is nothing to discard.</p>}
          {held && held.length > 0 && (
            <ul aria-label="What discarding deletes" className="flex flex-col gap-2">
              {held.map((refusal) => (
                <li key={refusal.branch} className="flex min-w-0 flex-col gap-1">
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
          {error && <p role="alert" className="break-words text-state-failed">{error}</p>}
        </div>
        <AlertDialogFooter>
          {/* Radix AlertDialog focuses Cancel when the confirmation opens. */}
          <AlertDialogCancel className={focusRingShown} disabled={busy}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            disabled={busy || !held?.length}
            onClick={(event) => {
              event.preventDefault()
              void discard()
            }}
          >
            {busy && <Spinner className="size-3 text-current" />}
            {busy ? 'Discarding…' : 'Discard'}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
