import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { useClock } from '@/lib/clock'
import { timeAgo } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

/** The live region holds only the error, so the ageing time is never re-announced. */
export function StaleBanner() {
  const staleSince = useStore((s) => s.staleSince)
  const error = useStore((s) => s.hydrationError)
  const connection = useStore((s) => s.connection)
  const now = useClock()
  const [open, setOpen] = useState(false)
  if (staleSince === null && error === null) return null
  const saved = staleSince === null ? '' : `Saved state from ${now - staleSince < 60_000 ? 'just now' : timeAgo(new Date(staleSince).toISOString(), now)}`
  const state = error ?? (connection === 'live' ? 'refreshing' : 'reconnecting')
  return (
    <Callout
      tone={error ? 'failed' : 'neutral'}
      title={saved || undefined}
      className="mx-2 mt-2 md:mt-0 md:mb-(--panel-gap)"
      actions={(
        <Button size="sm" variant="secondary" onClick={() => window.dispatchEvent(new Event('online'))}>
          Retry
        </Button>
      )}
    >
      {/* Outside the button, so the button keeps its words as its name. */}
      <div role="status" className="min-w-0">
        <Button
          variant="ghost"
          size="sm"
          aria-expanded={open}
          onClick={() => setOpen((v) => !v)}
          className="h-auto min-h-6 w-full min-w-0 justify-start px-0 py-0 text-left font-normal coarse:h-auto coarse:min-h-11 coarse:px-0"
        >
          <span className={cn('block w-full min-w-0 text-left', open ? 'whitespace-pre-wrap break-words' : 'truncate')}>{state}</span>
        </Button>
      </div>
    </Callout>
  )
}
