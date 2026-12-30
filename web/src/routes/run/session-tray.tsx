import { GitBranch, GitCommitHorizontal } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CopyButton } from '@/components/ui/copy-button'
import { cn } from '@/lib/utils'
import { AgentsBar } from '@/routes/run/agents-bar'
import { ChangesBar, ReviewButton } from '@/routes/run/changes-bar'
import type { RunNavigation } from '@/routes/run/header'
import { machineAway } from '@/routes/run/machine-callout'
import { PlanBar } from '@/routes/run/plan-bar'
import { trayItem } from '@/routes/run/session-bars'
import { SessionMeters } from '@/routes/run/session-meters'
import { SleepBar, sleepShape, type Wake } from '@/routes/run/sleep-callout'
import type { RunRecord } from '@/store/runs'

/** In the shelf over the composer's box: to-dos, subagents, changed files and, while the session sleeps, since when with Resume (`wake`); each list opens above them. */
export function SessionShelf({ run, go, changes, wake }: { run: RunRecord; go: RunNavigation['go']; changes: boolean; wake?: Wake }) {
  const sleeps = wake !== undefined && sleepShape(run, wake).quiet
  return (
    <>
      {run.acp && <PlanBar runID={run.id} brief={sleeps} />}
      <AgentsBar runID={run.id} brief={sleeps} />
      {changes && <ChangesBar run={run} go={go} />}
      {wake && <SleepBar run={run} wake={wake} />}
    </>
  )
}

/** Under the composer's box: the branch, which `onBranch` shows in Details, the sandbox's meters in the room the branch leaves, and Review. */
export function SessionTray({ run, go, changes, active, openDetails, repo, onBranch }: { run: RunRecord; go: RunNavigation['go']; changes: boolean; active: boolean; openDetails: () => void; repo: { checkout: string; base: string }; onBranch: () => void }) {
  const branch = repo.checkout
  const detached = branch === 'HEAD'
  const name = detached ? 'Detached HEAD' : branch
  return (
    <div data-slot="composer-tray" className="flex min-h-9 items-center px-1.5 pb-0.5">
      {branch && (
        <div className="flex h-9 max-w-[50%] min-w-24 items-center">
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
      {!machineAway(run) && <SessionMeters run={run} active={active} onOpen={openDetails} />}
      {changes && <ReviewButton run={run} go={go} />}
    </div>
  )
}
