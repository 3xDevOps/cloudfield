import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { StatusPill, StatusWatch, useStatus } from '@/components/shell/status-pill'
import { api } from '@/lib/api'
import { clockTime } from '@/lib/format'
import type { AllowForNowResult } from '@/lib/types'
import { AutoAllowBadge, AutoAllowStatus } from '@/routes/run/auto-allow-status'
import { ServerSection } from '@/routes/settings/server'
import { useStore } from '@/store'
import { refreshAllowForNow, useAllowForNow } from '@/store/allow-for-now'
import { useRun } from '@/store/hooks'
import { alice, bob, run, serverInfo, vera } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

const features = ['workspace-access', 'auto-allow', 'allow-for-now']
const mine = run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow_off: 'session' })
const other = run({ id: 'other', member_id: bob.id, launched_by: bob.id, mode: 'acp', acp: true })
const now = new Date().toISOString()
const off: AllowForNowResult = { revision: 'r1', active: false, denied: false, sessions: 1, pending: 2, now }
const timer = { set_by: alice.id, set_at: now, expires_at: new Date(Date.now() + 3_600_000).toISOString(), client: 'dashboard' as const }
const active: AllowForNowResult = { ...off, active: true, revision: 'r2', ...timer }

function CoveredSession() {
  const session = useRun(mine.id)!
  return <><AutoAllowBadge run={session} /><AutoAllowStatus run={session} /><AutoAllowBadge run={other} /></>
}

function status() {
  render(<><StatusWatch /><StatusPill /></>)
  fireEvent.click(screen.getByRole('button', { name: /^Status:/ }))
}

beforeEach(() => {
  useStore.setState({
    info: { ...serverInfo, features },
    members: { [alice.id]: alice, [bob.id]: bob },
    connection: 'live', hydrated: true, identityKey: alice.id,
    capabilities: { gateway: 'remote', methods: ['member.allow_for_now', 'server.allow_for_now', 'attention.list'], ws: [] },
  })
  useStore.getState().upsertRun(mine)
  vi.spyOn(api, 'attentionList').mockResolvedValue({ items: [] })
  vi.spyOn(api, 'serverInfo').mockResolvedValue(serverInfo)
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  useStatus.setState({ open: false })
  useStore.setState(useStore.getInitialState(), true)
})

it.each([360, 1180])('confirms before enabling, preserves pending requests and restores Ask me immediately at %ipx', async (width) => {
  atViewport(width, { pointer: width === 360 ? 'coarse' : 'fine' })
  let result: AllowForNowResult = off
  const writes: unknown[] = []
  vi.stubGlobal('fetch', async (path: string, options: RequestInit) => {
    const params = JSON.parse(String(options.body))
    if (path === '/api/v1/run.list') return Response.json({ runs: [{ ...mine, allow_for_now: result.active ? timer : undefined }, other] })
    if (path !== '/api/v1/member.allow_for_now') throw new Error(path)
    if (params.state) {
      writes.push(params)
      result = params.state === 'on' ? active : off
    }
    return Response.json(result)
  })
  status()
  const toggle = await screen.findByRole('switch', { name: 'Always allow for now' })
  expect(screen.getByText(/Approve eligible tool requests in 1 open session/)).toBeDefined()
  await userEvent.click(toggle)
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(dialog.getByRole('radio', { name: '8 hours' }).getAttribute('aria-checked')).toBe('true')
  expect(dialog.getByText(/even where you chose Ask me/)).toBeDefined()
  expect(dialog.getByText(/run commands and change files before you review them/)).toBeDefined()
  expect(dialog.getByText(/even if you stay active/)).toBeDefined()
  expect(dialog.getByText(/2 pending requests/)).toBeDefined()
  expect(dialog.getByRole('button', { name: 'Review in Needs you' })).toBeDefined()
  expect(dialog.queryByText(/Sudo, plans/)).toBeNull()
  await userEvent.click(dialog.getByRole('button', { name: 'Some requests still ask you' }))
  expect(dialog.getByText(/Sudo, plans, mode changes, questions, links, forms and ambiguous requests/)).toBeDefined()
  await userEvent.click(dialog.getByRole('radio', { name: '1 hour' }))
  expect(writes).toEqual([])
  await userEvent.click(dialog.getByRole('button', { name: 'Turn on for 1 hour' }))
  await screen.findByRole('button', { name: 'Turn off now' })
  expect(writes).toEqual([{ state: 'on', hours: 1, was: 'r1', confirm: true, client: 'dashboard' }])
  await waitFor(() => expect(document.activeElement?.textContent).toBe('Turn off now'))
  expect(useStore.getState().runs[mine.id].allow_for_now).toEqual(timer)
  const session = render(<CoveredSession />)
  const view = within(session.container)
  expect(view.getAllByText(`Always allow until ${clockTime(timer.expires_at)}`)).toHaveLength(width === 360 ? 1 : 2)
  expect(view.getByText(/Turned on by you at/)).toBeDefined()
  expect(view.getByText(/returns to Ask me/)).toBeDefined()
  if (width === 360) {
    expect(view.getByText(`Allow until ${clockTime(timer.expires_at)}`)).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await userEvent.click(view.getByRole('button', { name: 'Turn off for all my sessions' }))
  } else {
    await userEvent.click(screen.getByRole('button', { name: 'Turn off now' }))
  }
  await waitFor(() => expect(view.queryByText(/Always allow until/)).toBeNull())
  expect(view.getByText('Asks you')).toBeDefined()
  expect(writes[1]).toEqual({ state: 'off', was: 'r2', client: 'dashboard' })
})

