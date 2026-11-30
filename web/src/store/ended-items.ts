import type { SliceCreator } from '@/store/slice'

/**
 * The sessions `attention.list` last named as ended, by run ID, with the server's words; null
 * until it is read. The Needs you rule lets these decide, so the list lives where the rule reads.
 */
export interface EndedItemsSlice {
  endedItems: Record<string, string> | null
  setEndedItems: (items: Record<string, string> | null) => void
}

export const createEndedItemsSlice: SliceCreator<EndedItemsSlice> = (set) => ({
  endedItems: null,
  setEndedItems: (endedItems) => set({ endedItems }),
})
