import { useMemo } from 'react'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'
import { useSubsessions } from '@/store/run-history'
import type { RunRecord } from '@/store/runs'

/**
 * Shown while a view of `run` holds only some of its finished subsessions:
 * how many are left, and the control that reads the next page. Showing it
 * reads the newest page.
 */
export function SubsessionsNotice({ run, className }: { run: RunRecord; className?: string }) {
  const parents = useMemo(() => [run.id], [run.id])
  const older = useSubsessions(parents, true)
  if (older.left === 0) return null
  return (
    <div role="status" className={cn('flex h-8 shrink-0 items-center gap-2 text-ui-sm text-muted', className)}>
      <span className="min-w-0 truncate">Older subsessions not loaded</span>
      <Button variant="link" className="shrink-0 text-ui-sm" disabled={older.reading} onClick={() => older.more(run.id)}>Show older ({older.left})</Button>
    </div>
  )
}
