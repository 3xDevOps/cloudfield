import type { SideQuestion } from '@/lib/types'
import type { SliceCreator } from '@/store/slice'

export interface SideQuestionsSlice {
  /** Each session's side questions, oldest first: what `run.side.list` last read, then any asked since. */
  sideQuestions: Record<string, SideQuestion[]>
  /** Bumped on every `run.side_question` event, which carries no text, so an open panel reads its list again. */
  sideQuestionEvents: Record<string, number>
  /** The session whose Side questions panel is open in this tab; never persisted. `asked` until a panel the viewer opened has slid in. */
  sideQuestionsPanel: { runID: string; asked: boolean } | null
  /** Sessions with an answer or failure that landed while their panel was closed in this tab, until it opens. */
  sideQuestionsUnseen: Record<string, boolean>
  setSideQuestions: (runID: string, questions: SideQuestion[]) => void
  upsertSideQuestion: (question: SideQuestion) => void
  noteSideQuestionEvent: (runID: string, state: SideQuestion['state'] | undefined) => void
  openSideQuestions: (runID: string, asked?: boolean) => void
  closeSideQuestions: (runID: string) => void
}

export const createSideQuestionsSlice: SliceCreator<SideQuestionsSlice> = (set) => ({
  sideQuestions: {},
  sideQuestionEvents: {},
  sideQuestionsPanel: null,
  sideQuestionsUnseen: {},
  setSideQuestions: (runID, questions) => set((s) => {
    // A read that began before a question was asked does not name it.
    const newest = Date.parse(questions.at(-1)?.created_at ?? '') || 0
    const since = (s.sideQuestions[runID] ?? []).filter((held) => Date.parse(held.created_at) > newest && !questions.some((read) => read.id === held.id))
    return { sideQuestions: { ...s.sideQuestions, [runID]: [...questions, ...since] } }
  }),
  upsertSideQuestion: (question) => set((s) => {
    const held = s.sideQuestions[question.run_id] ?? []
    const list = held.some((q) => q.id === question.id) ? held.map((q) => (q.id === question.id ? question : q)) : [...held, question]
    return { sideQuestions: { ...s.sideQuestions, [question.run_id]: list } }
  }),
  noteSideQuestionEvent: (runID, state) => set((s) => ({
    sideQuestionEvents: { ...s.sideQuestionEvents, [runID]: (s.sideQuestionEvents[runID] ?? 0) + 1 },
    ...((state === 'answered' || state === 'failed') && s.sideQuestionsPanel?.runID !== runID && { sideQuestionsUnseen: { ...s.sideQuestionsUnseen, [runID]: true } }),
  })),
  openSideQuestions: (runID, asked = true) => set((s) => ({ sideQuestionsPanel: { runID, asked }, sideQuestionsUnseen: { ...s.sideQuestionsUnseen, [runID]: false } })),
  closeSideQuestions: (runID) => set((s) => (s.sideQuestionsPanel?.runID === runID ? { sideQuestionsPanel: null } : s)),
})
