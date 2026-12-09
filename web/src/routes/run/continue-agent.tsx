import { useMemo, useState } from 'react'
import { toast } from 'sonner'
import { ArrowRightLeft } from '@/components/icons'
import type { ExtraItem } from '@/components/run-actions'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { runLabel } from '@/lib/status'
import { useStore } from '@/store'
import { allowed } from '@/lib/permissions'
import { useCapability, useSelf, useStale } from '@/store/hooks'
import { useHeldRuns } from '@/store/run-history'
import type { RunRecord } from '@/store/runs'
import { RunLink } from '@/routes/run/child-runs'

/** More → Continue in another agent…: opens New session on this session's work with a handoff task the server writes. */
export function useContinueInAnotherAgent(run: RunRecord): ExtraItem | null {
  const cap = useCapability()
  const supported = useStore((s) => s.info?.features?.includes('continue-run'))
  const self = useSelf(run.workspace_id)
  const stale = useStale()
  const [reading, setReading] = useState(false)
  // As the server checks: its owner or an admin of its workspace, and not a subsession, whose parent takes its work.
  const offered = supported && allowed('handoff', self, { owner: run.member_id }) &&
    cap.hasMethod('run.continue.brief') && cap.hasMethod('run.launch') &&
    run.status !== 'provisioning' && !run.parent_run_id && (run.repos?.length ?? 0) <= 1
  if (!offered) return null
  return {
    id: 'continue-agent',
    label: 'Continue in another agent…',
    description: 'A new session picks up this work; this one closes',
    Icon: ArrowRightLeft,
    disabled: stale || reading,
    onSelect: () => {
      setReading(true)
      api.runContinueBrief(run.id).then((task) => {
        useStore.getState().openLaunchWithTask(task, undefined, undefined, { run: run.id, workspace: run.workspace_id, title: runLabel(run), harness: run.harness })
      }, (err: unknown) => {
        toast.error(`Could not write the handoff for this session: ${errorSentence(err)}`)
      }).finally(() => setReading(false))
    },
  }
}

/** The session this one continues, which it started from and closed. */
export function ContinuedFrom({ run }: { run: RunRecord }) {
  // A session closed long ago is named by its title once read.
  useHeldRuns(useMemo(() => (run.continued_from ? [run.continued_from] : []), [run.continued_from]))
  if (!run.continued_from) return null
  return (
    <nav aria-label="Continued from" className="flex min-w-0 items-center gap-1.5 border-b border-seam px-4 py-1 text-ui-sm text-muted">
      <ArrowRightLeft aria-hidden className="size-3.5 shrink-0" />
      <span className="shrink-0">Continued from</span>
      <RunLink runID={run.continued_from} />
    </nav>
  )
}
