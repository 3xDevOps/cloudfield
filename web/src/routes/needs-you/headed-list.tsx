import { useId } from 'react'
import type * as React from 'react'
import { CountBadge } from '@/components/ui/count-badge'

/** What waits on the viewer beside the requests, under a head of its own: the same on the page and in the status panel. */
export function HeadedList({ title, icon, count, as: Head = 'h2', className, children }: { title: string; icon: React.ReactNode; count: number; as?: 'h2' | 'h4'; className?: string; children: React.ReactNode }) {
  const id = useId()
  return (
    <section aria-labelledby={id} className={className}>
      <Head id={id} className="flex h-10 min-w-0 items-center gap-2 px-0.5 text-ui font-medium text-text [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-icon-faint">
        {icon}
        <span className="min-w-0 truncate">{title}</span>
        <CountBadge>{count}</CountBadge>
      </Head>
      <ul aria-label={title} className="flex flex-col gap-2">{children}</ul>
    </section>
  )
}
