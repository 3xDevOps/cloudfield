import { type SetStateAction, useCallback, useEffect, useRef } from 'react'
import { create } from 'zustand'
import { useStore } from '@/store'

/**
 * The last answer each page read, by key, so a page that opens again draws it
 * at once while its refresh runs instead of starting from empty. Another
 * member or server starts over.
 */
export const useKeptAnswers = create<Record<string, unknown>>(() => ({}))

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) useKeptAnswers.setState({}, true)
})

/**
 * `useState` whose value outlives the component under `key`: a page's read
 * keeps its answer there. A component that has gone writes nothing, so a
 * late answer cannot replace what a newer mount of the page read.
 */
export function useKept<T>(key: string, initial: T): [T, (next: SetStateAction<T>) => void] {
  const fallback = useRef(initial)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  const value = useKeptAnswers((all) => (key in all ? (all[key] as T) : fallback.current))
  const set = useCallback((next: SetStateAction<T>) => {
    if (!mounted.current) return
    useKeptAnswers.setState((all) => {
      const current = key in all ? (all[key] as T) : fallback.current
      return { [key]: typeof next === 'function' ? (next as (previous: T) => T)(current) : next }
    })
  }, [key])
  return [value, set]
}
