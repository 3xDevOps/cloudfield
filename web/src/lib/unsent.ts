import { useLayoutEffect } from 'react'

const holds = new Set<symbol>()

/** Keeps an automatic restart waiting until the returned function is called. */
export function holdRestart(): () => void {
  const hold = Symbol()
  holds.add(hold)
  return () => {
    holds.delete(hold)
  }
}

/** Keeps an automatic restart waiting while `work` is on its way. */
export function holdWhile<T>(work: Promise<T>): Promise<T> {
  return work.finally(holdRestart())
}

/** Keeps an automatic restart waiting while `active`, for work only this component holds. */
export function useHoldRestart(active: boolean): void {
  useLayoutEffect(() => (active ? holdRestart() : undefined), [active])
}

// Fields a person typed in: a filled-in default is no work of theirs. A search is not either, a terminal sends each key
// as it comes, and the file editor's edits are in the store, where saving ends them.
const typed = new Set<HTMLElement>()
const notWork = '[type="search"], [type="file"], [type="checkbox"], [type="radio"], [type="range"], .xterm *, .cm-editor *'

document.addEventListener('input', (event) => {
  const field = event.target
  if (field instanceof HTMLElement && !field.matches(notWork)) typed.add(field)
}, true)

function typedText(): boolean {
  for (const field of typed) {
    if (!field.isConnected) typed.delete(field)
    else if ((field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement ? field.value : field.textContent ?? '').trim()) return true
  }
  return false
}

/** Whether something is held, or a field on the page has text a person typed. */
export function heldWork(): boolean {
  return holds.size > 0 || typedText()
}
