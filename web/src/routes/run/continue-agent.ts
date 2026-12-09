import { useState } from 'react'
import { toast } from 'sonner'
import { ArrowRightLeft } from '@/components/icons'
import type { ExtraItem } from '@/components/run-actions'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { runLabel } from '@/lib/status'
import { useStore } from '@/store'
import { useCapability, useIsAdmin, useSelf, useStale } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

/** More → Continue in another agent…: opens New session on this session's work with a handoff task the server writes. */
export function useContinueInAnotherAgent(run: RunRecord): ExtraItem | null {
  const cap = useCapability()
  const supported = useStore((s) => s.info?.features?.includes('continue-run'))
  const self = useSelf(run.workspace_id)
  const admin = useIsAdmin()
  const stale = useStale()
  const [reading, setReading] = useState(false)
  const offered = supported && (self.id === run.member_id || admin) &&
    cap.hasMethod('run.continue.brief') && cap.hasMethod('run.launch') &&
    run.status !== 'provisioning' && (run.repos?.length ?? 0) <= 1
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
        useStore.getState().openLaunchWithTask(task, undefined, undefined, { run: run.id, workspace: run.workspace_id, title: runLabel(run) })
      }, (err: unknown) => {
        toast.error(`Could not write the handoff for this session: ${errorSentence(err)}`)
      }).finally(() => setReading(false))
    },
  }
}
