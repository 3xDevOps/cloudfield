import type { SliceCreator } from '@/store/slice'

/**
 * Per-run counts of `git.branch`, `run.pr`, interruption notes, and `run.finish_opened` or
 * `run.outcome_seen` events, counted whether or not the store holds the run.
 * The events are hints, so a view keys its re-read on a count rather than
 * rendering the payload.
 */
export interface WorkflowSignalsSlice {
  gitSeq: Record<string, number>
  prSeq: Record<string, number>
  interruptionSeq: Record<string, number>
  openedSeq: Record<string, number>
  bumpWorkflowSignal: (signal: WorkflowSignal, id: string) => void
}

export type WorkflowSignal = 'gitSeq' | 'prSeq' | 'interruptionSeq' | 'openedSeq'

export const createWorkflowSignalsSlice: SliceCreator<WorkflowSignalsSlice> = (set) => ({
  gitSeq: {},
  prSeq: {},
  interruptionSeq: {},
  openedSeq: {},
  bumpWorkflowSignal: (signal, id) =>
    set((s) => ({ [signal]: { ...s[signal], [id]: (s[signal][id] ?? 0) + 1 } })),
})
