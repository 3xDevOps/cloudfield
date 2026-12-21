import { GitBranch, GitCommitHorizontal } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CopyButton } from '@/components/ui/copy-button'
import { cn } from '@/lib/utils'
import { AgentsBar } from '@/routes/run/agents-bar'
import { ChangesBar } from '@/routes/run/changes-bar'
import type { RunNavigation } from '@/routes/run/header'
import { PlanBar } from '@/routes/run/plan-bar'
import { trayItem } from '@/routes/run/session-bars'
import { SessionMeters } from '@/routes/run/session-meters'
import type { RunRecord } from '@/store/runs'

/**
 * Under the composer's box: the branch, which `onBranch` shows in Details, then to-dos, subagents, the sandbox's meters and
 * changes; each list opens above them.
 */
export function SessionTray({ run, go, changes, active, openDetails, repo, onBranch }: { run: RunRecord; go: RunNavigation['go']; changes: boolean; active: boolean; openDetails: () => void; repo: { checkout: string; base: string }; onBranch: () => void }) {
  const branch = repo.checkout
  const detached = branch === 'HEAD'
  const name = detached ? 'Detached HEAD' : branch
  return (
    <div
      data-slot="composer-tray"
      className={cn('grid min-h-9 items-center px-1.5 pb-0.5', branch ? 'grid-cols-[minmax(6rem,max-content)_auto_auto_minmax(0,1fr)_max-content] @max-[420px]/composer:grid-cols-[minmax(4.5rem,max-content)_auto_auto_minmax(0,1fr)_max-content]' : 'grid-cols-[0_auto_auto_minmax(0,1fr)_max-content]')}
    >
      {branch && (
        <div className="col-start-1 row-start-2 flex h-9 min-w-0 items-center">
          <Button
            variant="ghost"
            size="card"
            aria-label={`Branch details: ${name}`}
            hint={`${name}${repo.base ? `, based on ${repo.base}` : ''}. Show branch details`}
            className={cn(trayItem, 'shrink')}
            onClick={onBranch}
          >
            {detached ? <GitCommitHorizontal aria-hidden /> : <GitBranch aria-hidden />}
            {/* Shortened, the branch keeps its end, which tells branches apart. */}
            <code className="min-w-0 truncate font-code text-text [direction:rtl]"><span dir="ltr">{name}</span></code>
          </Button>
          {!detached && <CopyButton text={branch} label="Copy branch name" className="shrink-0" />}
        </div>
      )}
      {run.acp && <PlanBar runID={run.id} />}
      <AgentsBar runID={run.id} />
      <SessionMeters run={run} active={active} onOpen={openDetails} />
      {changes && <ChangesBar run={run} go={go} />}
    </div>
  )
}
