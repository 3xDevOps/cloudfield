import { Sparkles } from '@/components/icons'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { listedRequest, RequestCard } from '@/components/ui/request-card'
import { listedFooter, RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { StateBadge } from '@/components/ui/status-dot'
import type { AttentionItem } from '@/lib/types'
import { useQueued } from '@/routes/needs-you/queue'
import { useStore } from '@/store'

/** An Assistant card that waits for the viewer: who asks, its title, target and expiry, and Open card. It is approved beside its whole input, never here. */
export function AssistantCardRow({ item, card }: { item: AttentionItem; card: NonNullable<AttentionItem['card']> }) {
  const queued = useQueued(card.id)
  const open = () => {
    useStore.getState().setAssistantCard(card.id)
    useStore.getState().setAssistantOpen(true)
  }
  return (
    <li tabIndex={-1} className="rounded-card outline-none focus-visible:ring-2 focus-visible:ring-accent" {...queued.item}>
      <RequestCard
        aria-label={item.title}
        className={listedRequest(queued.held)}
        avatar={<IconTile aria-hidden className="size-8"><Sparkles className="size-4" /></IconTile>}
        title={item.title}
        source={<span className="min-w-0 truncate">The Assistant asks for your approval / expires <RelativeTime at={card.expires_at} /></span>}
        badge={<StateBadge tone="needs-you">Approval</StateBadge>}
        description={(
          <>
            <span className="text-text">{item.reason}</span>
            {card.not_alone && <p className="mt-1.5 text-text">{card.not_alone}</p>}
          </>
        )}
        footer={(
          <RequestFooter className={listedFooter}>
            <RequestActions>
              <RequestAction label="Open card" onClick={open} />
              {queued.later}
            </RequestActions>
          </RequestFooter>
        )}
      />
    </li>
  )
}
