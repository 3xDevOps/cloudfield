import { useEffect, useState } from 'react'
import type { RefObject } from 'react'
import { TextareaMirror } from '@/components/textarea-mirror'
import { memberColor, resolveMember } from '@/lib/member-name'
import type { DraftMention } from '@/lib/mentions'
import { useStore } from '@/store'

/** Tints the people picked in a text box, each in their colour. Keep it mounted beside the box, so a pick shows at once. */
export function MentionTint({ textarea, body, mentions }: {
  textarea: RefObject<HTMLTextAreaElement | null>
  body: string
  mentions: DraftMention[]
}) {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const [box, setBox] = useState<HTMLTextAreaElement | null>(null)
  useEffect(() => setBox(textarea.current))
  if (!box || mentions.length === 0) return null
  const ranges = mentions.map(({ member_id, start, length }) => {
    const color = memberColor(resolveMember({ members, mergedInto }, member_id).member) ?? 'var(--text)'
    return { start, end: start + length, fill: `color-mix(in srgb, ${color} var(--tone-ring), transparent)` }
  })
  return <TextareaMirror box={box} body={body} ranges={ranges} slot="mention-tint" rangeSlot="mention-range" rangeClassName="rounded-bar box-decoration-clone" />
}
