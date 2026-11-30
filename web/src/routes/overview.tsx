import { useMemo } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { RunList } from '@/components/run-list'
import { ViewHeader } from '@/components/view-header'
import { WaitingLaunches } from '@/components/waiting-launch'
import { registerRoute } from '@/routes/registry'
import { useStore } from '@/store'
import { useListedRuns } from '@/store/hooks'
import { useOlderRuns } from '@/store/run-history'
import { withoutSettled } from '@/store/selectors'

function Overview() {
  const listed = useListedRuns('')
  const runs = useMemo(() => withoutSettled(listed), [listed])
  const older = useOlderRuns('', false)
  // A failed subsession is a row here, and one the store has not read is missing.
  const partial = useStore((s) => older.left > 0 || Object.values(s.runs).some((run) => (run.subsessionsLeft?.failed ?? 0) > 0))
  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader
        title="All workspaces"
        titleAdornment={<Badge>{runs.length} sessions{partial && ' shown'}</Badge>}
      />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <WaitingLaunches />
        <RunList runs={runs} empty="No sessions yet." />
        {older.left > 0 && (
          <div className="flex h-8 items-center px-3 sm:px-4">
            <Button variant="link" size="sm" disabled={older.reading} onClick={older.more}>Show older ({older.left})</Button>
          </div>
        )}
      </div>
    </div>
  )
}

registerRoute('overview', Overview)
