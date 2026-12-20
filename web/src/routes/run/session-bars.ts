import { useStore } from '@/store'

const rows = ['agents-bar', 'plan-bar'] as const

/** One list open at a time: three open lists are taller than a phone and push the composer off it. */
export function toggleSessionBar(runID: string, bar: 'changes' | (typeof rows)[number], open: boolean) {
  const s = useStore.getState()
  for (const row of rows) if ((row === bar && open) !== (s.expandedRows[runID]?.[row] === true)) s.setSessionRow(runID, row, row === bar && open)
  if ((bar === 'changes' && open) !== (s.changesOpen[runID] === true)) s.toggleChanges(runID)
}

/**
 * A tray item under the composer's box: a 26px ghost button whose words give way to its mark and count in a narrow box.
 * The tray is a grid: open lists in row 1, a note in row 2, the items in row 3.
 */
export const trayItem = 'h-6.5 min-w-0 gap-1.5 px-2 text-ui-sm font-normal text-muted coarse:h-11 row-start-3 @max-[420px]/composer:px-1.5'
export const trayList = 'col-span-full row-start-1 max-h-48 overflow-y-auto max-md:max-h-[30dvh]'
