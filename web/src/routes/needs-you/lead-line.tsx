import { useMemo } from 'react'
import { Button } from '@/components/ui/button'
import { outcomeHeld } from '@/lib/needs-you'
import { runLabel } from '@/lib/status'
import { useStore } from '@/store'
import { useHeldRuns } from '@/store/run-history'
import type { RunRecord } from '@/store/runs'

/** Names the lead of an attached subsession whose request lists in Needs you: its outcome is the lead's, the request is the person's. */
export function LeadLine({ run }: { run: RunRecord | undefined }) {
  const lead = run && outcomeHeld(run) ? run.parent_run_id : undefined
  useHeldRuns(useMemo(() => (lead ? [lead] : []), [lead]))
  const navigate = useStore((s) => s.navigate)
  const label = useStore((s) => (lead && s.runs[lead] ? runLabel(s.runs[lead]) : lead))
  if (!lead) return null
  return (
    <p className="mb-1 text-ui-sm text-muted">
      Subsession of{' '}
      <Button variant="link" size="sm" className="h-auto p-0 align-baseline" onClick={() => navigate('run', { runId: lead })}>{label}</Button>
    </p>
  )
}
