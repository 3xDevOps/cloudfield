import type { AskItem } from '@/lib/needs-you'
import type { SliceCreator } from '@/store/slice'

/**
 * The sessions `attention.list` last named as ended, by run ID, with the server's words; null
 * until it is read. The Needs you rule lets these decide, so the list lives where the rule reads.
 * `askItems` are, the same way, the sessions with a question to the viewer (`ask` items), with
 * the words and id of the oldest: only the server reads questions. `keptItems` are the sessions its
 * `checkout-kept` items name, an ended parent among them for the checkouts of its subsessions.
 */
export interface EndedItemsSlice {
  endedItems: Record<string, string> | null
  setEndedItems: (items: Record<string, string> | null) => void
  askItems: Record<string, AskItem> | null
  setAskItems: (items: Record<string, AskItem> | null) => void
  keptItems: Record<string, string> | null
  setKeptItems: (items: Record<string, string> | null) => void
  /** Bumped on every `run.question` event: a question opened or changed state, which moves nothing on its session. */
  questionEvents: number
  noteQuestionEvent: () => void
  /** Bumped on every `assistant.cards` event: one of the viewer's Assistant cards was raised or stopped waiting. */
  cardEvents: number
  noteCardEvent: () => void
}

export const createEndedItemsSlice: SliceCreator<EndedItemsSlice> = (set) => ({
  endedItems: null,
  setEndedItems: (endedItems) => set({ endedItems }),
  askItems: null,
  setAskItems: (askItems) => set({ askItems }),
  keptItems: null,
  setKeptItems: (keptItems) => set({ keptItems }),
  questionEvents: 0,
  noteQuestionEvent: () => set((s) => ({ questionEvents: s.questionEvents + 1 })),
  cardEvents: 0,
  noteCardEvent: () => set((s) => ({ cardEvents: s.cardEvents + 1 })),
})
