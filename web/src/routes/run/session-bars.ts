import { useStore } from '@/store'

const rows = ['agents-bar', 'plan-bar', 'sleep-bar'] as const

/** One list open at a time: three open lists are taller than a phone and push the composer off it. */
export function toggleSessionBar(runID: string, bar: 'changes' | (typeof rows)[number], open: boolean) {
  const s = useStore.getState()
  for (const row of rows) if ((row === bar && open) !== (s.expandedRows[runID]?.[row] === true)) s.setSessionRow(runID, row, row === bar && open)
  if ((bar === 'changes' && open) !== (s.changesOpen[runID] === true)) s.toggleChanges(runID)
}

/** An item of the composer's shelf or of the strip under its box: a 26px ghost button. */
export const trayItem = 'h-6.5 min-w-0 gap-1.5 px-2 text-ui-sm font-normal text-muted coarse:h-11'

/** The shelf is a grid: open lists in row 1, the items in row 2, so no item moves when a list opens. */
export const shelfItem = `${trayItem} row-start-2`
export const shelfList = 'col-span-full row-start-1 max-h-48 overflow-y-auto max-md:max-h-[30dvh]'
