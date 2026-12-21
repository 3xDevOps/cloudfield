import { GitBranch } from '@/components/icons'
import { CopyButton } from '@/components/ui/copy-button'
import { workingBranch } from '@/lib/types'
import { cn } from '@/lib/utils'
import { AgentsBar } from '@/routes/run/agents-bar'
import { ChangesBar } from '@/routes/run/changes-bar'
import type { RunNavigation } from '@/routes/run/header'
import { PlanBar } from '@/routes/run/plan-bar'
import { SessionMeters } from '@/routes/run/session-meters'
import type { RunRecord } from '@/store/runs'

/** Under the composer's box: the branch, then to-dos, subagents, the sandbox's meters and changes; each list opens above them. */
export function SessionTray({ run, go, changes, active, openDetails }: { run: RunRecord; go: RunNavigation['go']; changes: boolean; active: boolean; openDetails: () => void }) {
  const branch = workingBranch(run)
  return (
    <div
      data-slot="composer-tray"
      className={cn('grid min-h-9 items-center px-1.5 pb-0.5', branch ? 'grid-cols-[minmax(6rem,max-content)_auto_auto_minmax(0,1fr)_max-content] @max-[420px]/composer:grid-cols-[minmax(4.5rem,max-content)_auto_auto_minmax(0,1fr)_max-content]' : 'grid-cols-[0_auto_auto_minmax(0,1fr)_max-content]')}
    >
      {branch && (
        <div className="col-start-1 row-start-2 flex h-9 min-w-0 items-center gap-1.5 pl-1 text-ui-sm" title={branch}>
          <GitBranch aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
          <code className="min-w-0 truncate font-code text-text">{branch}</code>
          <CopyButton text={branch} label="Copy branch name" className="shrink-0" />
        </div>
      )}
      {run.acp && <PlanBar runID={run.id} />}
      <AgentsBar runID={run.id} />
      <SessionMeters run={run} active={active} onOpen={openDetails} />
      {changes && <ChangesBar run={run} go={go} />}
    </div>
  )
}
