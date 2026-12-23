import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { api } from '@/lib/api'
import type { Member } from '@/lib/types'
import { NoteComposer } from '@/routes/run/note-composer'
import type { RunRoom } from '@/routes/run/room'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, run, vera } from '@/test/fixtures'

const record = toRecord(run())
const tran: Member = { ...bob, display_name: 'Bob Tran' }
const note = vi.fn<RunRoom['note']>()
const mentionable = vi.spyOn(api, 'runRoomMentionable')
const box = () => screen.getByRole<HTMLTextAreaElement>('combobox', { name: 'Add a note' })
const listed = () => screen.queryAllByRole('option').map((option) => option.textContent)
const draft = () => useStore.getState().noteDrafts[record.id]

async function open() {
  render(<NoteComposer run={record} room={{ note } as unknown as RunRoom} focus={false} onFocused={() => {}} />)
  await waitFor(() => expect(box().placeholder).toBe('Add a note, @ to mention someone'))
}

beforeEach(() => {
  note.mockReset().mockResolvedValue()
  mentionable.mockReset().mockResolvedValue({ member_ids: [bob.id, vera.id] })
  useStore.setState({
    capabilities: { gateway: 'local', methods: ['*'], ws: [] },
    members: { [alice.id]: alice, [bob.id]: tran, [vera.id]: vera },
    noteDrafts: {},
  })
})

describe('the note box', () => {
  it('lists people from an @, and Enter picks one before it posts the note with the mention', async () => {
    await open()
    await userEvent.type(box(), 'ask @')
    expect(listed()).toEqual(['BTBob TranEnter', 'VVera'])
    expect(box().getAttribute('aria-expanded')).toBe('true')
    await userEvent.type(box(), 'b{Enter}')
    expect(note).not.toHaveBeenCalled()
    expect(listed()).toEqual([])
    expect(box().value).toBe('ask @Bob Tran ')
    expect(box().selectionStart).toBe(14)
    expect(document.querySelector('[data-slot=mention-range]')?.textContent).toBe('@Bob Tran')
    await userEvent.type(box(), 'about it{Enter}')
    expect(note).toHaveBeenCalledExactlyOnceWith('ask Bob Tran about it', [{ member_id: bob.id, start: 4, length: 8 }])
  })

  it('picks with the arrows and Tab, or a press, and keeps focus', async () => {
    await open()
    await userEvent.type(box(), '@{ArrowDown}{Tab}and @')
    expect(box().value).toBe('@Vera and @')
    fireEvent.mouseDown(screen.getByRole('option', { name: /Bob/ }))
    expect(box().value).toBe('@Vera and @Bob Tran ')
    expect(document.activeElement).toBe(box())
    expect(draft()?.mentions.map((mention) => mention.member_id)).toEqual([vera.id, bob.id])
  })

  it.each([['@bob can', '@Bob Tran can'], ['@Bob Tran ', '@Bob Tran '], ['@bob t{Enter}look', '@Bob Tran look']])('picks the one person typed out in "%s"', async (text, shown) => {
    await open()
    await userEvent.type(box(), text)
    expect(box().value).toBe(shown)
    expect(draft()?.mentions).toEqual([{ member_id: bob.id, start: 0, length: 9 }])
  })

  it('closes on Escape for that @ alone, whose text then mentions nobody', async () => {
    await open()
    await userEvent.type(box(), '@bo{Escape}')
    await waitFor(() => expect(listed()).toEqual([]))
    await userEvent.type(box(), 'b can ')
    expect(draft()).toEqual({ body: '@bob can ', mentions: [] })
    await userEvent.type(box(), '@')
    expect(listed()).toHaveLength(2)
  })

  it('mentions the person whose name the note ends in when it is added with the button, unless Escape closed the list', async () => {
    await open()
    const add = () => fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
    await userEvent.type(box(), 'can you check @bob')
    add()
    expect(note).toHaveBeenLastCalledWith('can you check Bob Tran', [{ member_id: bob.id, start: 14, length: 8 }])
    expect(draft()?.body).toBe('can you check @Bob Tran')
    await userEvent.clear(box())
    await userEvent.type(box(), 'see @bob{Escape}')
    await userEvent.type(box(), 'please ', { initialSelectionStart: 0, initialSelectionEnd: 0 })
    add()
    expect(note).toHaveBeenLastCalledWith('please see @bob', [])
  })

  it('leaves a name as text that a teammate without access may be meant by', async () => {
    useStore.setState((s) => ({ members: { ...s.members, mem_lee: { ...bob, id: 'mem_lee', display_name: 'Bob Lee' } } }))
    await open()
    await userEvent.type(box(), '@bob lee can you check @vera')
    fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
    expect(note).toHaveBeenCalledExactlyOnceWith('@bob lee can you check Vera', [{ member_id: vera.id, start: 23, length: 4 }])
  })

  it('drops a mention whose name was edited, and leaves Shift+Enter to the text', async () => {
    await open()
    await userEvent.type(box(), '@{Enter}{Backspace}{Backspace}{Escape}{Shift>}{Enter}{/Shift}ok{Enter}')
    expect(note).toHaveBeenCalledExactlyOnceWith('@Bob Tra\nok', [])
  })

  it('completes a typed name when a composition ends, not while it runs', async () => {
    await open()
    await userEvent.type(box(), '@bob ')
    fireEvent.compositionStart(box())
    fireEvent.input(box(), { target: { value: '@bob c' }, isComposing: true })
    expect(box().value).toBe('@bob c')
    fireEvent.input(box(), { target: { value: '@bob can' }, isComposing: true })
    expect(box().value).toBe('@bob can')
    fireEvent.compositionEnd(box())
    expect(box().value).toBe('@Bob Tran can')
    expect(draft()?.mentions).toHaveLength(1)
  })

  it('is a plain text box while nobody can be mentioned', async () => {
    mentionable.mockResolvedValue({ member_ids: [] })
    render(<NoteComposer run={record} room={{ note } as unknown as RunRoom} focus={false} onFocused={() => {}} />)
    await act(async () => {})
    const plain = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Add a note' })
    expect(plain.placeholder).toBe('Add a note')
    await userEvent.type(plain, '@bob{Enter}')
    expect(note).toHaveBeenCalledExactlyOnceWith('@bob', [])
  })
})
