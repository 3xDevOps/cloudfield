import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { Toaster } from 'sonner'
import { ApiError } from '@/lib/api'
import { ProfileDialog } from '@/routes/members/personal'
import { useStore, type RootState } from '@/store'
import type { Member } from '@/lib/types'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { alice, bob, fakeApi, serverInfo, workspace } from '@/test/fixtures'

function seed(extra: Partial<RootState> = {}) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice, [bob.id]: bob },
    presence: [],
    info: serverInfo,
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    hydrated: true,
    hydrationError: null,
    ...extra,
  })
}

describe('profile dialog', () => {
  function held<T>() {
    const answer = { resolve: (_: T) => {}, reject: (_: Error) => {} }
    const promise = new Promise<T>((resolve, reject) => Object.assign(answer, { resolve, reject }))
    return { promise, answer }
  }
  const pressed = (name: string) => screen.getByRole('button', { name }).getAttribute('aria-pressed')

  it('shows who you are and sets your colour before the server answers', async () => {
    const { promise, answer } = held<Member>()
    const client = fakeApi({ memberColor: vi.fn(() => promise) })
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)

    const dialog = within(screen.getByRole('dialog', { name: 'Profile' }))
    expect(dialog.getByText('Alice')).toBeDefined()
    expect(pressed('Set colour #e6194b')).toBe('true')
    // The button's on look marks the chosen swatch; a ring of the swatch's own would draw a second outline.
    expect(dialog.getByRole('button', { name: 'Set colour #e6194b' }).innerHTML).not.toContain('ring-')
    fireEvent.click(dialog.getByRole('button', { name: 'Set colour #3cb44b' }))
    expect(pressed('Set colour #3cb44b')).toBe('true')
    expect(useStore.getState().members[alice.id].color).toBe('#3cb44b')
    expect(client.memberColor).toHaveBeenCalledWith('#3cb44b')
    await act(async () => answer.resolve({ ...alice, color: '#3cb44b' }))
    expect(pressed('Set colour #3cb44b')).toBe('true')
  })

  it('takes a refused colour back to the one saved before it and shows the error', async () => {
    const client = fakeApi({
      memberColor: vi.fn().mockResolvedValueOnce({ ...alice, color: '#3cb44b' }).mockRejectedValueOnce(new ApiError(200, 'member.color: gateway closed', -32603)),
    })
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    const picker = within(screen.getByRole('region', { name: 'Your colour' }))
    fireEvent.click(picker.getByRole('button', { name: 'Set colour #3cb44b' }))
    await waitFor(() => expect(client.memberColor).toHaveBeenCalledTimes(1))
    fireEvent.click(picker.getByRole('button', { name: 'Set colour #f58231' }))
    expect((await picker.findByRole('alert')).textContent).toBe('gateway closed')
    expect(pressed('Set colour #3cb44b')).toBe('true')
    expect(useStore.getState().members[alice.id].color).toBe('#3cb44b')
  })

  it('reverts an unanswered colour with Retry, then shows a late answer as saved', async () => {
    const { promise, answer } = held<Member>()
    const client = fakeApi({ memberColor: vi.fn(() => promise) })
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    const picker = within(screen.getByRole('region', { name: 'Your colour' }))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(picker.getByRole('button', { name: 'Set colour #3cb44b' }))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
      expect(picker.getByRole('alert').textContent).toContain('The server did not answer in 5 seconds.')
      expect(pressed('Set colour #e6194b')).toBe('true')

      fireEvent.click(picker.getByRole('button', { name: 'Retry' }))
      expect(client.memberColor).toHaveBeenCalledTimes(2)
      expect(client.memberColor).toHaveBeenLastCalledWith('#3cb44b')
      expect(pressed('Set colour #3cb44b')).toBe('true')
      await act(async () => answer.resolve({ ...alice, color: '#3cb44b' }))
      expect(picker.queryByRole('alert')).toBeNull()
      expect(pressed('Set colour #3cb44b')).toBe('true')
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows a colour refused after the deadline, even once a newer colour is saved', async () => {
    const first = held<Member>()
    const client = fakeApi({
      memberColor: vi.fn().mockReturnValueOnce(first.promise).mockResolvedValueOnce({ ...alice, color: '#f58231' }),
    })
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    const picker = within(screen.getByRole('region', { name: 'Your colour' }))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(picker.getByRole('button', { name: 'Set colour #3cb44b' }))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
    } finally {
      vi.useRealTimers()
    }
    fireEvent.click(picker.getByRole('button', { name: 'Set colour #f58231' }))
    await waitFor(() => expect(pressed('Set colour #f58231')).toBe('true'))
    await act(async () => first.answer.reject(new ApiError(200, 'member.color: not a colour', -32602)))

    expect(picker.getByRole('alert').textContent).toBe('not a colour')
    expect(pressed('Set colour #f58231')).toBe('true')
  })

  it('keeps the newer colour when an older one is answered after Profile was closed and reopened', async () => {
    const first = held<Member>()
    const client = fakeApi({
      memberColor: vi.fn().mockReturnValueOnce(first.promise).mockResolvedValueOnce({ ...alice, color: '#f58231' }),
    })
    seed()
    const view = render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    fireEvent.click(screen.getByRole('button', { name: 'Set colour #3cb44b' }))
    view.unmount()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    fireEvent.click(screen.getByRole('button', { name: 'Set colour #f58231' }))
    await waitFor(() => expect(client.memberColor).toHaveBeenCalledTimes(2))
    await act(async () => {})
    await act(async () => first.answer.resolve({ ...alice, color: '#3cb44b' }))

    expect(useStore.getState().members[alice.id].color).toBe('#f58231')
  })

  it('renames you in the header and roster before the server answers', async () => {
    const { promise, answer } = held<Member>()
    const client = fakeApi({ memberRename: vi.fn(() => promise) })
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    const form = within(screen.getByRole('form', { name: 'Display name' }))
    expect(form.getByRole('button', { name: 'Save' }).hasAttribute('disabled')).toBe(true)
    fireEvent.change(form.getByLabelText('Display name'), { target: { value: '  Alicia ' } })
    fireEvent.click(form.getByRole('button', { name: 'Save' }))

    expect(within(screen.getByRole('dialog', { name: 'Profile' })).getByText('Alicia')).toBeDefined()
    expect(useStore.getState().info?.member.display_name).toBe('Alicia')
    expect(useStore.getState().members[alice.id].display_name).toBe('Alicia')
    expect(client.memberRename).toHaveBeenCalledWith('  Alicia ')
    await act(async () => answer.resolve({ ...alice, display_name: 'Alicia' }))
    expect((form.getByLabelText('Display name') as HTMLInputElement).value).toBe('Alicia')
    expect(form.queryByRole('alert')).toBeNull()
  })

  it('takes only the colour from a colour answer, so a pending rename stays', async () => {
    const client = fakeApi({
      memberRename: vi.fn(() => new Promise<Member>(() => {})),
      memberColor: vi.fn(async () => ({ ...alice, color: '#3cb44b' })),
    })
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    const form = within(screen.getByRole('form', { name: 'Display name' }))
    fireEvent.change(form.getByLabelText('Display name'), { target: { value: 'Alicia' } })
    fireEvent.click(form.getByRole('button', { name: 'Save' }))
    fireEvent.click(screen.getByRole('button', { name: 'Set colour #3cb44b' }))

    await waitFor(() => expect(useStore.getState().members[alice.id].color).toBe('#3cb44b'))
    expect(useStore.getState().members[alice.id].display_name).toBe('Alicia')
  })

  it('takes a refused name back, keeps what you typed and shows the error', async () => {
    const client = fakeApi({ memberRename: vi.fn().mockRejectedValue(new ApiError(200, 'member.rename: display_name is longer than 64 characters', -32602)) })
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    const form = within(screen.getByRole('form', { name: 'Display name' }))
    fireEvent.change(form.getByLabelText('Display name'), { target: { value: '  Alicia ' } })
    fireEvent.click(form.getByRole('button', { name: 'Save' }))

    expect((await form.findByRole('alert')).textContent).toBe('display_name is longer than 64 characters')
    expect((form.getByLabelText('Display name') as HTMLInputElement).value).toBe('  Alicia ')
    expect(useStore.getState().info?.member.display_name).toBe('Alice')
    expect(useStore.getState().members[alice.id].display_name).toBe('Alice')
  })

  it('retries an unanswered rename with one member.rename', async () => {
    const client = fakeApi({ memberRename: vi.fn(() => new Promise<Member>(() => {})) })
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
    const form = within(screen.getByRole('form', { name: 'Display name' }))
    fireEvent.change(form.getByLabelText('Display name'), { target: { value: 'Alicia' } })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(form.getByRole('button', { name: 'Save' }))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
    } finally {
      vi.useRealTimers()
    }
    fireEvent.click(form.getByRole('button', { name: 'Retry' }))

    expect(client.memberRename).toHaveBeenCalledTimes(2)
  })

  it('toasts a name refused after Profile closed, and Reopen brings back what you typed', async () => {
    const { promise, answer } = held<Member>()
    const client = fakeApi({ memberRename: vi.fn(() => promise) })
    seed()
    function Host() {
      const [open, setOpen] = useState(true)
      return <><Toaster /><ProfileDialog open={open} onOpenChange={setOpen} client={client} /></>
    }
    render(<Host />)
    const form = within(screen.getByRole('form', { name: 'Display name' }))
    fireEvent.change(form.getByLabelText('Display name'), { target: { value: 'Alicia the Great' } })
    fireEvent.click(form.getByRole('button', { name: 'Save' }))
    fireEvent.keyDown(screen.getByRole('dialog', { name: 'Profile' }), { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Profile' })).toBeNull())
    await act(async () => answer.reject(new ApiError(200, 'member.rename: display_name is taken', -32602)))

    expect(await screen.findByText('display_name is taken')).toBeDefined()
    expect(useStore.getState().info?.member.display_name).toBe('Alice')
    fireEvent.click(screen.getByRole('button', { name: 'Reopen' }))
    const reopened = within(await screen.findByRole('form', { name: 'Display name' }))
    expect((reopened.getByLabelText('Display name') as HTMLInputElement).value).toBe('Alicia the Great')
    expect(reopened.getByRole('alert').textContent).toBe('display_name is taken')
  })

  describe('on a server that draws colours and fetches pictures', () => {
    const drawn = (member: Partial<Member> = {}) => {
      const self = { ...alice, color: '#4a7bd0', color_dark: '#63afff', ...member }
      seed({ members: { [alice.id]: self, [bob.id]: bob }, info: { ...serverInfo, member: self, features: ['automatic-color', 'member-pictures'] } })
    }
    const colour = () => within(screen.getByRole('region', { name: 'Your colour' }))

    it('offers Automatic, from your picture, as the default, and a picked colour makes it your own', async () => {
      const client = fakeApi({ memberColor: vi.fn(async () => ({ ...alice, color: '#078872', color_chosen: true })) })
      drawn()
      render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
      expect(colour().getByRole('radio', { name: 'Automatic, from your picture' }).getAttribute('aria-checked')).toBe('true')
      expect(colour().queryByRole('button', { name: 'Set colour #e6194b' })).toBeNull()
      expect(colour().queryByRole('button', { name: 'Set colour #078872' })).toBeNull()

      fireEvent.click(colour().getByRole('radio', { name: 'Choose your own' }))
      expect(client.memberColor).not.toHaveBeenCalled()
      fireEvent.click(colour().getByRole('button', { name: 'Set colour #078872' }))
      expect(client.memberColor).toHaveBeenCalledWith('#078872')
      expect(useStore.getState().members[alice.id]).toMatchObject({ color: '#078872', color_dark: undefined, color_chosen: true })
      await waitFor(() => expect(pressed('Set colour #078872')).toBe('true'))
      expect(colour().getByRole('radio', { name: 'Choose your own' }).getAttribute('aria-checked')).toBe('true')
    })

    it('shows Automatic once another device hands back the colour you picked here', async () => {
      const client = fakeApi({ memberColor: vi.fn(async () => ({ ...alice, color: '#078872', color_chosen: true })) })
      drawn()
      render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
      fireEvent.click(colour().getByRole('radio', { name: 'Choose your own' }))
      fireEvent.click(colour().getByRole('button', { name: 'Set colour #078872' }))
      await waitFor(() => expect(pressed('Set colour #078872')).toBe('true'))

      act(() => useStore.getState().setMemberList({ members: [{ ...alice, color: '#4a7bd0', color_dark: '#63afff', color_chosen: false }, bob] }))
      expect(colour().getByRole('radio', { name: 'Automatic, from your picture' }).getAttribute('aria-checked')).toBe('true')
    })

    it('keeps focus on Any colour once a colour is picked there', async () => {
      const client = fakeApi({ memberColor: vi.fn(async () => ({ ...alice, color: '#123456', color_chosen: true })) })
      drawn({ color: '#078872', color_dark: undefined, color_chosen: true })
      render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
      const field = colour().getByLabelText('Any colour') as HTMLInputElement
      field.focus()
      fireEvent.change(field, { target: { value: '#123456' } })

      expect(client.memberColor).toHaveBeenCalledWith('#123456')
      expect(document.activeElement).toBe(field)
      await waitFor(() => expect(useStore.getState().members[alice.id].color).toBe('#123456'))
      expect(document.activeElement).toBe(field)
      expect(field.value).toBe('#123456')
    })

    it('outlines and fills the whole Choose your own card, swatches included, on focus and hover', () => {
      drawn({ color: '#078872', color_dark: undefined, color_chosen: true })
      render(<ProfileDialog open onOpenChange={() => {}} client={fakeApi()} />)
      const own = colour().getByRole('radio', { name: 'Choose your own' })
      const card = own.parentElement!
      expect(card.contains(colour().getByRole('group', { name: 'Your own colour' }))).toBe(true)
      expect(own.className).not.toContain('focus-visible:outline-focus')
      expect(own.className).not.toContain('hover:enabled:bg-hover')
      expect(card.className).toContain('has-[[role=radio]:focus-visible]:outline-focus')
      expect(card.className).toContain('has-[[role=radio]:hover]:bg-hover')
    })

    it('hands a chosen colour back to the server, and takes it back with the error when refused', async () => {
      const client = fakeApi({ memberColorAutomatic: vi.fn().mockRejectedValue(new ApiError(200, 'member.color: automatic needs a newer server', -32602)) })
      drawn({ color: '#078872', color_dark: undefined, color_chosen: true })
      render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
      expect(pressed('Set colour #078872')).toBe('true')

      fireEvent.click(colour().getByRole('radio', { name: 'Automatic, from your picture' }))
      expect(client.memberColorAutomatic).toHaveBeenCalledTimes(1)
      expect(client.memberColor).not.toHaveBeenCalled()
      expect((await colour().findByRole('alert')).textContent).toBe('automatic needs a newer server')
      expect(useStore.getState().members[alice.id].color_chosen).toBe(true)
      expect(colour().getByRole('radio', { name: 'Choose your own' }).getAttribute('aria-checked')).toBe('true')
    })

    it('refreshes your picture from GitHub, busy while it asks, and shows GitHub\'s error word for word', async () => {
      const first = held<Member>()
      const client = fakeApi({
        memberPictureRefresh: vi.fn().mockReturnValueOnce(first.promise).mockRejectedValueOnce(new ApiError(200, 'member.picture.refresh: GitHub answered 503 Service Unavailable', -32004)),
      })
      drawn()
      render(<ProfileDialog open onOpenChange={() => {}} client={client} />)
      const picture = within(screen.getByRole('region', { name: 'Picture' }))
      expect(picture.getByText('No picture from GitHub yet.')).toBeDefined()

      fireEvent.click(picture.getByRole('button', { name: 'Refresh from GitHub' }))
      expect(picture.getByRole('button', { name: 'Refresh from GitHub' }).getAttribute('aria-busy')).toBe('true')
      await act(async () => first.answer.resolve({ ...alice, color: '#c4506b', color_dark: '#ff7e9b', picture: '0123456789ab' }))
      expect(picture.getByRole('button', { name: 'Refresh from GitHub' }).getAttribute('aria-busy')).toBeNull()
      expect(useStore.getState().members[alice.id]).toMatchObject({ picture: '0123456789ab', color_dark: '#ff7e9b' })
      expect(picture.getByText('From GitHub. Change it there; the server keeps a copy.')).toBeDefined()

      fireEvent.click(picture.getByRole('button', { name: 'Refresh from GitHub' }))
      expect((await picture.findByRole('alert')).textContent).toBe('GitHub answered 503 Service Unavailable')
    })
  })

  it('keeps the six colours and shows no picture on a server without drawn colours or pictures', () => {
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={fakeApi()} />)
    expect(screen.queryByRole('region', { name: 'Picture' })).toBeNull()
    expect(screen.queryByRole('radio', { name: 'Automatic, from your picture' })).toBeNull()
    expect(within(screen.getByRole('region', { name: 'Your colour' })).getAllByRole('button', { name: /^Set colour / })).toHaveLength(6)
  })

  it('edits the git identity your agents commit as', () => {
    seed()
    render(<ProfileDialog open onOpenChange={() => {}} client={fakeApi()} />)
    expect(within(screen.getByRole('region', { name: 'Git identity' })).getByRole('button', { name: 'Save identity' })).toBeDefined()
  })

})