it('does not let a pending read, a cancelled confirmation or a different identity enable approvals', async () => {
  const call = vi.spyOn(api, 'allowForNow').mockResolvedValue(off)
  status()
  await userEvent.click(await screen.findByRole('switch'))
  await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(call.mock.calls.every((args) => args.length === 0)).toBe(true)
  let finish!: (result: AllowForNowResult) => void
  call.mockReturnValueOnce(new Promise((resolve) => { finish = resolve }))
  const read = refreshAllowForNow()
  act(() => useStore.setState({ identityKey: bob.id, info: { ...serverInfo, member: bob, features } }))
  await act(async () => { finish(active); await read })
  expect(useAllowForNow.getState().result?.active).toBe(false)
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(screen.getByRole('button', { name: /^Status:/ }).textContent).not.toContain('Allow until')
})

it('removes the warning at server expiry even when this device clock is behind', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const call = vi.spyOn(api, 'allowForNow').mockResolvedValue({ ...active, now: new Date(Date.parse(timer.expires_at) - 5_000).toISOString() })
  render(<><StatusWatch /><StatusPill compact /></>)
  await screen.findByRole('button', { name: /Always allow until/ })
  let fail!: (err: Error) => void
  call.mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
  const stale = refreshAllowForNow()
  call.mockResolvedValue(off)
  await act(async () => { await vi.advanceTimersByTimeAsync(5_001) })
  await act(async () => { fail(new Error('old read failed')); await stale })
  expect(useAllowForNow.getState().error).toBeUndefined()
  expect(screen.queryByRole('button', { name: /Always allow until/ })).toBeNull()
})

it('identifies a connector and its member without offering another member control of the timer', () => {
  const session = { ...other, mode: 'headless', controller_member_id: alice.id, prompt_policy: 'ask' as const, allow_for_now: { ...timer, set_by: bob.id, client: 'connector' as const } }
  const { rerender } = render(<AutoAllowStatus run={session} />)
  expect(screen.getByText(/Turned on by Bob at .* from a connector/)).toBeDefined()
  expect(screen.getByText(/returns to Ask me/)).toBeDefined()
  expect(screen.getByText(/Requests wait while you control/)).toBeDefined()
  expect(screen.queryByText('Turn off for all my sessions')).toBeNull()
  rerender(<AutoAllowStatus run={{ ...session, allow_for_now: { ...session.allow_for_now, expires_at: now } }} />)
  expect(screen.queryByText('Permission prompts')).toBeNull()
})

it('shows the server refusal, reads the new policy and leaves existing requests for a person', async () => {
  const call = vi.spyOn(api, 'allowForNow').mockResolvedValue(off)
  vi.spyOn(api, 'runList').mockResolvedValue({ runs: [] })
  status()
  await userEvent.click(await screen.findByRole('switch'))
  await userEvent.click(screen.getByRole('radio', { name: '24 hours' }))
  call.mockRejectedValueOnce(new Error('member.allow_for_now: policy changed')).mockResolvedValue({ ...off, revision: 'policy', denied: true })
  await userEvent.click(screen.getByRole('button', { name: 'Turn on for 24 hours' }))
  expect(await screen.findByText('member.allow_for_now: policy changed')).toBeDefined()
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  expect(await screen.findByRole('switch')).toHaveProperty('disabled', true)
  expect(screen.getByText(/super admin disabled/)).toBeDefined()
})

