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
import { Code } from '@/components/ui/code'
import type { Command } from '@/lib/commands'
import { runLabel } from '@/lib/status'
import { focusRingShown } from '@/lib/utils'
import { useStore } from '@/store'
import { unfinishedChildren } from '@/store/children'
import type { RunRecord } from '@/store/runs'

export function RunCommandConfirmation({
  run,
  confirmation,
  onConfirm,
  onClose,
  onCloseAutoFocus,
}: {
  run: RunRecord
  confirmation: NonNullable<Command['confirm']>
  onConfirm: () => void
  onClose: () => void
  onCloseAutoFocus?: (event: Event) => void
}) {
  const runs = useStore((s) => s.runs)
  const children = confirmation.stopsChildren ? unfinishedChildren(runs, run) : []
  const stops = children.length === 1
    ? 'Its unfinished subsession stops too, with any sessions it started.'
    : `Its ${children.length} unfinished subsessions stop too, with any sessions they started.`
  const at = run.branch ? confirmation.body.indexOf(run.branch) : -1
  return (
    <AlertDialog open onOpenChange={(open) => { if (!open) onClose() }}>
      <AlertDialogContent
        className="max-w-[min(420px,calc(100%-2rem))]"
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <AlertDialogHeader>
          <AlertDialogTitle>{confirmation.title}</AlertDialogTitle>
          <AlertDialogDescription className="flex flex-col gap-1">
            <span className="font-medium text-text">{runLabel(run)}</span>
            <span>
              {at < 0 ? confirmation.body : <>{confirmation.body.slice(0, at)}<Code className="inline-block max-w-full">{run.branch}</Code>{confirmation.body.slice(at + run.branch.length)}</>}
            </span>
          </AlertDialogDescription>
        </AlertDialogHeader>
        {children.length > 0 && (
          <div className="flex flex-col gap-2 text-ui-sm">
            <p>{stops}</p>
          </div>
        )}
        <AlertDialogFooter>
          {/* Radix AlertDialog focuses Cancel when the confirmation opens. */}
          <AlertDialogCancel className={focusRingShown}>Cancel</AlertDialogCancel>
          <AlertDialogAction onClick={onConfirm}>
            {confirmation.action}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
