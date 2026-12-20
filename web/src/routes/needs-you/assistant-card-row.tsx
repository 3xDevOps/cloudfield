import { Sparkles } from '@/components/icons'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import type { AttentionItem } from '@/lib/types'
import { useStore } from '@/store'

/** An Assistant card that waits for the viewer: who asks, its title, target and expiry, and Open card. It is approved beside its whole input, never here. */
export function AssistantCardRow({ item, card }: { item: AttentionItem; card: NonNullable<AttentionItem['card']> }) {
  const open = () => {
    useStore.getState().setAssistantCard(card.id)
    useStore.getState().setAssistantOpen(true)
  }
  return (
    <li>
      <RequestCard
        aria-label={item.title}
        avatar={<IconTile aria-hidden><Sparkles className="size-4" /></IconTile>}
        title={item.title}
        source="The Assistant asks for your approval"
        meta={<>expires <RelativeTime at={card.expires_at} /></>}
        description={(
          <>
            <span className="text-text">{item.reason}</span>
            {card.not_alone && <p className="mt-1.5 text-text">{card.not_alone}</p>}
          </>
        )}
        footer={(
          <RequestFooter className="static">
            <RequestActions>
              <RequestAction label="Open card" variant="primary" onClick={open} />
            </RequestActions>
          </RequestFooter>
        )}
      />
    </li>
  )
}
