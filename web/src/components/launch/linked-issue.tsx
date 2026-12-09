import { useState } from 'react'
import { ArrowRightLeft, ChevronRight, History, Linear } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import type { LaunchDraft } from '@/components/launch/draft'
import { timeAgo } from '@/lib/format'
import { cn } from '@/lib/utils'
import type { LinearLink } from '@/lib/types'

/** The launch sends `link.url` as linear_issue_url; this is where that shows and can be undone. */
export function LinkedIssue({ link, onUnlink }: { link: LinearLink; onUnlink: () => void }) {
  return (
    <div className="flex min-w-0 items-center gap-2 rounded-control border border-seam bg-chrome py-1 pr-1 pl-2 text-ui-sm text-muted">
      <Linear aria-hidden className="size-3.5 shrink-0" />
      <span className="min-w-0 flex-1 truncate"><a className="tabular-nums text-accent underline-offset-2 hover:underline" href={link.url} target="_blank" rel="noreferrer">{link.identifier}</a> · will be linked</span>
      <Button type="button" variant="ghost" size="sm" aria-label={`Unlink ${link.identifier}`} onClick={onUnlink}>Unlink</Button>
    </div>
  )
}

/** An issue picked while a draft is open: the draft stays until the member takes the issue instead. */
export function OfferedIssue({ draft, offered, onUse }: { draft: LinearLink | null; offered: LinearLink; onUse: () => void }) {
  return (
    <Callout
      tone="neutral"
      role="status"
      title={`Your unfinished ${draft?.identifier ?? 'session'} draft was kept.`}
      actions={<Button type="button" size="sm" variant="secondary" onClick={onUse}>Use {offered.identifier} instead</Button>}
    >
      {offered.identifier} was not loaded. Using it replaces the draft's task and link.
    </Callout>
  )
}

/** A follow-up from Needs you offered while a draft is open: the person uses it or keeps the draft. */
export function OfferedFollowUp({ onUse, onKeep }: { onUse: () => void; onKeep: () => void }) {
  return (
    <Callout
      tone="neutral"
      role="status"
      title="Your unfinished session draft was kept."
      actions={(
        <>
          <Button type="button" size="sm" variant="secondary" onClick={onUse}>Use the follow-up instead</Button>
          <Button type="button" size="sm" variant="ghost" onClick={onKeep}>Keep the draft</Button>
        </>
      )}
    >
      Your follow-up from Needs you was not loaded. Using it replaces the draft's task, repository and linked issue.
    </Callout>
  )
}

/** Forms closed with X, newest first: New session offers each until the person restores or discards it. */
export function ClosedDrafts({ drafts, onRestore, onDiscard }: { drafts: LaunchDraft[]; onRestore: (id: string) => void; onDiscard: (id: string) => void }) {
  const [all, setAll] = useState(false)
  const [newest, ...older] = drafts
  if (!newest) return null
  return (
    <section aria-label="Closed drafts" className="flex flex-col gap-1.5">
      {(all ? drafts : [newest]).map((draft) => (
        <Callout
          key={draft.id}
          tone="neutral"
          title={<span className="line-clamp-2 break-words">{draft.task}</span>}
          actions={(
            <>
              <Button type="button" size="sm" variant="secondary" onClick={() => onRestore(draft.id)}>Restore</Button>
              <Button type="button" size="sm" variant="ghost" onClick={() => onDiscard(draft.id)}>Discard</Button>
            </>
          )}
        >
          <span className="inline-flex items-center gap-1 text-muted"><History aria-hidden className="size-3.5 shrink-0" />{closedAgo(draft.closedAt ?? '')}</span>
        </Callout>
      ))}
      {older.length > 0 && (
        <Button type="button" variant="quiet" size="sm" className="self-start text-ui-sm" aria-expanded={all} onClick={() => setAll(!all)}>
          <ChevronRight aria-hidden className={cn('size-3.5 transition-transform motion-reduce:transition-none', all && 'rotate-90')} />
          {all ? 'Show fewer' : `${older.length} more closed ${older.length === 1 ? 'draft' : 'drafts'}`}
        </Button>
      )}
    </section>
  )
}

const closedAgo = (iso: string) => (Date.now() - new Date(iso).getTime() < 60_000 ? 'Closed just now' : `Closed ${timeAgo(iso)}`)

/** The session the launch continues: it starts from that session's work and closes it once it starts. */
export function ContinuedSession({ title, onRemove }: { title: string; onRemove: () => void }) {
  return (
    <div className="flex min-w-0 items-center gap-2 rounded-control border border-seam bg-chrome py-1 pr-1 pl-2 text-ui-sm text-muted">
      <ArrowRightLeft aria-hidden className="size-3.5 shrink-0" />
      <span className="min-w-0 flex-1 truncate">Continues <span className="text-text">{title}</span> from its work, then closes it</span>
      <Button type="button" variant="ghost" size="sm" aria-label={`Do not continue ${title}`} onClick={onRemove}>Start fresh</Button>
    </div>
  )
}

/** Continue in another agent chosen while a draft is open: the person uses it or keeps the draft. */
export function OfferedContinue({ title, onUse, onKeep }: { title: string; onUse: () => void; onKeep: () => void }) {
  return (
    <Callout
      tone="neutral"
      role="status"
      title="Your unfinished session draft was kept."
      actions={(
        <>
          <Button type="button" size="sm" variant="secondary" onClick={onUse}>Continue {title} instead</Button>
          <Button type="button" size="sm" variant="ghost" onClick={onKeep}>Keep the draft</Button>
        </>
      )}
    >
      Continuing replaces the draft's task, repository and linked issue.
    </Callout>
  )
}
