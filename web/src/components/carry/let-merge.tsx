import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'

/** Let this one merge: lets a carried session's tree merge its own pull requests. */
export function LetMerge({ runID, busy, act }: { runID: string; busy: boolean; act: (call: () => Promise<unknown>) => void }) {
  return (
    <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => act(() => api.carryLift(runID))}>
      Let this one merge
    </Button>
  )
}
