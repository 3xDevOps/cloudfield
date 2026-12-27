import type { AskItem } from '@/lib/needs-you'
import type { AttentionItem } from '@/lib/types'
import type { SliceCreator } from '@/store/slice'

/** The viewer's notifications by session, null before the first attention.list read. */
export interface AttentionItemsSlice {
  attentionCounts: Record<string, number>
  ignoredKeys: ReadonlySet<string>
  /** The oldest visible blocking question's words and id. */
  askItems: Record<string, AskItem> | null
  setAskItems: (items: Record<string, AskItem> | null) => void
  /** Blockers the server knows about, including a carried subsession that could not start. */
  blockedItems: Record<string, AttentionItem> | null
  ignoredItems: Record<string, AttentionItem[]> | null
  /** Bumped on every `run.question` event: a question opened or changed state, which moves nothing on its session. */
  questionEvents: number
  noteQuestionEvent: () => void
  /** Bumped on every `assistant.cards` event: one of the viewer's Assistant cards was raised or stopped waiting. */
  cardEvents: number
  noteCardEvent: () => void
  /** Bumped when the viewer's unseen mentions may have changed. */
  mentionEvents: number
  noteMentionEvent: () => void
  mentionCount: number
  setMentionCount: (count: number) => void
}

export const createAttentionItemsSlice: SliceCreator<AttentionItemsSlice> = (set) => ({
  attentionCounts: {},
  ignoredKeys: new Set(),
  askItems: null,
  setAskItems: (askItems) => set({ askItems }),
  blockedItems: null,
  ignoredItems: null,
  questionEvents: 0,
  noteQuestionEvent: () => set((s) => ({ questionEvents: s.questionEvents + 1 })),
  cardEvents: 0,
  noteCardEvent: () => set((s) => ({ cardEvents: s.cardEvents + 1 })),
  mentionEvents: 0,
  noteMentionEvent: () => set((s) => ({ mentionEvents: s.mentionEvents + 1 })),
  mentionCount: 0,
  setMentionCount: (mentionCount) => set({ mentionCount }),
})
