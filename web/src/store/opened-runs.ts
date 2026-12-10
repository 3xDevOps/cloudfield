import type { RootStore } from '@/store'
import { isTerminal } from '@/store/runs'
import { runsOnScreen } from '@/store/tiles'

/** Keeps `openedRuns`: adds each live session on screen, and drops each one
 * this store holds as ended, whose row recedes without it. */
export function watchOpenedRuns(store: RootStore): () => void {
  const check = () => {
    const s = store.getState()
    let opened = s.openedRuns
    for (const id in opened) {
      const run = s.runs[id]
      if (run && isTerminal(run.status)) {
        const { [id]: _ended, ...rest } = opened
        opened = rest
      }
    }
    for (const id of runsOnScreen(s)) {
      const run = s.runs[id]
      if (!run?.started_at || isTerminal(run.status) || opened[id] === run.started_at) continue
      opened = { ...opened, [id]: run.started_at }
    }
    if (opened !== s.openedRuns) store.setState({ openedRuns: opened })
  }
  check()
  return store.subscribe(check)
}
