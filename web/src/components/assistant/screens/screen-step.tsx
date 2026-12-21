import { MemoryChip, type MemoryChipFacts } from '@/components/assistant/memory-chip'
import { OpenTarget } from '@/components/assistant/screens/open-button'
import { OrderList } from '@/components/assistant/screens/order-list'
import { RecommendLine } from '@/components/assistant/screens/recommend-line'
import { RuleChip } from '@/components/assistant/screens/rule-chip'
import { ScreenCard } from '@/components/assistant/screens/screen-card'
import type { SessionScreen } from '@/lib/session-types'

/** A screen the Assistant showed, drawn from the server's record; a kind this app does not draw yet makes nothing. */
export function ScreenStep({ screen }: { screen: SessionScreen }) {
  switch (screen.kind) {
    case 'rule':
      return <RuleChip key={screen.request_id} screen={screen} />
    case 'memory':
      return screen.memory ? <ScreenCard kind="memory"><MemoryChip memory={screen.memory as MemoryChipFacts} /></ScreenCard> : null
    case 'recommend':
      return <RecommendLine screen={screen} />
    case 'order':
      return <OrderList screen={screen} />
    case 'open':
      return <OpenTarget screen={screen} />
    default:
      return null
  }
}
