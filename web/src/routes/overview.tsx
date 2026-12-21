import { useMemo } from 'react'
import { Button } from '@/components/ui/button'
import { PageBody } from '@/components/ui/page-body'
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
      <ViewHeader title="All workspaces" />
      <div className="min-h-0 flex-1 overflow-y-auto md:[scrollbar-gutter:stable_both-edges]">
        <PageBody className="gap-4 md:pt-12">
          <div className="flex min-w-0 flex-col gap-1.5 pb-2">
            <p aria-hidden className="text-page-title text-text max-md:hidden">All workspaces</p>
            {runs.length > 0 && <p className="text-ui text-muted">{runs.length} {runs.length === 1 ? 'session' : 'sessions'}{partial && ' shown'}</p>}
          </div>
          <WaitingLaunches />
          <RunList runs={runs} empty="No sessions yet" />
          {older.left > 0 && (
            <Button variant="quiet" size="sm" className="self-start" disabled={older.reading} onClick={older.more}>Show older ({older.left})</Button>
          )}
        </PageBody>
      </div>
    </div>
  )
}

registerRoute('overview', Overview)
