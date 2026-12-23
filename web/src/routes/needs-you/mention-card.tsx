import { useRef } from 'react'
import { MentionText } from '@/components/mentions/mention-text'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped, listedRequest, RequestCard } from '@/components/ui/request-card'
import { listedFooter, RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { memberName, resolveMember } from '@/lib/member-name'
import type { AttentionMention } from '@/lib/types'
import { markMentionsSeen, openMention, useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'

/** A message that mentions the viewer: who wrote it, where, its text, and Open, which lands on the message. */
export function MentionCard({ mention }: { mention: AttentionMention }) {
  const item = useRef<HTMLLIElement>(null)
  const name = useStore((s) => memberName(s, mention.from))
  const member = useStore((s) => resolveMember(s, mention.from).member)
  const error = useAttention((s) => s.mentionErrors[mention.message_id])
  const open = () => openMention(mention)
  const read = () => {
    // The card leaves at once and would take the keyboard's place in the list with it.
    const next = item.current?.nextElementSibling ?? item.current?.previousElementSibling
    if (next instanceof HTMLElement) next.focus()
    void markMentionsSeen([mention.message_id])
  }
  return (
    <li ref={item} tabIndex={-1} className="rounded-card outline-none focus-visible:ring-2 focus-visible:ring-accent">
      <RequestCard
        aria-label={`${name} mentioned you`}
        className={listedRequest(false)}
        avatar={<Avatar name={name} member={member} size="header" className="size-8" />}
        title={(
          <Button variant="quiet" onClick={open} className="text-left font-medium whitespace-normal text-text">
            <span className="line-clamp-2">{name} mentioned you</span>
          </Button>
        )}
        source={(
          <>
            <span className="min-w-0 truncate" title={mention.title}>{mention.title}</span>
            <span className="shrink-0">/ <RelativeTime at={mention.since} /></span>
          </>
        )}
        description={<Clamped className="max-h-[8lh]"><p className="text-ui break-words text-text"><MentionText body={mention.body} mentions={mention.mentions} /></p></Clamped>}
        footer={(
          <RequestFooter className={listedFooter}>
            {error && <p role="alert" className="text-ui-sm break-words text-state-failed">{error}</p>}
            <RequestActions>
              <RequestAction label="Mark as read" variant="quiet" className="max-md:flex-none!" onClick={read} />
              <RequestAction label="Open" onClick={open} />
            </RequestActions>
          </RequestFooter>
        )}
      />
    </li>
  )
}
