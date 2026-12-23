import { fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { PeopleList, PeopleRows } from '@/components/mentions/people-list'
import { useMentionMenu } from '@/components/mentions/use-mention-menu'
import { SuggestionRow } from '@/components/ui/suggestion-row'
import type { Member } from '@/lib/types'
import { alice, bob, vera } from '@/test/fixtures'

const texts = () => screen.queryAllByRole('option').map((option) => option.textContent)
const picked = () => screen.queryAllByRole('option').filter((option) => option.getAttribute('aria-selected') === 'true').map((option) => option.id)

describe('PeopleList', () => {
  it('names people alone, and by email or role only where two share a name', () => {
    const people: Member[] = [alice, { ...bob, git_email: 'bob@example.test' }, { ...bob, id: 'mem_bob2', role: 'viewer' }]
    render(<PeopleList id="list" people={people} active={-1} onPick={() => {}} />)
    expect(screen.getByRole('listbox', { name: 'People' }).id).toBe('list')
    expect(texts()).toEqual(['AAlice', 'BBobbob@example.test', 'BBobViewer'])
    expect(screen.getAllByRole('option').map((option) => option.id)).toEqual(['list-0', 'list-1', 'list-2'])
  })

  it('picks on a press without taking focus from the box, and draws nothing for nobody', () => {
    const onPick = vi.fn()
    const { rerender } = render(<PeopleList id="list" people={[alice, bob]} active={0} onPick={onPick} />)
    expect(fireEvent.mouseDown(screen.getByRole('option', { name: /Bob/ }))).toBe(false)
    expect(onPick).toHaveBeenCalledExactlyOnceWith(bob)
    rerender(<PeopleList id="list" people={[]} active={0} onPick={onPick} />)
    expect(screen.queryByRole('listbox')).toBeNull()
  })
})

const onPick = vi.fn()

/** People, then files, as the chat box lists them. */
function Box({ query = 'a', people, files = [] }: { query?: string; people: Member[]; files?: string[] }) {
  const [closed, setClosed] = useState(false)
  const rows = closed ? [] : [...people.map((person) => person.id), ...files]
  const menu = useMentionMenu({ id: 'list', query, rows, onPick: (index) => onPick(rows[index]), onClose: () => setClosed(true) })
  return (
    <>
      <textarea aria-label="box" role="combobox" aria-expanded={menu.combobox.expanded} aria-controls={menu.combobox.controls} aria-activedescendant={menu.combobox.active} onKeyDown={menu.onKeyDown} />
      {rows.length > 0 && (
        <ul id="list" role="listbox">
          <PeopleRows id="list" people={people} active={menu.active} onPick={() => {}} />
          {files.map((file, index) => (
            <SuggestionRow key={file} id={`list-${people.length + index}`} active={menu.active === people.length + index} onPick={() => {}}>{file}</SuggestionRow>
          ))}
        </ul>
      )}
    </>
  )
}

const box = () => screen.getByRole('combobox')
/** Whether the key was left to the box. */
const press = (key: string, more: object = {}) => fireEvent.keyDown(box(), { key, ...more })

describe('useMentionMenu', () => {
  beforeEach(() => onPick.mockClear())

  it('moves through people and files, round either end, and brings the row into view', () => {
    render(<Box people={[alice, bob]} files={['app.ts']} />)
    expect(picked()).toEqual(['list-0'])
    expect(press('ArrowUp')).toBe(false)
    expect(picked()).toEqual(['list-2'])
    expect(box().getAttribute('aria-activedescendant')).toBe('list-2')
    expect(vi.mocked(Element.prototype.scrollIntoView).mock.contexts.at(-1)).toBe(document.getElementById('list-2'))
    press('ArrowDown')
    press('ArrowDown')
    expect(picked()).toEqual(['list-1'])
  })

  it.each(['Enter', 'Tab'])('picks the row on %s', (key) => {
    render(<Box people={[alice, bob]} />)
    press('ArrowDown')
    expect(press(key)).toBe(false)
    expect(onPick).toHaveBeenCalledExactlyOnceWith(bob.id)
  })

  it('leaves the box its keys during a composition, with a modifier, and once closed', () => {
    render(<Box people={[alice, bob]} />)
    for (const more of [{ isComposing: true }, { keyCode: 229 }, { shiftKey: true }, { metaKey: true }]) expect(press('Enter', more)).toBe(true)
    expect(press('x')).toBe(true)
    expect(press('Escape')).toBe(false)
    expect(texts()).toEqual([])
    expect(box().getAttribute('aria-expanded')).toBe('false')
    expect(press('Enter')).toBe(true)
    expect(onPick).not.toHaveBeenCalled()
  })

  it('keeps the highlight on its row when rows arrive late, and starts over for the next letter', () => {
    const { rerender } = render(<Box people={[]} files={['app.ts', 'api.ts']} />)
    rerender(<Box people={[alice, vera]} files={['app.ts', 'api.ts']} />)
    expect(picked()).toEqual(['list-2'])
    rerender(<Box query="al" people={[alice]} files={['app.ts']} />)
    expect(picked()).toEqual(['list-0'])
    rerender(<Box query="al" people={[]} files={['app.ts']} />)
    expect(picked()).toEqual(['list-0'])
  })
})
