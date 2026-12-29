import { render } from '@testing-library/react'
import { MentionText } from '@/components/mentions/mention-text'
import type { RoomMention } from '@/lib/types'
import { useStore } from '@/store'
import { alice, bob } from '@/test/fixtures'

const draw = (body: string, mentions?: RoomMention[]) => {
  const { container } = render(<p><MentionText body={body} mentions={mentions} /></p>)
  const chips = [...container.querySelectorAll<HTMLElement>('[data-slot=mention]')]
  return { text: container.textContent, chips }
}
const at = (member_id: string, start: number, length: number): RoomMention => ({ member_id, start, length })

beforeEach(() => useStore.setState({ members: { [alice.id]: alice, [bob.id]: bob }, mergedInto: {} }))

it('draws each mention as @name in its colour, and leaves the same name typed by hand alone', () => {
  const { text, chips } = draw('Alice and Bob: is Bob 👍 with it?', [at(alice.id, 0, 5), at(bob.id, 10, 3)])
  expect(text).toBe('@Alice and @Bob: is Bob 👍 with it?')
  expect(chips.map((chip) => chip.textContent)).toEqual(['@Alice', '@Bob'])
  for (const chip of chips) expect([chip.style.color !== '', chip.title]).toEqual([true, ''])
})

it('counts a range as JavaScript indexes text, past an emoji', () => {
  expect(draw('👍 Bob', [at(bob.id, 3, 3)]).chips.map((chip) => chip.textContent)).toEqual(['@Bob'])
})

it('names a renamed member as they are now on hover, and keeps the stored name of one it cannot resolve', () => {
  useStore.setState({ members: { [alice.id]: { ...alice, display_name: 'Alice Park' } } })
  const { text, chips } = draw('Alice, Gone', [at(alice.id, 0, 5), at('mem_gone', 7, 4)])
  expect(text).toBe('@Alice, @Gone')
  expect(chips.map((chip) => [chip.title, chip.style.color !== ''])).toEqual([['Alice Park', true], ['', false]])
})

it.each([
  ['past the end', [at(alice.id, 3, 9)]],
  ['before the start', [at(alice.id, -2, 4)]],
  ['empty', [at(alice.id, 0, 0)]],
  ['not a number', [at(alice.id, NaN, 2)]],
  ['absent', undefined],
])('shows plain text for a range that is %s', (_, mentions) => {
  expect(draw('Alice', mentions)).toMatchObject({ text: 'Alice', chips: [] })
})

it('keeps the first of two ranges that overlap', () => {
  expect(draw('Alice Bob', [at(alice.id, 0, 5), at(bob.id, 3, 6)]).text).toBe('@Alice Bob')
})
