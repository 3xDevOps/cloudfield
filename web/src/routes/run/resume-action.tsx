import { useState } from 'react'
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
import { runCommands, type Command } from '@/lib/commands'
import { useReturnFocus } from '@/lib/hooks'
import { resumeLabel, useResumeRun } from '@/lib/resume'
import { focusRingShown } from '@/lib/utils'
import { saveComposerDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { useCapability, useSandboxServer, useSelf, useStale } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

const resumeIDs = new Set(['resume', 'resume-with-parent', 'resume-detached'])

export interface ResumeAction {
  label: string
  act: () => void
  disabled: boolean
}

/**
 * Resume for an ended session or an open one with no sandbox or one being released. A refusal stays above the message
 * box, or in the Terminal view's row, until the next press or Dismiss; where neither is on screen (`inline` false) it is
 * a toast.
 */
export function useResumeAction(run: RunRecord, inline = true): { action: ResumeAction | null } {
  const paused = useStore((s) => s.pausedRuns[run.id])
  const predicting = useStore((s) => Boolean(s.predicting[run.id]))
  const members = useStore((s) => s.members)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const cap = useCapability()
  const self = useSelf(run.workspace_id)
  const stale = useStale()
  const resume = useResumeRun(inline ? { onFailed: (error) => saveComposerDraft(run.id, { error }) } : undefined)
  // runCommands reads the parent and the server's features outside React, and the choices it offers change with them.
  useStore((s) => (run.parent_run_id ? s.runs[run.parent_run_id] : undefined))
  useSandboxServer()
  const [busy, setBusy] = useState(false)
  if (!isTerminal(run.status) && run.sandbox?.state !== 'none' && run.sandbox?.state !== 'releasing') return { action: null }
  if (!runCommands({ run, paused, cap, members, self, steerOthers, predicting, stale }).some((command) => resumeIDs.has(command.id))) return { action: null }
  const act = () => {
    setBusy(true)
    saveComposerDraft(run.id, { error: undefined })
    void resume(run).finally(() => setBusy(false))
  }
  return { action: { label: resumeLabel(run), act, disabled: busy || stale } }
}

/** The question useResumeRun asks before a subsession whose parent ended resumes. */
export function ResumeChoice() {
  const choice = useStore((s) => s.resumeChoice)
  const returnFocus = useReturnFocus()
  if (!choice) return null
  const close = (command?: Command) => {
    useStore.getState().setResumeChoice(null)
    choice.choose(command)
  }
  return (
    <AlertDialog open onOpenChange={(open) => !open && close()}>
      <AlertDialogContent {...returnFocus}>
        <AlertDialogHeader>
          <AlertDialogTitle>Resume this subsession?</AlertDialogTitle>
          <AlertDialogDescription className="whitespace-pre-line">{choice.alone.confirm?.body}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel className={focusRingShown}>Cancel</AlertDialogCancel>
          <AlertDialogAction variant={choice.withParent ? 'secondary' : 'primary'} onClick={() => close(choice.alone)}>Resume on its own</AlertDialogAction>
          {choice.withParent && <AlertDialogAction variant="primary" onClick={() => close(choice.withParent)}>Resume with its parent</AlertDialogAction>}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