it('links to the pending requests without turning the timer on', async () => {
  const call = vi.spyOn(api, 'allowForNow').mockResolvedValue(off)
  status()
  await userEvent.click(await screen.findByRole('switch'))
  await userEvent.click(screen.getByRole('button', { name: 'Review in Needs you' }))
  expect(useStore.getState().route.name).toBe('needs-you')
  expect(call.mock.calls.every((args) => args.length === 0)).toBe(true)
})

it('omits the pending request count and link when there is nothing to review', async () => {
  vi.spyOn(api, 'allowForNow').mockResolvedValue({ ...off, pending: 0 })
  status()
  await userEvent.click(await screen.findByRole('switch'))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(dialog.queryByText(/pending requests/)).toBeNull()
  expect(dialog.queryByRole('button', { name: 'Review in Needs you' })).toBeNull()
})

it('waits for a live matching timer in Details and lets a failed read be retried', async () => {
  const call = vi.spyOn(api, 'allowForNow').mockRejectedValueOnce(new Error('member.allow_for_now: offline')).mockResolvedValue(active)
  useStore.setState({ staleSince: Date.now() })
  render(<AutoAllowStatus run={{ ...mine, allow_for_now: timer }} />)
  const button = screen.getByRole('button', { name: 'Turn off for all my sessions' })
  expect(button).toHaveProperty('disabled', true)
  expect(call).not.toHaveBeenCalled()
  act(() => useStore.setState({ staleSince: null }))
  expect((await screen.findByRole('alert')).textContent).toBe('member.allow_for_now: offline')
  expect(button).toHaveProperty('disabled', true)
  vi.spyOn(api, 'runList').mockResolvedValue({ runs: [] })
  await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(button).toHaveProperty('disabled', false))
  act(() => useStore.setState({ staleSince: Date.now() }))
  expect(button).toHaveProperty('disabled', true)
})

it('reports a stale off action in Details and never retries against a replacement timer', async () => {
  const replacement = new Date(Date.now() + 1000).toISOString()
  const failure = vi.spyOn(toast, 'error').mockReturnValue('error')
  const call = vi.spyOn(api, 'allowForNow').mockRejectedValueOnce(new Error('member.allow_for_now: setting changed'))
    .mockResolvedValue({ ...active, revision: 'newer', now: replacement, set_at: replacement })
  vi.spyOn(api, 'runList').mockResolvedValue({ runs: [] })
  useAllowForNow.setState({ result: active })
  render(<AutoAllowStatus run={{ ...mine, allow_for_now: timer }} />)
  await userEvent.click(screen.getByRole('button', { name: 'Turn off for all my sessions' }))
  expect(failure).toHaveBeenCalledWith('member.allow_for_now: setting changed')
  expect(call.mock.calls).toEqual([[{ state: 'off', was: 'r2' }], []])
  expect(screen.queryByText('Turn off for all my sessions')).toBeNull()
})

it('hides the control on older servers and for a viewer without launch rights', async () => {
  const call = vi.spyOn(api, 'allowForNow').mockResolvedValue(off)
  useStore.setState({ info: serverInfo })
  status()
  expect(screen.queryByRole('switch')).toBeNull()
  expect(call).not.toHaveBeenCalled()
  await act(async () => { useStore.setState({ info: { ...serverInfo, member: vera, features } }) })
  expect(screen.queryByRole('switch')).toBeNull()
})

it('only lets a super admin block and end timers, with explicit confirmation', async () => {
  vi.spyOn(api, 'allowForNow').mockResolvedValue(active)
  vi.spyOn(api, 'runList').mockResolvedValue({ runs: [] })
  const deny = vi.spyOn(api, 'serverAllowForNow').mockResolvedValue({ ...off, denied: true })
  useStore.setState({ info: { ...serverInfo, features, member: { ...alice, role: 'admin' } } })
  render(<ServerSection />)
  expect(screen.queryByRole('switch')).toBeNull()
  await act(async () => { useStore.setState({ info: { ...serverInfo, features } }) })
  const toggle = await screen.findByRole('switch', { name: 'Always allow for now' })
  fireEvent.click(toggle)
  expect(deny).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Block and end timers' }))
  await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'))
  expect(deny).toHaveBeenCalledWith(true, 'r2')
  expect(screen.getByText(/Blocked for everyone/)).toBeDefined()
})
