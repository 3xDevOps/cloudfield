import { useStore } from '@/store'

const rows = ['agents-bar', 'plan-bar'] as const

/** One list open at a time: three open lists are taller than a phone and push the composer off it. */
export function toggleSessionBar(runID: string, bar: 'changes' | (typeof rows)[number], open: boolean) {
  const s = useStore.getState()
  for (const row of rows) if ((row === bar && open) !== (s.expandedRows[runID]?.[row] === true)) s.setSessionRow(runID, row, row === bar && open)
  if ((bar === 'changes' && open) !== (s.changesOpen[runID] === true)) s.toggleChanges(runID)
}
