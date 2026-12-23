import { useState } from 'react'
import type { KeyboardEvent } from 'react'

/**
 * The highlighted row of the list a text box opens, and the keys that move, pick and close it. `rows` are the keys of
 * the rows on show, none while it is closed; row n is the element `${id}-${n}`. The highlight starts at the first row of
 * each `query` and stays on its row when others arrive above it.
 */
export function useMentionMenu({ id, query, rows, onPick, onClose }: {
  id: string
  query: string | undefined
  rows: string[]
  onPick: (index: number) => void
  onClose: () => void
}) {
  const [held, setHeld] = useState({ query, row: rows[0] })
  const row = held.query === query && held.row !== undefined && rows.includes(held.row) ? held.row : rows[0]
  if (held.query !== query || held.row !== row) setHeld({ query, row })
  const active = row === undefined ? 0 : rows.indexOf(row)

  /** Answers whether the menu took the key. */
  const onKeyDown = (event: KeyboardEvent): boolean => {
    // Safari ends a composition before the Enter that accepted it arrives, marked only by the code 229.
    if (rows.length === 0 || event.nativeEvent.isComposing || event.keyCode === 229) return false
    if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return false
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      const next = (active + (event.key === 'ArrowDown' ? 1 : -1) + rows.length) % rows.length
      setHeld({ query, row: rows[next] })
      document.getElementById(`${id}-${next}`)?.scrollIntoView({ block: 'nearest' })
    } else if (event.key === 'Enter' || event.key === 'Tab') onPick(active)
    else if (event.key === 'Escape') onClose()
    else return false
    event.preventDefault()
    return true
  }

  return { active, combobox: { expanded: rows.length > 0, controls: id, active: rows.length > 0 ? `${id}-${active}` : undefined }, onKeyDown }
}
