import type { RootStore } from '@/store'
import { isTerminal } from '@/store/runs'
import { runsOnScreen } from '@/store/tiles'

// The dashboard first fills started_at from the status event's time, which is
// milliseconds off the server's stored value a later snapshot brings. A
// relaunch moves it by the session's whole life, so a minute tells them apart.
const sameStart = 60_000

/** Whether this browser has shown the session since it last started. */
export function openedSinceStart(opened: Record<string, string>, run: { id: string; started_at: string | null }): boolean {
  const seen = opened[run.id]
  return !!seen && !!run.started_at && Math.abs(Date.parse(seen) - Date.parse(run.started_at)) < sameStart
}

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
    for (const id in opened) {
      const run = s.runs[id]
      if (run?.started_at && opened[id] !== run.started_at && openedSinceStart(opened, run)) opened = { ...opened, [id]: run.started_at }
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
