import type { AskItem } from '@/lib/needs-you'
import type { SliceCreator } from '@/store/slice'

/**
 * The sessions `attention.list` last named as ended, by run ID, with the server's words; null
 * until it is read. The Needs you rule lets these decide, so the list lives where the rule reads.
 * `askItems` are, the same way, the sessions with a question to the viewer (`ask` items), with
 * the words and id of the oldest: only the server reads questions. `inputItems` are the sessions it lists
 * as waiting on the viewer's input (`needs-input` items).
 */
export interface EndedItemsSlice {
  endedItems: Record<string, string> | null
  setEndedItems: (items: Record<string, string> | null) => void
  askItems: Record<string, AskItem> | null
  setAskItems: (items: Record<string, AskItem> | null) => void
  inputItems: Record<string, true> | null
  setInputItems: (items: Record<string, true> | null) => void
  /** Bumped on every `run.question` event: a question opened or changed state, which moves nothing on its session. */
  questionEvents: number
  noteQuestionEvent: () => void
}

export const createEndedItemsSlice: SliceCreator<EndedItemsSlice> = (set) => ({
  endedItems: null,
  setEndedItems: (endedItems) => set({ endedItems }),
  askItems: null,
  setAskItems: (askItems) => set({ askItems }),
  inputItems: null,
  setInputItems: (inputItems) => set({ inputItems }),
  questionEvents: 0,
  noteQuestionEvent: () => set((s) => ({ questionEvents: s.questionEvents + 1 })),
})
