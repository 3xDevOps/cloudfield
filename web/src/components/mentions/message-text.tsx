import { useEffect, useRef } from 'react'
import { MentionText } from '@/components/mentions/mention-text'
import type { RoomMention } from '@/lib/types'
import { markMentionsSeen, useAttention } from '@/routes/needs-you/attention'

/** The drawn messages with a mention the viewer has not seen, by the element that holds the text. */
const drawn = new Map<HTMLElement, string>()
const acts = ['pointermove', 'pointerdown', 'wheel', 'touchmove', 'keydown']
let pointer = ''

/** Whether the middle of the text is on screen with nothing over it: not scrolled away, folded, behind a panel or a dialog. */
function showing(text: HTMLElement): boolean {
  // The block around the text is what a clamp cuts off; the text's own box includes the lines it hides.
  const block = text.closest(':not(span)')!
  const { left, top, width, height } = block.getBoundingClientRect()
  const hit = document.elementFromPoint(left + width / 2, top + height / 2)
  return hit !== null && block.contains(hit)
}

/** The viewer did something: what is on screen by then has been in front of them. */
function look(event: Event) {
  if (event.type === 'pointermove') {
    // WebKit sends a move to a resting pointer when the page under it scrolls or changes, so the first one only says where it is.
    const at = `${(event as PointerEvent).clientX},${(event as PointerEvent).clientY}`
    const moved = pointer !== '' && at !== pointer
    pointer = at
    if (!moved) return
  }
  const ids = new Set([...drawn].filter(([text]) => showing(text)).map(([, id]) => id))
  if (ids.size > 0) void markMentionsSeen([...ids])
}

function watch(text: HTMLElement, id: string): () => void {
  if (drawn.size === 0) {
    pointer = ''
    for (const act of acts) window.addEventListener(act, look, { capture: true, passive: true })
  }
  drawn.set(text, id)
  return () => {
    drawn.delete(text)
    if (drawn.size === 0) for (const act of acts) window.removeEventListener(act, look, { capture: true })
  }
}

/**
 * A message's text where the viewer reads the message itself, not a list of mentions: theirs counts as seen once it is on
 * screen and they move the pointer, scroll, touch or press a key. One the server refused to mark is not tried again here.
 */
export function MessageText({ id, body, mentions }: { id?: string; body: string; mentions: RoomMention[] | undefined }) {
  const text = useRef<HTMLSpanElement>(null)
  const mentioning = Boolean(mentions?.length)
  const waits = useAttention((s) => mentioning && s.mentions.some((mention) => mention.message_id === id) && !s.seen.has(id!) && !(id! in s.mentionErrors))
  useEffect(() => (waits ? watch(text.current!, id!) : undefined), [waits, id])
  if (!mentioning) return body
  return <span ref={text}><MentionText body={body} mentions={mentions} /></span>
}
