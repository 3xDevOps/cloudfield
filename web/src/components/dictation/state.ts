import { useSyncExternalStore, type RefObject } from 'react'
import { flushSync } from 'react-dom'

type Box = RefObject<HTMLTextAreaElement | null>

export interface DictationState {
  /** Starting the microphone, recording or transcribing: the box's send waits. */
  active: boolean
  hostedActive: boolean
  preview?: { base: string; text: string }
  /** `text` is verbatim; `hint` is ours, shown apart from it. */
  notice: { text: string; error: boolean; hint?: string } | null
}

const idle: DictationState = { active: false, hostedActive: false, notice: null }
const states = new Map<Box, DictationState>()
const listeners = new Set<() => void>()

export function setDictationState(box: Box, next: Partial<DictationState>) {
  const current = states.get(box) ?? idle
  const merged = { ...current, ...next }
  if (!merged.active) {
    merged.hostedActive = false
    delete merged.preview
  }
  if (!merged.active && !merged.notice) states.delete(box)
  else states.set(box, merged)
  for (const listener of listeners) listener()
}

export function isHostedActive(box: Box): boolean {
  return states.get(box)?.hostedActive ?? false
}

export function useDictationState(box: Box): DictationState {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    () => states.get(box) ?? idle,
  )
}

/** Whether any box is dictating, for a form that does not hold its box's ref. */
export function useDictating(): boolean {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    () => [...states.values()].some((state) => state.active),
  )
}

export function useTaskPreview(textarea: Box, task: string, onTask: (value: string) => void) {
  const { preview } = useDictationState(textarea)
  return {
    value: preview?.base === task ? preview.text : task,
    onPreview(text: string, base = task) {
      const display = () => setDictationState(textarea, { preview: { base, text } })
      if (base === task) return display()
      // Publish the controlled task and its preview in the same render.
      flushSync(() => {
        onTask(base)
        display()
      })
    },
  }
}
