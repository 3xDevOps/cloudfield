import { useEffect, useMemo, useState } from 'react'
import type * as React from 'react'
import { draftOf, type DraftMention } from '@/lib/mentions'
import type { RoomMessage } from '@/lib/types'
import { useStore } from '@/store'
import { agentMailVia } from '@/store/collaboration'

const noMessages: RoomMessage[] = []

interface Prompt {
  body: string
  mentions: DraftMention[]
}

/** The member's own prompts on the run, newest first, without repeats in a row. */
export function sentPrompts(messages: RoomMessage[], selfID: string | null): Prompt[] {
  const prompts = messages
    .filter((m) => m.kind === 'steer_request' && m.actor_id === selfID && m.via !== agentMailVia && m.body.trim())
    .map(draftOf)
    .reverse()
  return prompts.filter(({ body }, index) => body !== prompts[index - 1]?.body)
}

export function usePromptHistory(runID: string, { body, mentions }: Prompt, setDraft: (next: Prompt) => void) {
  const selfID = useStore((s) => s.info?.member.id ?? null)
  const messages = useStore((s) => s.roomMessages[runID] ?? noMessages)
  const prompts = useMemo(() => sentPrompts(messages, selfID), [messages, selfID])
  const [walk, setWalk] = useState<{ prompts: Prompt[]; index: number; shown: string; draft: Prompt }>()
  const walking = walk && walk.shown === body ? walk : undefined

  useEffect(() => {
    if (walk && walk.shown !== body) setWalk(undefined)
  }, [walk, body])

  return (event: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.nativeEvent.isComposing) return
    const field = event.currentTarget
    if (field.selectionStart !== field.selectionEnd) return
    const list = walking?.prompts ?? prompts
    let index: number
    if (event.key === 'ArrowUp') {
      if (!walking && body && field.selectionStart !== 0) return
      index = walking ? walking.index + 1 : 0
      if (index >= list.length) return
    } else {
      if (!walking) return
      index = walking.index - 1
    }
    event.preventDefault()
    const draft = walking?.draft ?? { body, mentions }
    const next = index < 0 ? draft : list[index]!
    setWalk(index < 0 ? undefined : { prompts: list, index, shown: next.body, draft })
    setDraft(next)
    requestAnimationFrame(() => field.setSelectionRange(next.body.length, next.body.length))
  }
}
