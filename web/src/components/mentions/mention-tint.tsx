import { useEffect, useState } from 'react'
import type { RefObject } from 'react'
import { TextareaMirror } from '@/components/textarea-mirror'
import { memberInk, resolveMember } from '@/lib/member-name'
import type { DraftMention } from '@/lib/mentions'
import { useStore } from '@/store'

/**
 * Draws the people picked in a text box as `MentionText` draws them once sent; one the caret or a selection touches
 * keeps the wash alone, so both show. Keep it mounted beside the box, so a pick shows at once.
 */
export function MentionTint({ textarea, body, mentions }: {
  textarea: RefObject<HTMLTextAreaElement | null>
  body: string
  mentions: DraftMention[]
}) {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const [box, setBox] = useState<HTMLTextAreaElement | null>(null)
  useEffect(() => setBox(textarea.current))
  /** The starts of the mentions the caret or a selection touches, joined. */
  const [touched, setTouched] = useState('')
  useEffect(() => {
    if (!box || mentions.length === 0) return
    const look = () => setTouched(document.activeElement !== box ? '' : mentions
      .filter(({ start, length }) => box.selectionStart <= start + length && box.selectionEnd >= start)
      .map(({ start }) => start).join())
    look()
    document.addEventListener('selectionchange', look)
    box.addEventListener('focus', look)
    box.addEventListener('blur', look)
    return () => {
      document.removeEventListener('selectionchange', look)
      box.removeEventListener('focus', look)
      box.removeEventListener('blur', look)
    }
  }, [box, body, mentions])
  if (!box || mentions.length === 0) return null
  const ranges = mentions.map(({ member_id, start, length }) => {
    const color = memberInk(resolveMember({ members, mergedInto }, member_id).member) ?? 'var(--text)'
    return { start, end: start + length, color: touched.split(',').includes(`${start}`) ? undefined : color, fill: `color-mix(in srgb, ${color} var(--tone-soft), transparent)` }
  })
  // The box kerns its "@" up to 1px further left than the copy does.
  return <TextareaMirror box={box} body={body} ranges={ranges} slot="mention-tint" rangeSlot="mention-range" rangeClassName="rounded-chip shadow-[0_0_0_1px_var(--fill),-1px_0_0_var(--cover)] box-decoration-clone" />
}
