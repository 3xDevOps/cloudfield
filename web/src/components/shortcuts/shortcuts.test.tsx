import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ShortcutsDialog } from '@/components/shortcuts'
import { useKeybindings } from '@/lib/keybindings'
import { useStore } from '@/store'
import { assistantOn, serverInfo } from '@/test/fixtures'

beforeEach(() => {
  useStore.setState({ shortcutsOpen: false, singleKeyShortcuts: true })
})

describe('shortcut reference', () => {
  it('opens on Shift+/ and from the store, and Escape closes it', async () => {
    render(<ShortcutsDialog />)

    fireEvent.keyDown(window, { key: '?', shiftKey: true })
    expect(await screen.findByRole('heading', { name: 'Keyboard shortcuts' })).toBeDefined()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('heading', { name: 'Keyboard shortcuts' })).toBeNull()
    expect(useStore.getState().shortcutsOpen).toBe(false)

    act(() => useStore.getState().setShortcutsOpen(true))
    expect(await screen.findByRole('heading', { name: 'Keyboard shortcuts' })).toBeDefined()
  })

  it('returns focus to what had it before "?" opened the reference', async () => {
    render(
      <>
        <ShortcutsDialog />
        <button type="button">Board</button>
      </>,
    )
    const before = screen.getByRole('button', { name: 'Board' })
    before.focus()

    fireEvent.keyDown(before, { key: '?', shiftKey: true })
    expect(await screen.findByRole('heading', { name: 'Keyboard shortcuts' })).toBeDefined()
    await userEvent.keyboard('{Escape}')

    expect(document.activeElement).toBe(before)
  })

  // Only the reference is mounted, so of the global keys only its own answers.
  it("lists the keys that answer here and a run's keys, by scope", async () => {
    render(<ShortcutsDialog />)
    act(() => useStore.getState().setShortcutsOpen(true))

    expect(await screen.findByRole('heading', { name: 'Everywhere' })).toBeDefined()
    const reference = screen.getByText('Open this reference').closest('[role=listitem]')!
    expect(reference.querySelector('kbd')!.closest('[aria-hidden]')).toBeNull()
    expect(screen.queryByLabelText('G then B')).toBeNull()
    expect(screen.getByRole('heading', { name: 'In a session' })).toBeDefined()
    expect(screen.getByText('Leave a session for Home')).toBeDefined()
    expect(screen.getByLabelText('Ctrl+\\')).toBeDefined()
    expect(screen.getByLabelText('Ctrl+1 to 9')).toBeDefined()
    expect(screen.queryByLabelText('Ctrl+2')).toBeNull()
    expect(screen.getByText('Open the session to the side of the focused tile')).toBeDefined()
  })

  it('puts two keys for one action on one row, and writes a range as its two ends', async () => {
    function Palette() {
      useKeybindings('global', { palette: () => {}, 'palette-alt': () => {} })
      return null
    }
    render(<><ShortcutsDialog /><Palette /></>)
    act(() => useStore.getState().setShortcutsOpen(true))

    const row = (await screen.findByText('Open the command palette')).closest<HTMLElement>('[role=listitem]')!
    expect(screen.getAllByText('Open the command palette')).toHaveLength(1)
    expect([...row.querySelectorAll('kbd')].map((key) => key.textContent)).toEqual(['Ctrl+K', 'Ctrl+Shift+P'])
    expect(within(row).getByText('or')).toBeDefined()
    expect([...screen.getByLabelText('Ctrl+1 to 9').querySelectorAll('kbd')].map((key) => key.textContent)).toEqual(['Ctrl+1', '9'])
  })

  it("lists the assistant's resize handle only while Use the Assistant is on", async () => {
    act(() => {
      useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: ['events', 'attach'], local: ['link.status'] } })
      useStore.getState().setIdentityKey('origin\u0000\u0000alice')
      useStore.getState().setInfo(serverInfo)
      useStore.getState().setAssistantStatus({ ...assistantOn, use_assistant: false })
    })
    render(<ShortcutsDialog />)
    act(() => useStore.getState().setShortcutsOpen(true))
    expect(await screen.findByText(/^Resize the sidebar or a terminal 16px a press/)).toBeDefined()

    act(() => useStore.getState().setAssistantStatus(assistantOn))
    expect(await screen.findByText(/^Resize the sidebar, the assistant or a terminal 16px a press/)).toBeDefined()
  })

  it('ignores a "?" typed into a field', () => {
    render(
      <>
        <ShortcutsDialog />
        <input aria-label="task" />
      </>,
    )

    fireEvent.keyDown(screen.getByLabelText('task'), { key: '?', shiftKey: true })

    expect(screen.queryByRole('heading', { name: 'Keyboard shortcuts' })).toBeNull()
  })

  // Overlay ownership is read from the event, not the store.
  it.each(['dialog', 'menu'])('yields to an open %s', (role) => {
    render(<ShortcutsDialog />)
    const overlay = document.createElement('div')
    overlay.setAttribute('role', role)
    document.body.append(overlay)
    onTestFinished(() => overlay.remove())

    fireEvent.keyDown(overlay, { key: '?', shiftKey: true })

    expect(screen.queryByRole('heading', { name: 'Keyboard shortcuts' })).toBeNull()
  })
})
