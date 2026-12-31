import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { AppShell } from '@/components/shell/app-shell'
import { api } from '@/lib/api'
import { routeFromQuery, routeQuery } from '@/lib/url-state'
import { lookupRoute } from '@/routes/registry'
import { useStore } from '@/store'
import { alice, bob, run, runRecords, serverInfo, vera, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

const info = { ...serverInfo, features: ['session-cleanup'] }
const methods = ['run.cleanup.list', 'run.cleanup.estimate', 'run.cleanup.delete', 'run.delete']
const capabilities = { gateway: 'server', methods, ws: ['events'] }
const cleanup = routeFromQuery(new URLSearchParams('page=sessions&id=cleanup'))
const Sessions = lookupRoute('sessions')!
const list = {
  revision: 'first',
  sessions: [
    { id: 'run_1', title: 'Plan release', last_used: '2026-04-01T12:00:00Z' },
    { id: 'run_2', title: 'Check migration', last_used: '2026-04-05T12:00:00Z', held_reason: 'Protected' },
    { id: 'run_3', title: 'Read guide', last_used: '2026-04-12T12:00:00Z' },
  ],
}
const estimate = { ids: ['run_1', 'run_3'], reclaimable_bytes: 1_250_000_000, review: 'both' }
const button = (name: string) => screen.getByRole('button', { name })

beforeEach(() => {
  useStore.setState({
    ...useStore.getInitialState(),
    info, capabilities, identityKey: alice.id, hydrated: true, connection: 'live',
    route: cleanup, members: { [alice.id]: alice }, workspaces: { [workspace.id]: workspace },
    runs: runRecords(...list.sessions.map(({ id, title }) => run({ id, title, status: 'merged' }))),
  }, true)
  vi.stubGlobal('fetch', vi.fn(async () => Response.json({})))
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

it.each([390, 1280])('opens cleanup from the Sessions list at %i and sends only the reviewed selection', async (width) => {
  atViewport(width, { pointer: width === 390 ? 'coarse' : 'fine' })
  useStore.getState().navigate(width === 390 ? 'sessions' : 'board')
  const calls: [string, unknown][] = []
  const deleted = Promise.withResolvers<Response>()
  vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
    const method = url.replace('/api/v1/', '')
    if (!methods.includes(method)) return Response.json({})
    const params = JSON.parse(String(init.body))
    calls.push([method, params])
    if (method === 'run.cleanup.list') return Response.json(calls.length === 1 ? list : { revision: 'next', sessions: list.sessions.slice(0, 2) })
    if (method === 'run.cleanup.estimate') return Response.json(params.target_bytes ? estimate : { ids: ['run_3'], reclaimable_bytes: 500_000_000, review: 'edited' })
    return deleted.promise
  })
  render(<AppShell />)
  expect(calls).toEqual([])
  fireEvent.click(button('Clean up sessions'))
  expect(routeQuery(useStore.getState().route).toString()).toBe('page=sessions&id=cleanup')
  await screen.findByText('2 eligible, 1 excluded')
  fireEvent.click(screen.getByRole('radio', { name: 'GB' }))
  fireEvent.click(button('Select oldest'))
  await screen.findByText('Estimated to free 1.25 GB')
  fireEvent.click(screen.getByRole('checkbox', { name: 'Select Plan release' }))
  await screen.findByText('Estimated to free 0.5 GB')
  fireEvent.click(button('Review selection'))
  const review = within(await screen.findByRole('alertdialog'))
  expect(review.getAllByRole('listitem')).toHaveLength(1)
  expect(review.getByText('run_3')).toBeDefined()
  fireEvent.click(review.getByText('Cancel'))
  expect(calls).toEqual([
    ['run.cleanup.list', {}],
    ['run.cleanup.estimate', { revision: 'first', target_bytes: 1_000_000_000 }],
    ['run.cleanup.estimate', { revision: 'first', ids: ['run_3'] }],
  ])
  fireEvent.click(button('Review selection'))
  fireEvent.click(button('Delete 1 session'))
  expect(calls.slice(3)).toEqual([['run.cleanup.delete', { review: 'edited', ids: ['run_3'] }]])
  expect(useStore.getState().runs.run_3).toBeDefined()
  await act(async () => deleted.resolve(Response.json({})))
  await screen.findByText('1 eligible, 1 excluded')
  expect(calls.slice(4)).toEqual([['run.cleanup.list', {}]])
  expect(Object.keys(useStore.getState().runs)).toEqual(['run_1', 'run_2'])
})

it('reviews a preview without a delete action even if the gateway advertises every method', async () => {
  useStore.setState({ info: { ...info, features: ['session-cleanup-preview'] }, capabilities: { ...capabilities, methods: ['*'] } })
  vi.spyOn(api, 'runCleanupList').mockResolvedValue(list)
  vi.spyOn(api, 'runCleanupEstimate').mockResolvedValue({ ids: estimate.ids, reclaimable_bytes: estimate.reclaimable_bytes })
  const bulk = vi.spyOn(api, 'runCleanupDelete')
  const single = vi.spyOn(api, 'runDelete')
  render(<Sessions params={cleanup.params} />)
  fireEvent.change(await screen.findByRole('spinbutton', { name: 'Session count' }), { target: { value: '2' } })
  fireEvent.click(button('Select oldest'))
  await screen.findByText('Estimated to free 1.25 GB')
  fireEvent.click(button('Review selection'))
  const review = within(await screen.findByRole('alertdialog', { name: 'Review selection' }))
  expect(review.getByText('2 sessions')).toBeDefined()
  expect(review.getByText('Estimated to free 1.25 GB')).toBeDefined()
  expect(review.getAllByRole('listitem')).toHaveLength(2)
  expect(review.queryByText('run_2')).toBeNull()
  expect(review.queryByText(/delete|removes|cannot undo/i)).toBeNull()
  expect(review.getAllByRole('button')).toHaveLength(1)
  fireEvent.click(review.getByText('Close'))
  expect(screen.getByText('2 selected')).toBeDefined()
  expect(bulk).not.toHaveBeenCalled()
  expect(single).not.toHaveBeenCalled()
})

it('keeps the list and direct link off without live permission and every required method', () => {
  atViewport(390, { pointer: 'coarse' })
  const read = vi.spyOn(api, 'runCleanupList')
  useStore.setState({ info: serverInfo, capabilities: { ...capabilities, methods: ['*'] } })
  render(<Sessions params={cleanup.params} />)
  expect(screen.queryByText('Clean up sessions')).toBeNull()
  for (const missing of methods) {
    act(() => useStore.setState({ info, capabilities: { ...capabilities, methods: methods.filter((m) => m !== missing) } }))
    expect(screen.queryByText('Clean up sessions')).toBeNull()
  }
  act(() => useStore.setState({ info: { ...info, member: vera }, capabilities }))
  expect(screen.queryByText('Clean up sessions')).toBeNull()
  act(() => useStore.setState({ info, staleSince: 1 }))
  expect(screen.queryByText('Clean up sessions')).toBeNull()
  expect(read).not.toHaveBeenCalled()
})

it('shows the server refusal and retries from a fresh list without repeating deletion', async () => {
  const read = vi.spyOn(api, 'runCleanupList').mockRejectedValueOnce(new Error('List unavailable')).mockResolvedValue(list)
  vi.spyOn(api, 'runCleanupEstimate').mockResolvedValue(estimate)
  const remove = vi.spyOn(api, 'runCleanupDelete').mockRejectedValue(new Error('Review expired'))
  render(<Sessions params={cleanup.params} />)
  await screen.findByText('List unavailable')
  fireEvent.click(button('Retry'))
  fireEvent.change(await screen.findByRole('spinbutton', { name: 'Session count' }), { target: { value: '2' } })
  fireEvent.click(button('Select oldest'))
  await screen.findByText('Estimated to free 1.25 GB')
  fireEvent.click(button('Review selection'))
  fireEvent.click(button('Delete 2 sessions'))
  await screen.findByText('Review expired')
  expect(screen.queryByRole('alertdialog')).toBeNull()
  fireEvent.click(button('Retry'))
  await screen.findByText('0 selected')
  expect(read).toHaveBeenCalledTimes(3)
  expect(remove).toHaveBeenCalledExactlyOnceWith('both', ['run_1', 'run_3'])
  expect(Object.keys(useStore.getState().runs)).toHaveLength(3)
})

it('drops an open review on a member change and ignores the late list after losing access', async () => {
  const next = Promise.withResolvers<typeof list>()
  vi.spyOn(api, 'runCleanupList').mockResolvedValueOnce(list).mockReturnValueOnce(next.promise)
  vi.spyOn(api, 'runCleanupEstimate').mockResolvedValue(estimate)
  const remove = vi.spyOn(api, 'runCleanupDelete')
  render(<Sessions params={cleanup.params} />)
  fireEvent.click(await screen.findByRole('radio', { name: 'GB' }))
  fireEvent.click(button('Select oldest'))
  await screen.findByText('Estimated to free 1.25 GB')
  fireEvent.click(button('Review selection'))
  expect(button('Delete 2 sessions')).toBeDefined()
  act(() => useStore.setState({ identityKey: bob.id, info: { ...info, member: bob } }))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(screen.getByRole('status', { name: 'Loading sessions' })).toBeDefined()
  act(() => useStore.setState({ capabilities: null }))
  await act(async () => next.resolve(list))
  expect(screen.queryByText('Clean up sessions')).toBeNull()
  expect(remove).not.toHaveBeenCalled()
})
