import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describeEvent } from '@/components/event-words'
import type { Event, GatewayCapabilities, ServerUpdateStatus } from '@/lib/types'
import { AutoUpdateRow } from '@/routes/settings/auto-update'
import { useStore } from '@/store'
import { readServerStatus } from '@/store/updates'
import { bob, fakeApi, serverInfo, serverUpdateStatus } from '@/test/fixtures'

const caps: GatewayCapabilities = { gateway: 'server', methods: ['*'], ws: ['events'], local: [] }

function seed(status: Partial<ServerUpdateStatus>, member = serverInfo.member) {
  useStore.setState({
    info: { ...serverInfo, member },
    capabilities: caps,
    serverUpdate: serverUpdateStatus({ channel: 'nightly', auto_update: 'off', ...status }),
  })
}

describe('automatic updates setting', () => {
  it('saves Off and When idle at once and shows what the server cancelled', async () => {
    seed({ auto_update: 'idle' })
    const client = fakeApi({
      serverAutoUpdateSet: vi.fn(async (mode) => ({ auto_update: mode, previous: 'idle' as const, retired: 'v0.9.0-nightly.13' })),
    })
    render(<AutoUpdateRow client={client} />)
    expect(screen.getByRole('radio', { name: 'When idle' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByText(/once no session is working, no terminal is attached and no SSH connection into a session is open/)).toBeDefined()
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    await waitFor(() => expect(client.serverAutoUpdateSet).toHaveBeenCalledWith('off'))
    expect(await screen.findByText('The update to v0.9.0-nightly.13 the server had scheduled itself was cancelled.')).toBeDefined()
  })

  it('asks before "as soon as released", saying what an update interrupts and how often on nightly', async () => {
    seed({})
    const client = fakeApi()
    render(<AutoUpdateRow client={client} />)
    fireEvent.click(screen.getByRole('radio', { name: 'As soon as released' }))
    const dialog = await screen.findByRole('dialog', { name: 'Update as soon as a release is out?' })
    for (const line of [
      'One the server cannot reattach to is interrupted: an Enhanced turn stops, and a Background task can be sent again to a new session.',
      'looks again once the release has downloaded. If one is starting then, it puts the update back and tries again later.',
      'the rollback restores the copy taken as the update began: everything stored since, including what sessions reported, is lost, and the rollback\'s error says how long that was.',
      'SSH connections into sessions are cut, and what ran in them is gone; cloudfield sync stops.',
      'A launch that may wait for room is kept once its base is captured and starts on the updated server; a caller whose connection the restart closes first sends it again.',
      'must update before it connects again',
      'A message sent in the instant of the stop can end Turn interrupted: send it again.',
      'A session that reaches its usage limit in that window is not moved to another account: it stops at the limit, and nothing moves it afterwards by itself.',
      'work. This server follows nightly, so it restarts up to about once an hour.',
      'This server follows nightly, which publishes at most about once an hour, so it restarts about that often: within 5 minutes of each nightly, and more when a nightly is built by hand or a release is rolled back. Each restart cuts attached terminals and refuses launches for a moment.',
    ]) {
      expect(dialog.textContent).toContain(line)
    }
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(client.serverAutoUpdateSet).not.toHaveBeenCalled()
    expect(dialog.textContent).not.toMatch(/launched again|in those minutes|5 minutes later/)
    // The question has no trigger of its own: focus goes back to the choice that asked it.
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('radio', { name: 'As soon as released' })))

    fireEvent.click(screen.getByRole('radio', { name: 'As soon as released' }))
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Update as soon as released' }))
    await waitFor(() => expect(client.serverAutoUpdateSet).toHaveBeenCalledWith('available'))
  })

  it('keeps the upgrade note until a super admin chooses, even the current value', async () => {
    seed({ auto_update_note: 'dropped' })
    const client = fakeApi()
    render(<AutoUpdateRow client={client} />)
    expect(screen.getByRole('status').textContent).toContain('Automatic updates are now off: this server no longer updates itself when idle. The update this server had scheduled was cancelled. Pick one to dismiss this note.')
    expect(screen.getByText('cloudfield server update --auto idle')).toBeDefined()
    // No pill is selected yet, so no pill's description is shown as the current one.
    expect(screen.queryByText(/The server never updates itself/)).toBeNull()
    expect(screen.getByRole('radio', { name: 'Off' }).getAttribute('aria-checked')).toBe('false')
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    await waitFor(() => expect(client.serverAutoUpdateSet).toHaveBeenCalledWith('off'))
  })

  it('shows a member the setting without the control or the note; the channel row above says who can change it', () => {
    seed({ auto_update: 'available', auto_update_note: 'off' }, bob)
    render(<AutoUpdateRow client={fakeApi()} />)
    expect(screen.queryByRole('radio')).toBeNull()
    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.getByText('As soon as released')).toBeDefined()
    fireEvent.click(screen.getByText('What an update interrupts'))
    expect(screen.getByText(/SSH connections into sessions are cut, and what ran in them is gone/)).toBeDefined()
    expect(screen.getByText('The nightly channel publishes at most about once an hour, and a server on nightly restarts about that often: within 5 minutes of each nightly, and more when a nightly is built by hand or a release is rolled back.')).toBeDefined()
  })

  it('shows a saved setting from the answer, and a failed status read after it as that', async () => {
    seed({})
    const refusal = 'server.update_status: server unreachable: connection refused'
    const client = fakeApi({ serverUpdateStatus: vi.fn(async () => { throw new Error(refusal) }) })
    render(<AutoUpdateRow client={client} />)
    fireEvent.click(screen.getByRole('radio', { name: 'As soon as released' }))
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Update as soon as released' }))
    await waitFor(() => expect(screen.getByRole('radio', { name: 'As soon as released' }).getAttribute('aria-checked')).toBe('true'))
    expect(await screen.findByText("Saved. Reading the server's update status again failed:")).toBeDefined()
    expect(screen.getByRole('alert').textContent).toBe(refusal)
  })

  it('moves between the pills with the arrows, Home and End without saving, and chooses with Space', async () => {
    seed({ auto_update: 'off' })
    const client = fakeApi()
    render(<AutoUpdateRow client={client} />)
    const radio = (name: string) => screen.getByRole('radio', { name })
    // An arrow held down selects what it lands on, as a browser delivers keyup after the move.
    const arrow = async (key: string, from: string, to: string) => {
      fireEvent.keyDown(radio(from), { key })
      await waitFor(() => expect(document.activeElement).toBe(radio(to)))
      fireEvent.keyUp(radio(to), { key })
    }
    radio('Off').focus()
    await arrow('ArrowRight', 'Off', 'When idle')
    await arrow('ArrowRight', 'When idle', 'As soon as released')
    await arrow('Home', 'As soon as released', 'Off')
    await arrow('End', 'Off', 'As soon as released')
    expect(client.serverAutoUpdateSet).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).toBeNull()
    await arrow('ArrowLeft', 'As soon as released', 'When idle')
    await userEvent.setup().keyboard(' ')
    await waitFor(() => expect(client.serverAutoUpdateSet).toHaveBeenCalledWith('idle'))
    expect(client.serverAutoUpdateSet).toHaveBeenCalledTimes(1)
  })

  it('lets a click choose after an arrow released outside the pills', async () => {
    seed({ auto_update: 'off' })
    const client = fakeApi()
    render(<AutoUpdateRow client={client} />)
    const off = screen.getByRole('radio', { name: 'Off' })
    off.focus()
    fireEvent.keyDown(off, { key: 'ArrowRight' })
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('radio', { name: 'When idle' })))
    fireEvent.keyUp(document.body, { key: 'ArrowRight' })
    fireEvent.click(screen.getByRole('radio', { name: 'When idle' }))
    await waitFor(() => expect(client.serverAutoUpdateSet).toHaveBeenCalledWith('idle'))
  })

  it('lets a click choose after a window switch lost the arrow release', async () => {
    seed({ auto_update: 'off' })
    const client = fakeApi()
    render(<AutoUpdateRow client={client} />)
    const off = screen.getByRole('radio', { name: 'Off' })
    off.focus()
    fireEvent.keyDown(off, { key: 'ArrowRight' })
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('radio', { name: 'When idle' })))
    fireEvent.blur(window)
    fireEvent.click(screen.getByRole('radio', { name: 'When idle' }))
    await waitFor(() => expect(client.serverAutoUpdateSet).toHaveBeenCalledWith('idle'))
  })

  it('marks the pills busy from the save until its status read answers', async () => {
    seed({ auto_update: 'off' })
    let answer: (status: ServerUpdateStatus) => void = () => {}
    const client = fakeApi({ serverUpdateStatus: vi.fn(() => new Promise<ServerUpdateStatus>((resolve) => { answer = resolve })) })
    render(<AutoUpdateRow client={client} />)
    fireEvent.click(screen.getByRole('radio', { name: 'When idle' }))
    await waitFor(() => expect(client.serverUpdateStatus).toHaveBeenCalled())
    expect(screen.getByRole('radiogroup', { name: 'Automatic updates' }).getAttribute('aria-busy')).toBe('true')
    expect(screen.getByRole('radio', { name: 'Off' }).getAttribute('aria-disabled')).toBe('true')
    await act(async () => answer(serverUpdateStatus({ channel: 'nightly', auto_update: 'idle' })))
    expect(screen.getByRole('radio', { name: 'Off' }).getAttribute('aria-disabled')).not.toBe('true')
  })

  it('applies what a save is known to change before the status is read again', async () => {
    const pending = { version: 'v1.3.0', requested_by: 'server', requested_at: '2026-11-29T10:00:00Z', by_server: true, rule: 'idle' as const }
    seed({ auto_update: 'idle', update_available: true, pending })
    const never = vi.fn(() => new Promise<ServerUpdateStatus>(() => {}))
    const retiring = fakeApi({ serverUpdateStatus: never, serverAutoUpdateSet: vi.fn(async () => ({ auto_update: 'off' as const, previous: 'idle' as const, retired: 'v1.3.0' })) })
    const view = render(<AutoUpdateRow client={retiring} />)
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    await waitFor(() => expect(useStore.getState().serverUpdate?.auto_update).toBe('off'))
    expect(useStore.getState().serverUpdate?.pending).toBeUndefined()
    view.unmount()

    seed({ auto_update: 'off', update_available: true, prompt: 'v1.3.0' })
    render(<AutoUpdateRow client={fakeApi({ serverUpdateStatus: never })} />)
    fireEvent.click(screen.getByRole('radio', { name: 'When idle' }))
    await waitFor(() => expect(useStore.getState().serverUpdate?.auto_update).toBe('idle'))
    expect(useStore.getState().serverUpdate?.prompt).toBeUndefined()
  })

  it("shows no other read's error as this save's", async () => {
    seed({})
    let answer: (status: ServerUpdateStatus) => void = () => {}
    const client = fakeApi({ serverUpdateStatus: vi.fn(() => new Promise<ServerUpdateStatus>((resolve) => { answer = resolve })) })
    render(<AutoUpdateRow client={client} />)
    fireEvent.click(screen.getByRole('radio', { name: 'When idle' }))
    await waitFor(() => expect(client.serverUpdateStatus).toHaveBeenCalled())
    // A focus read issued meanwhile fails, and supersedes the save's read.
    await act(async () => {
      await readServerStatus(useStore, fakeApi({ serverUpdateStatus: vi.fn(async () => { throw new Error('server unreachable') }) }))
    })
    await act(async () => answer(serverUpdateStatus({ channel: 'nightly', auto_update: 'idle' })))
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Off' }).getAttribute('aria-disabled')).not.toBe('true'))
    expect(screen.queryByText(/Saved\. Reading/)).toBeNull()
  })

  it('is absent on a server from before the setting', () => {
    seed({ auto_update: undefined })
    const { container } = render(<AutoUpdateRow client={fakeApi()} />)
    expect(container.textContent).toBe('')
  })
})

describe('timeline words for a server update', () => {
  it('names the rule that prompted, scheduled or applied', () => {
    const line = (payload: Record<string, unknown>) => describeEvent({ type: 'server.update', payload } as Event)
    expect(line({ phase: 'available', version: 'v0.9.0', rule: 'off' })).toBe('Server update to v0.9.0 is available (automatic updates are off)')
    expect(line({ phase: 'scheduled', version: 'v0.9.0', rule: 'idle' })).toBe('Server update to v0.9.0 scheduled for when no session is active (automatic updates: when idle)')
    expect(line({ phase: 'scheduled', version: 'v0.9.0', rule: 'available' })).toBe('Server update to v0.9.0 scheduled for as soon as no session is starting (automatic updates: as soon as released)')
    expect(line({ phase: 'applied', version: 'v0.9.0', rule: 'available' })).toBe('Server updated to v0.9.0 (automatic updates: as soon as released)')
    expect(line({ phase: 'scheduled', version: 'v0.9.0' })).toBe('Server update to v0.9.0 scheduled for when no session is active')
  })
})
