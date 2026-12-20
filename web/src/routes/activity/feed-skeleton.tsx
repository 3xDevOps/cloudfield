import { messageGrid, messageHeader, messageMeta, messageParticipants } from '@/components/messages/message-row'
import { Skeleton } from '@/components/ui/skeleton'
import { cn } from '@/lib/utils'
import { rowGrid } from '@/routes/activity/event-row'

const widths = ['w-2/3', 'w-1/2', 'w-3/4', 'w-2/5', 'w-3/5', 'w-1/2', 'w-2/3', 'w-1/3']

/** Rows laid out on the feed row's own grid, so nothing moves when the rows arrive. */
export function FeedSkeleton({ label, runLink = true }: { label: string; runLink?: boolean }) {
  return (
    <div role="status" aria-label={label}>
      {widths.map((width, row) => (
        <div key={row} className={cn(rowGrid, 'border-b border-seam last:border-b-0')}>
          <span className="flex h-5 items-center [grid-area:time] max-sm:justify-end">
            <Skeleton className="h-2.5 w-14 rounded-full" />
          </span>
          <span className="flex size-6 items-center justify-center [grid-area:tile]">
            <Skeleton className="size-5 rounded-full" />
          </span>
          <span className="flex h-6 items-center [grid-area:text]">
            <Skeleton className={cn('h-2.5 rounded-full', width)} />
          </span>
          {runLink && (
            <span className="flex h-5 items-center [grid-area:meta] coarse:h-11">
              <Skeleton className="h-2.5 w-32 rounded-full" />
            </span>
          )}
        </div>
      ))}
    </div>
  )
}

export function MessageSkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label}>
      {widths.map((width, row) => (
        // VirtualList sizes rows by content box, so each row's border overlaps the next row.
        <div key={row} className={cn(messageGrid, '-mb-px border-b border-seam px-4 py-2 last:border-b-0')}>
          <span className="flex h-5 items-center">
            <Skeleton className="size-3.5 rounded-chip" />
          </span>
          <div className={messageHeader}>
            <span className={cn(messageParticipants, 'flex h-lh items-center')}>
              <Skeleton className="h-3 w-56 max-w-full" />
            </span>
            <span className={cn(messageMeta, 'h-lh')}>
              <Skeleton className="h-3 w-28" />
            </span>
          </div>
          <span className="col-start-2 flex h-lh items-center">
            <Skeleton className={cn('h-3', width)} />
          </span>
        </div>
      ))}
    </div>
  )
}
