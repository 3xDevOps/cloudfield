import { useState } from 'react'
import type * as React from 'react'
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
import { runCommands, useCommandRunner, type Command } from '@/lib/commands'
import { focusRingShown } from '@/lib/utils'
import { saveComposerDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { useCapability, useSandboxServer, useSelf, useStale } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

const resumeIDs = new Set(['resume', 'resume-with-parent', 'resume-detached'])

/**
 * Resume for an ended session or an open one with no sandbox, through the same commands as More, named Retry after a
 * failed start. A refusal stays above the message box, or in the Terminal view's row, until the next press or Dismiss.
 * A subsession whose parent ended asks first whether to resume the parent too or this one on its own.
 */
export function useResumeAction(run: RunRecord): { action: { label: string; act: () => void; disabled: boolean } | null; dialog: React.ReactNode } {
  const paused = useStore((s) => s.pausedRuns[run.id])
  const predicting = useStore((s) => Boolean(s.predicting[run.id]))
  const members = useStore((s) => s.members)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const cap = useCapability()
  const self = useSelf(run.workspace_id)
  const stale = useStale()
  const perform = useCommandRunner({ onFailed: (error) => saveComposerDraft(run.id, { error }) })
  // runCommands reads the parent and the server's features outside React, and the choices it offers change with them.
  useStore((s) => (run.parent_run_id ? s.runs[run.parent_run_id] : undefined))
  useSandboxServer()
  const [busy, setBusy] = useState(false)
  const [choosing, setChoosing] = useState(false)
  const open = !isTerminal(run.status)
  if (open && run.sandbox?.state !== 'none') return { action: null, dialog: null }
  const label = open && run.sandbox?.error ? 'Retry' : 'Resume'
  const resumes = runCommands({ run, paused, cap, members, self, steerOthers, predicting, stale }).filter((command) => resumeIDs.has(command.id))
  const find = (id: string) => resumes.find((command) => command.id === id)
  const start = (command: Command) => {
    setChoosing(false)
    setBusy(true)
    saveComposerDraft(run.id, { error: undefined })
    void perform({ ...command, failed: label }).finally(() => setBusy(false))
  }
  const resume = find('resume')
  const alone = find('resume-detached')
  const withParent = find('resume-with-parent')
  if (!resume && !alone) return { action: null, dialog: null }
  return {
    action: { label, act: () => (resume ? start(resume) : setChoosing(true)), disabled: busy || stale || resume?.disabled === true },
    dialog: alone && (
      <AlertDialog open={choosing} onOpenChange={setChoosing}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Resume this subsession?</AlertDialogTitle>
            <AlertDialogDescription>{alone.confirm?.body}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className={focusRingShown}>Cancel</AlertDialogCancel>
            <AlertDialogAction variant={withParent ? 'secondary' : 'primary'} onClick={() => start(alone)}>Resume on its own</AlertDialogAction>
            {withParent && <AlertDialogAction variant="primary" onClick={() => start(withParent)}>Resume with its parent</AlertDialogAction>}
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    ),
  }
}
