import { Skeleton } from '@/components/ui/skeleton'
import { useDelayed } from '@/lib/hooks'
import { cn } from '@/lib/utils'

const widths = ['w-3/4', 'w-1/2', 'w-5/6', 'w-2/5', 'w-2/3', 'w-3/5', 'w-1/3', 'w-4/5', 'w-1/2', 'w-2/3']

/** A file card's head and ten lines of code, shown once a diff has taken a moment to arrive. */
export function DiffSkeleton({ className }: { className?: string }) {
  const shown = useDelayed(true)
  if (!shown) return null
  return (
    <div role="status" className={cn('p-2', className)}>
      <span className="sr-only">Loading the diff…</span>
      <div className="overflow-clip rounded-card bg-canvas shadow-card">
        <div className="flex h-10.5 items-center gap-2 border-b border-seam px-3">
          <Skeleton className="size-3.5 rounded-chip" />
          <Skeleton className="h-2.5 w-2/5 rounded-full" />
          <Skeleton className="ml-auto h-2.5 w-6 rounded-full" />
        </div>
        <div className="py-2">
          {widths.map((width, line) => (
            <div key={line} className="flex h-5 items-center gap-3 px-3">
              <Skeleton className="h-2.5 w-6 shrink-0 rounded-full" />
              <Skeleton className={cn('h-2.5 rounded-full', width)} />
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}
