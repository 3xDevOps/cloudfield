import { MemoryChip, type MemoryChipFacts } from '@/components/assistant/memory-chip'
import { RuleChip } from '@/components/assistant/screens/rule-chip'
import type { SessionScreen } from '@/lib/session-types'

/** A screen the Assistant showed, drawn from the server's record; a kind this app does not draw yet makes nothing. */
export function ScreenStep({ screen }: { screen: SessionScreen }) {
  switch (screen.kind) {
    case 'rule':
      return <RuleChip key={screen.request_id} screen={screen} />
    case 'memory':
      return screen.memory ? <MemoryChip memory={screen.memory as MemoryChipFacts} /> : null
    default:
      return null
  }
}
