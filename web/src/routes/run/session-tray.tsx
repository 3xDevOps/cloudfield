import { GitBranch } from '@/components/icons'
import { CopyButton } from '@/components/ui/copy-button'
import { workingBranch } from '@/lib/types'
import { AgentsBar } from '@/routes/run/agents-bar'
import { ChangesBar, ReviewButton } from '@/routes/run/changes-bar'
import type { RunNavigation } from '@/routes/run/header'
import { PlanBar } from '@/routes/run/plan-bar'
import { SessionMeters } from '@/routes/run/session-meters'
import type { RunRecord } from '@/store/runs'

/** In the shelf over the composer's box: to-dos, subagents and changed files; each list opens above them. */
export function SessionShelf({ run, go, changes }: { run: RunRecord; go: RunNavigation['go']; changes: boolean }) {
  return (
    <>
      {run.acp && <PlanBar runID={run.id} />}
      <AgentsBar runID={run.id} />
      {changes && <ChangesBar run={run} go={go} />}
    </>
  )
}

/** Under the composer's box: the branch, the sandbox's meters in the room the branch leaves, and Review. */
export function SessionTray({ run, go, changes, active, openDetails }: { run: RunRecord; go: RunNavigation['go']; changes: boolean; active: boolean; openDetails: () => void }) {
  const branch = workingBranch(run)
  return (
    <div data-slot="composer-tray" className="flex min-h-9 items-center px-1.5 pb-0.5">
      {branch && (
        <div className="flex h-9 max-w-[50%] min-w-24 items-center gap-1.5 pl-1 text-ui-sm" title={branch}>
          <GitBranch aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
          <code className="min-w-0 truncate font-code text-text">{branch}</code>
          <CopyButton text={branch} label="Copy branch name" className="shrink-0" />
        </div>
      )}
      <SessionMeters run={run} active={active} onOpen={openDetails} />
      {changes && <ReviewButton run={run} go={go} />}
    </div>
  )
}
