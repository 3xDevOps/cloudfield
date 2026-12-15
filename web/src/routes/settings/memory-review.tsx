import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { SectionLabel } from '@/components/ui/section-label'
import { errorSentence } from '@/lib/format'
import type { MemoryEntry, MemoryReviewReason } from '@/lib/memory-types'
import { cn } from '@/lib/utils'
import { trustWords } from '@/routes/settings/memory-caption'
import { EntryDate, firstLine } from '@/routes/settings/memory-entries'

/** Quarantined entries, for choosing only: Keep and Drop are in the reader. */
export function QuarantinedList({ entries, count, max, selected, onOpen }: { entries: MemoryEntry[]; count: number; max: number; selected?: string; onOpen: (e: MemoryEntry) => void }) {
  return (
    <>
      <div className="flex flex-col gap-1 px-3 pt-3 pb-2">
        <SectionLabel as="h3" tabIndex={-1} data-list-heading className="outline-none">{`Quarantined · ${count} of ${max}`}</SectionLabel>
        <p className="text-ui-sm text-muted">Written after your Assistant read text from your team or from outside it. Never loaded and never shared until you keep it.</p>
        {count >= max && <p className="text-ui-sm text-state-needs-you">{`${max} of ${max}. New quarantined entries are refused until you keep or drop some.`}</p>}
      </div>
      <InsetList aria-label="Quarantined" className="rounded-none border-x-0 border-b-0">
        {entries.map((e) => (
          <InsetListItem key={e.id} onOpen={() => onOpen(e)} data-entry={e.id} aria-current={e.id === selected || undefined} className={cn('flex-col items-stretch gap-1 py-2.5', e.id === selected && 'bg-selection')}>
            <span className="flex min-w-0 items-baseline gap-2">
              <span className="min-w-0 flex-1 truncate font-code text-ui text-text">{e.path}</span>
              <EntryDate at={e.updated_at} />
            </span>
            <span className="text-ui-sm text-state-needs-you">{trustWords[e.trust]}</span>
            <span className={cn('line-clamp-2 text-ui-sm', e.id === selected ? 'text-text' : 'text-muted')}>{firstLine(e.body)}</span>
          </InsetListItem>
        ))}
      </InsetList>
    </>
  )
}

function Reason({ reason, onOpenPath }: { reason: MemoryReviewReason; onOpenPath: (path: string) => void }) {
  if (reason.kind === 'unused') return <>{`Not used for ${reason.days} days`}</>
  if (reason.kind === 'overruled') return <>You overruled it twice in the last 30 days</>
  return <>Says the same as <Button variant="link" className="font-code text-ui-sm" onClick={() => onOpenPath(reason.path)}>{reason.path}</Button></>
}

function ReviewRow({ entry, onOpen, onOpenPath, onReview }: { entry: MemoryEntry; onOpen: () => void; onOpenPath: (path: string) => void; onReview: (action: 'keep' | 'retire') => Promise<void> }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const act = async (action: 'keep' | 'retire') => {
    setBusy(true)
    setError(null)
    try {
      await onReview(action)
    } catch (err) {
      setError(errorSentence(err))
      setBusy(false)
    }
  }
  return (
    <li data-entry={entry.id} className="flex flex-col gap-1.5 px-3 py-2.5">
      <Button variant="link" className="self-start font-code text-ui" onClick={onOpen}>{entry.path}</Button>
      {entry.review_reason && <p className="text-ui-sm text-muted"><Reason reason={entry.review_reason} onOpenPath={onOpenPath} /></p>}
      <div className="flex gap-2">
        <Button size="sm" variant="secondary" disabled={busy} onClick={() => void act('keep')}>Keep</Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={() => void act('retire')}>Remove</Button>
      </div>
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
    </li>
  )
}

/** Entries unused for 60 days, overruled twice, or saying the same as another, each with Keep and Remove. */
export function ReviewList({ entries, onOpen, onOpenPath, onReview }: {
  entries: MemoryEntry[]
  onOpen: (e: MemoryEntry) => void
  onOpenPath: (path: string) => void
  onReview: (e: MemoryEntry, action: 'keep' | 'retire') => Promise<void>
}) {
  return (
    <>
      <div className="flex flex-col gap-1 px-3 pt-3 pb-2">
        <SectionLabel as="h3" tabIndex={-1} data-list-heading className="outline-none">{`Keep or remove · ${entries.length}`}</SectionLabel>
        <p className="text-ui-sm text-muted">Unused for 60 days, overruled twice, or saying the same as another entry.</p>
      </div>
      <ul aria-label="Keep or remove" className="flex flex-col divide-y divide-seam border-t border-seam">
        {entries.map((e) => <ReviewRow key={e.id} entry={e} onOpen={() => onOpen(e)} onOpenPath={onOpenPath} onReview={(action) => onReview(e, action)} />)}
      </ul>
    </>
  )
}
