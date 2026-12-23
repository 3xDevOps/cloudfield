import { act, render } from '@testing-library/react'
import { useRef } from 'react'
import { MentionTint } from '@/components/mentions/mention-tint'
import type { DraftMention } from '@/lib/mentions'
import { useStore } from '@/store'
import { alice } from '@/test/fixtures'

function Box({ body, mentions }: { body: string; mentions: DraftMention[] }) {
  const textarea = useRef<HTMLTextAreaElement>(null)
  return (
    <div>
      <MentionTint textarea={textarea} body={body} mentions={mentions} />
      <textarea ref={textarea} value={body} readOnly />
    </div>
  )
}

const mirror = () => document.querySelector('[data-slot="mention-tint"]')
const tinted = () => [...document.querySelectorAll('[data-slot="mention-range"]')].map((range) => range.textContent)

describe('MentionTint', () => {
  it('tints each picked name over a copy of the whole text, and leaves with the last', () => {
    act(() => useStore.getState().setMembers([alice]))
    const mentions = [{ member_id: alice.id, start: 4, length: 6 }, { member_id: 'mem_gone', start: 15, length: 4 }]
    const { rerender } = render(<Box body={'ask @Alice\nand @Bob\n'} mentions={mentions} />)
    expect(tinted()).toEqual(['@Alice', '@Bob'])
    expect(mirror()!.textContent).toBe('ask @Alice\nand @Bob\n\u200b')
    expect(mirror()!.getAttribute('aria-hidden')).toBe('true')
    const [known, gone] = [...document.querySelectorAll<HTMLElement>('[data-slot="mention-range"]')].map((range) => range.style.color)
    expect([known.includes(alice.color), gone]).toEqual([true, 'var(--text)'])
    rerender(<Box body="ask" mentions={[]} />)
    expect(mirror()).toBeNull()
  })
})
