import { AppWindow } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { bringBack, showPopOut } from '@/lib/pop-out'
import { runViewLabel, type RunView } from '@/routes/run/views'
import type { RunRecord } from '@/store/runs'

/** What a view leaves where it was while it is in a window of its own. */
export function PoppedOut({ run, view }: { run: RunRecord; view: RunView }) {
  const label = runViewLabel[view]
  return (
    <div className="absolute inset-0 overflow-y-auto">
      <EmptyState
        icon={<AppWindow />}
        title={`${label} is in its own window`}
        action={(
          <span className="flex flex-wrap justify-center gap-2">
            <Button variant="secondary" onClick={() => showPopOut(run.id, view)}>Show the window</Button>
            <Button variant="ghost" onClick={() => bringBack(run.id, view)}>Move it back here</Button>
          </span>
        )}
      />
    </div>
  )
}
