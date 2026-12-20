import { useMemo } from 'react'
import { Button } from '@/components/ui/button'
import { outcomeHeld } from '@/lib/needs-you'
import { runLabel } from '@/lib/status'
import { useStore } from '@/store'
import { useHeldRuns } from '@/store/run-history'
import type { RunRecord } from '@/store/runs'

/** A request card's lineage for an attached subsession: its outcome is the lead's, the request is the person's. */
export function leadLine(run: RunRecord | undefined) {
  return run?.parent_run_id && outcomeHeld(run) ? <LeadLine lead={run.parent_run_id} /> : undefined
}

function LeadLine({ lead }: { lead: string }) {
  useHeldRuns(useMemo(() => [lead], [lead]))
  const navigate = useStore((s) => s.navigate)
  const label = useStore((s) => (s.runs[lead] ? runLabel(s.runs[lead]) : lead))
  return (
    <p className="mt-0.5 flex min-w-0 items-baseline gap-1 text-ui-sm text-muted">
      <span className="shrink-0">Subsession of</span>
      <Button variant="link" size="sm" title={label} className="h-auto min-w-0 shrink p-0 font-normal" onClick={() => navigate('run', { runId: lead })}>
        <span className="truncate">{label}</span>
      </Button>
    </p>
  )
}
