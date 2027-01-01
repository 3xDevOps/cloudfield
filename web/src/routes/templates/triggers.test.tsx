import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { Api } from '@/lib/api'
import type { Trigger, TriggerRequest } from '@/lib/types'
import { useStore } from '@/store'
import { alice, bob, fakeApi, otherWorkspace, run, serverInfo, template, workspace } from '@/test/fixtures'
import { openSelect } from '@/test/select'
import { detail, rowAction, schedule, seed, Templates } from '@/test/templates'

const trigger = (over: Partial<Trigger> = {}): Trigger => ({
  id: 'trg-1', workspace_id: workspace.id, template: template.name, provider: 'datadog', url: 'https://edge.example/mcp/srv/triggers/trg-1',
  member_id: alice.id, hourly_limit: 5, created_at: '2026-12-31T10:00:00Z', ...over,
})
const request = (over: Partial<TriggerRequest> = {}): TriggerRequest => ({
  id: 'req-1', provider: 'sentry', title: 'TypeError: total is undefined', state: 'launched', seen: 1,
  first_at: '2026-12-31T10:00:00Z', last_at: '2026-12-31T10:00:00Z', ...over,
})

/** A server whose triggers change as the page saves and deletes them. */
function server(list: Trigger[] = [], over: Partial<Api> = {}) {
  const state = { list, unavailable: undefined as string | undefined }
  const client = fakeApi({
    scheduleList: vi.fn(async () => []),
    triggerList: vi.fn(async () => ({ triggers: state.list, unavailable: state.unavailable })),
    triggerSave: vi.fn<Api['triggerSave']>(async (p) => {
      const signs = p.provider === 'sentry' || p.provider === 'pagerduty'
      const before = state.list.find((t) => t.template === p.template && t.provider === p.provider)
      const taken = !!before && before.member_id !== alice.id
      const saved = trigger({ ...before, member_id: alice.id, template: p.template, provider: p.provider, signs, needs_secret: signs && !p.secret && (taken || (before?.needs_secret ?? true)), hourly_limit: p.hourly_limit ?? before?.hourly_limit ?? 5, last_request_at: taken || p.new_key || p.secret ? undefined : before?.last_request_at })
      state.list = [...state.list.filter((t) => t !== before), saved]
      return { trigger: saved, ...((!before || taken || p.new_key) && !signs && { key: before ? 'second-key' : 'first-key' }) }
    }),
    triggerDelete: vi.fn(async (_ws: string, id: string) => void (state.list = state.list.filter((t) => t.id !== id))),
    ...over,
  })
  return { client, state }
}

async function pick(dialog: ReturnType<typeof within>, name = template.name) {
  await openSelect(dialog.getByRole('combobox', { name: 'Template' }))
  fireEvent.click(await screen.findByRole('option', { name }))
}

const section = () => within(screen.getByRole('region', { name: 'Trigger on web request' }))

describe('web request triggers', () => {
  const written = vi.fn(async (_text: string) => {})
  beforeEach(() => {
    written.mockClear()
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: written } })
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('offers every tool, a logo only where its maker allows one', async () => {
    seed()
    render(<Templates client={server([trigger({ provider: 'sentry', last_request_at: '2026-12-31T10:00:00Z' })]).client} />)
    await waitFor(() => expect(section().getByRole('button', { name: 'Sentry: 1 template' })).toBeDefined())
    for (const name of ['PagerDuty', 'Datadog', 'Grafana', 'Another tool']) expect(section().getByRole('button', { name: `${name}: Connect` })).toBeDefined()
    const logos = [...document.querySelectorAll<HTMLImageElement>('img[src^="/tools/"]')].map((img) => img.getAttribute('src')!)
    expect(logos.filter((src) => !/^\/tools\/(sentry|pagerduty)-(light|dark)\.svg$/.test(src))).toEqual([])
    // PagerDuty takes no logo narrower than 80px.
    expect(document.querySelector<HTMLImageElement>('img[src^="/tools/pagerduty"]')!.width).toBeGreaterThanOrEqual(80)
  })

  it('connects a tool, hands over each value whole, and says when its first request arrives', async () => {
    seed()
    const { client, state } = server()
    render(<Templates client={client} />)
    const connect = await waitFor(() => section().getByRole('button', { name: 'Datadog: Connect' }))
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    fireEvent.click(connect)
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByRole('button', { name: 'Connect' }).hasAttribute('disabled')).toBe(true)
    await pick(dialog)
    expect(dialog.getByText(template.task)).toBeDefined()
    expect(dialog.getByText(/anyone who can cause an error in your app can put words in that/)).toBeDefined()
    expect(dialog.queryByText(/has Root access/)).toBeNull()
    fireEvent.click(dialog.getByRole('button', { name: 'Connect' }))

    expect(await dialog.findByText('https://edge.example/mcp/srv/triggers/trg-1')).toBeDefined()
    expect(client.triggerSave).toHaveBeenCalledWith({ workspace_id: workspace.id, template: template.name, provider: 'datadog' })
    expect(screen.queryByText(/first-key/)).toBeNull()
    expect(dialog.getByText(/It is not shown again/)).toBeDefined()
    expect(dialog.getByText('@webhook-cloudfield-main-repo-nightly-triage')).toBeDefined()
    for (const copy of dialog.getAllByRole('button', { name: /Copy/ })) fireEvent.click(copy)
    await waitFor(() => expect(written.mock.calls.map(([text]) => text)).toEqual([
      'https://edge.example/mcp/srv/triggers/trg-1',
      '{"title":"$EVENT_TITLE","group":"$AGGREG_KEY","status":"$ALERT_TRANSITION","link":"$LINK","text":"$TEXT_ONLY_MSG"}',
      '{"Authorization":"Bearer first-key"}',
    ]))
    expect(dialog.getByRole('status').textContent).toContain('Listening for the first request')

    state.list = [trigger({ last_request_at: new Date().toISOString() })]
    await act(() => vi.advanceTimersByTimeAsync(3_000))
    await waitFor(() => expect(dialog.getByRole('status').textContent).toContain('Connected. A request arrived'))
  })

  it('asks for the secret of a tool that signs, and keeps what was typed until it is saved', async () => {
    seed()
    const { client } = server()
    render(<Templates client={client} />)
    fireEvent.click(await waitFor(() => section().getByRole('button', { name: 'Sentry: Connect' })))
    const dialog = within(await screen.findByRole('dialog'))
    await pick(dialog)
    fireEvent.click(dialog.getByRole('button', { name: 'Connect' }))
    await waitFor(() => expect(dialog.getByRole('status').textContent).toContain('Requests from Sentry are refused until you save its client secret'))
    expect(dialog.getByRole('button', { name: 'Finish later' })).toBeDefined()
    const field = dialog.getByLabelText('Client secret') as HTMLInputElement
    expect(field.type).toBe('password')
    fireEvent.change(field, { target: { value: 'sentry-client-secret' } })
    expect(dialog.queryByRole('button', { name: 'Finish later' })).toBeNull()
    vi.mocked(client.triggerSave).mockRejectedValueOnce(new Error('the server did not answer'))
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    expect(await dialog.findByText('the server did not answer')).toBeDefined()
    expect(field.value).toBe('sentry-client-secret')
    fireEvent.submit(field.form!)
    await waitFor(() => expect(client.triggerSave).toHaveBeenLastCalledWith({ workspace_id: workspace.id, template: template.name, provider: 'sentry', secret: 'sentry-client-secret' }))
    await waitFor(() => expect(dialog.getByRole('status').textContent).toContain('Listening for the first request'))
    expect(field.value).toBe('')
    expect(dialog.getByRole('button', { name: 'Done' })).toBeDefined()
  })

  it('opens a connection from its template, changes its limit and key, and disconnects it after asking', async () => {
    seed()
    const { client } = server([trigger({ last_request_at: '2026-12-31T10:00:00Z' })])
    render(<Templates client={client} />)
    const pane = within(await waitFor(() => detail(template.name)))
    fireEvent.click(await pane.findByRole('button', { name: /^Datadog/ }))
    const dialog = within(await screen.findByRole('dialog'))
    fireEvent.change(dialog.getByLabelText('Most sessions an hour'), { target: { value: '90' } })
    expect(dialog.getByRole('button', { name: 'Save' }).hasAttribute('disabled')).toBe(true)
    fireEvent.change(dialog.getByLabelText('Most sessions an hour'), { target: { value: '12' } })
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(client.triggerSave).toHaveBeenLastCalledWith(expect.objectContaining({ hourly_limit: 12 })))
    await waitFor(() => expect(dialog.queryByRole('button', { name: 'Save' })).toBeNull())
    expect(dialog.getByRole('status').textContent).toContain('Connected')
    fireEvent.click(dialog.getByRole('button', { name: 'New key…' }))
    expect(client.triggerSave).toHaveBeenCalledTimes(1)
    fireEvent.click(await screen.findByRole('button', { name: 'Make new key' }))
    await waitFor(() => expect(client.triggerSave).toHaveBeenLastCalledWith(expect.objectContaining({ new_key: true })))
    await waitFor(() => expect(dialog.getByRole('status').textContent).toContain('Listening for the first request'))
    fireEvent.click(await waitFor(() => dialog.getAllByRole('button', { name: /Copy/ })[2]!))
    await waitFor(() => expect(written).toHaveBeenLastCalledWith('{"Authorization":"Bearer second-key"}'))

    fireEvent.click(dialog.getByRole('button', { name: 'Disconnect…' }))
    const ask = within(await screen.findByRole('dialog', { name: 'Disconnect Datadog?' }))
    expect(ask.getByText(/no longer launch/)).toBeDefined()
    expect(client.triggerDelete).not.toHaveBeenCalled()
    fireEvent.click(ask.getByRole('button', { name: 'Disconnect' }))
    await waitFor(() => expect(client.triggerDelete).toHaveBeenCalledWith(workspace.id, 'trg-1'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('lets an admin make another member’s connection theirs, and says what that stops', async () => {
    const members = { [alice.id]: alice, [bob.id]: bob }
    seed({ members, info: { ...serverInfo, features: ['web-request-triggers'], member: { ...alice, role: 'super_admin' } }, workspaces: { [workspace.id]: { ...workspace, role: 'admin' } } })
    const { client } = server([trigger({ member_id: bob.id, last_request_at: '2026-12-31T10:00:00Z' })], { templateList: vi.fn(async () => [{ ...template, permission: 'root' as const }]) })
    render(<Templates client={client} />)
    fireEvent.click(await within(await waitFor(() => detail(template.name))).findByRole('button', { name: /^Datadog/ }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByText(`${bob.display_name} connected it. Each problem Datadog reports starts a session as ${bob.display_name}.`)).toBeDefined()
    expect(dialog.queryByLabelText('Most sessions an hour')).toBeNull()
    expect(dialog.getByText(/stops working at once/)).toBeDefined()
    expect(dialog.getByText(/has Root access/)).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Make it mine' }))
    fireEvent.click((await waitFor(() => dialog.getAllByRole('button', { name: /Copy/ })))[2]!)
    await waitFor(() => expect(written).toHaveBeenLastCalledWith('{"Authorization":"Bearer second-key"}'))
    expect(client.triggerSave).toHaveBeenCalledWith({ workspace_id: workspace.id, template: template.name, provider: 'datadog', take_over: true })
    expect(dialog.queryByRole('button', { name: 'Make it mine' })).toBeNull()
  })

  it('only shows a member another’s connection', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob }, info: { ...serverInfo, features: ['web-request-triggers'], member: { ...alice, role: 'collaborator' } }, workspaces: { [workspace.id]: { ...workspace, role: 'collaborator' } } })
    const { client } = server([trigger({ member_id: bob.id })])
    render(<Templates client={client} />)
    fireEvent.click(await within(await waitFor(() => detail(template.name))).findByRole('button', { name: /^Datadog/ }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByText(`Only ${bob.display_name} or a workspace admin can change it.`)).toBeDefined()
    for (const name of ['Make it mine', 'Disconnect…']) expect(dialog.queryByRole('button', { name })).toBeNull()
  })

  it('keeps the dialog open with the server’s words when it refuses', async () => {
    seed()
    const { client } = server([], { triggerSave: vi.fn(async () => { throw new Error('trigger.save: only the trigger’s creator may change it') }) })
    render(<Templates client={client} />)
    fireEvent.click(await waitFor(() => section().getByRole('button', { name: 'Grafana: Connect' })))
    const dialog = within(await screen.findByRole('dialog'))
    await pick(dialog)
    fireEvent.click(dialog.getByRole('button', { name: 'Connect' }))
    expect(await dialog.findByText(/only the trigger’s creator may change it/)).toBeDefined()
    expect(dialog.getByRole('button', { name: 'Connect' })).toBeDefined()
  })

  it('opens a connected tool on its connections, the unfinished one among them, and connects another', async () => {
    const other = { ...template, id: 'tpl_2', name: 'release-notes', task: 'write them' }
    seed()
    const { client } = server([trigger({ provider: 'sentry', signs: true, needs_secret: true })], { templateList: vi.fn(async () => [template, other]) })
    render(<Templates client={client} />)
    const tile = await waitFor(() => section().getByRole('button', { name: 'Sentry: Finish setup' }))
    fireEvent.click(tile)
    let dialog = within(await screen.findByRole('dialog'))
    fireEvent.click(dialog.getByRole('button', { name: new RegExp(`^${template.name}.*Finish setup`) }))
    expect(dialog.getByText(`launches ${template.name}`)).toBeDefined()
    expect(dialog.getByLabelText('Client secret')).toBeDefined()
    expect(client.triggerSave).not.toHaveBeenCalled()

    fireEvent.click(dialog.getByRole('button', { name: 'Finish later' }))
    fireEvent.click(tile)
    dialog = within(await screen.findByRole('dialog'))
    fireEvent.click(dialog.getByRole('button', { name: 'Connect another template' }))
    await pick(dialog, 'release-notes')
    expect(screen.queryByRole('option', { name: template.name })).toBeNull()
    fireEvent.click(dialog.getByRole('button', { name: 'Connect' }))
    await waitFor(() => expect(client.triggerSave).toHaveBeenLastCalledWith({ workspace_id: workspace.id, template: 'release-notes', provider: 'sentry' }))
  })

  it('follows a change made elsewhere while the dialog is open', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob } })
    const { client, state } = server()
    render(<Templates client={client} />)
    const connect = await waitFor(() => section().getByRole('button', { name: 'Sentry: Connect' }))
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    fireEvent.click(connect)
    const dialog = within(await screen.findByRole('dialog'))
    await pick(dialog)
    fireEvent.click(dialog.getByRole('button', { name: 'Connect' }))
    await waitFor(() => expect(dialog.getByRole('status').textContent).toContain('refused until'))
    state.list = [{ ...state.list[0]!, needs_secret: false }]
    await act(() => vi.advanceTimersByTimeAsync(3_000))
    await waitFor(() => expect(dialog.getByRole('status').textContent).toContain('Listening'))
    state.list = [{ ...state.list[0]!, member_id: bob.id }]
    await act(() => vi.advanceTimersByTimeAsync(3_000))
    expect(await dialog.findByText(new RegExp(`^${bob.display_name} connected it`))).toBeDefined()
  })

  it('offers a viewer no connection to make', async () => {
    seed({ info: { ...serverInfo, features: ['web-request-triggers'], member: { ...alice, role: 'viewer' } }, workspaces: { [workspace.id]: { ...workspace, role: 'viewer' } } })
    render(<Templates client={server([trigger()]).client} />)
    const pane = within(await waitFor(() => detail(template.name)))
    expect(await pane.findByRole('button', { name: /^Datadog/ })).toBeDefined()
    expect(pane.queryByRole('button', { name: 'Connect tool…' })).toBeNull()
    expect(screen.queryByRole('region', { name: 'Trigger on web request' })).toBeNull()
  })

  it('says which tools a delete disconnects', async () => {
    seed()
    const { client, state } = server([trigger(), trigger({ id: 'trg-2', provider: 'sentry' })], { templateDelete: vi.fn(async () => void (state.list = [])) })
    render(<Templates client={client} />)
    await within(await waitFor(() => detail(template.name))).findByRole('button', { name: /^Datadog/ })
    await rowAction('Delete…')
    const ask = within(await screen.findByRole('alertdialog'))
    expect(ask.getByText(/and disconnects Datadog and Sentry\./)).toBeDefined()
    fireEvent.click(ask.getByRole('button', { name: 'Delete' }))
    expect(await section().findByRole('button', { name: 'Datadog: Connect' })).toBeDefined()
  })

  it('says why no tool can reach the server instead of offering one', async () => {
    seed()
    const { client, state } = server()
    state.unavailable = 'this server has no edge (edge-url is empty), so no tool can reach it'
    render(<Templates client={client} />)
    expect(await screen.findByText(/This server has no edge/)).toBeDefined()
    expect(section().queryByRole('button')).toBeNull()
    expect(within(detail(template.name)).queryByRole('button', { name: 'Connect tool…' })).toBeNull()
  })

  it('offers none of it where the server has no triggers', async () => {
    // The gateway offers every method whatever the server has.
    seed({ info: serverInfo })
    const { client } = server()
    render(<Templates client={client} />)
    await waitFor(() => expect(detail(template.name)).toBeDefined())
    expect(screen.queryByRole('region', { name: 'Trigger on web request' })).toBeNull()
    expect(client.triggerList).not.toHaveBeenCalled()
  })

  it('counts and filters what launches on a web request, and shows its tools on the card', async () => {
    const other = { ...template, id: 'tpl_2', name: 'release notes' }
    seed()
    const { client } = server([trigger({ provider: 'pagerduty' })], { templateList: vi.fn(async () => [template, other]), scheduleList: vi.fn(async () => [schedule]) })
    render(<Templates client={client} />)
    const filter = within(await screen.findByRole('radiogroup', { name: 'Show' }))
    fireEvent.click(await filter.findByRole('radio', { name: 'On web request, 1' }))
    expect(filter.getByRole('radio', { name: 'Scheduled, 1' })).toBeDefined()
    expect(filter.getByRole('radio', { name: 'By hand, 1' })).toBeDefined()
    const option = screen.getByRole('option', { name: `Template ${template.name}` })
    expect(within(option).getByRole('img', { name: 'PagerDuty' })).toBeDefined()
    expect(option.textContent).toContain('Waiting for a request')
    expect(screen.queryByRole('option', { name: 'Template release notes' })).toBeNull()
  })

  it('lists what each request became, opens its session and links only to the tool', async () => {
    seed()
    const { client } = server([trigger({ provider: 'sentry' })], {
      triggerRequests: vi.fn(async () => [
        request({ seen: 14, resolved: true, link: 'https://acme.sentry.io/issues/1/', run: run({ id: 'run_9' }) }),
        request({ id: 'req-2', title: 'Timeout', state: 'limited' }),
        request({ id: 'req-3', title: 'Refused', state: 'failed', error: 'budget: over the cap' }),
        request({ id: 'req-4', title: 'Gone', state: 'launched' }),
        request({ id: 'req-5', title: 'Blip', state: 'withdrawn', resolved: true }),
        request({ id: 'req-6', title: 'Sixth', state: 'queued', error: 'no awake session is free' }),
      ]),
    })
    render(<Templates client={client} />)
    const list = within(await screen.findByRole('region', { name: 'Recent requests' }))
    expect(await list.findByText('seen 14 times / resolved')).toBeDefined()
    expect(list.getByRole('link', { name: 'Open in Sentry' }).getAttribute('href')).toBe('https://acme.sentry.io/issues/1/')
    for (const text of ['Over the hourly limit, started nothing', 'budget: over the cap', 'Its session was deleted', 'Resolved before a session started']) expect(list.getByText(text)).toBeDefined()
    expect(list.queryByText('Sixth')).toBeNull()
    fireEvent.click(list.getByRole('button', { name: 'Show 1 more' }))
    expect(list.getByText('Waiting to start')).toBeDefined()
    fireEvent.click(list.getByRole('button', { name: 'TypeError: total is undefined' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_9' } })
  })

  it('says that it could not read the connections instead of offering to make them', async () => {
    seed()
    const { client, state } = server([trigger()])
    const read = vi.mocked(client.triggerList).mockRejectedValueOnce(new Error('trigger.list: permission denied'))
    render(<Templates client={client} />)
    expect(await section().findByText('trigger.list: permission denied')).toBeDefined()
    expect(section().queryByRole('button', { name: /Connect/ })).toBeNull()
    const pane = within(detail(template.name))
    expect(pane.queryByText('By hand')).toBeNull()
    expect(screen.getByRole('option', { name: `Template ${template.name}` }).textContent).not.toContain('By hand')
    expect(screen.queryByRole('radio', { name: /^By hand/ })).toBeNull()
    await rowAction('Delete…')
    const ask = within(await screen.findByRole('alertdialog'))
    expect(ask.getByText(/and disconnects any tool that launches it\./)).toBeDefined()
    fireEvent.click(ask.getByRole('button', { name: 'Cancel' }))
    expect(pane.queryByRole('button', { name: 'Connect tool…' })).toBeNull()
    fireEvent.click(section().getByRole('button', { name: 'Retry' }))
    expect(await section().findByRole('button', { name: 'Datadog: Waiting for a request' })).toBeDefined()
    expect(section().queryByText('trigger.list: permission denied')).toBeNull()
    expect(read).toHaveBeenCalledTimes(2)
    expect(state.list).toHaveLength(1)
  })

  it('can still disconnect a tool once the server has no edge', async () => {
    seed()
    const { client, state } = server([trigger({ url: undefined })])
    state.unavailable = 'this server has no edge (edge-url is empty), so no tool can reach it'
    render(<Templates client={client} />)
    fireEvent.click(await within(await waitFor(() => detail(template.name))).findByRole('button', { name: /^Datadog/ }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByText(/This server has no edge/)).toBeDefined()
    expect(dialog.queryByRole('button', { name: /Copy/ })).toBeNull()
    fireEvent.click(dialog.getByRole('button', { name: 'Disconnect…' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Disconnect' }))
    await waitFor(() => expect(client.triggerDelete).toHaveBeenCalledWith(workspace.id, 'trg-1'))
  })

  it('draws the connections it knew at once when the page opens again', async () => {
    seed()
    const { client, state } = server([trigger({ provider: 'sentry', last_request_at: '2026-12-31T10:00:00Z' })], { triggerRequests: vi.fn(async () => [request()]) })
    const first = render(<Templates client={client} />)
    await section().findByRole('button', { name: 'Sentry: 1 template' })
    await screen.findByText('TypeError: total is undefined')
    first.unmount()
    vi.mocked(client.triggerList).mockReturnValueOnce(new Promise(() => {}))
    vi.mocked(client.triggerRequests).mockReturnValueOnce(new Promise(() => {}))
    const again = render(<Templates client={client} />)
    expect(section().getByRole('button', { name: 'Sentry: 1 template' })).toBeDefined()
    expect(screen.getByText('TypeError: total is undefined')).toBeDefined()
    again.unmount()
    // Another member starts over.
    state.list = []
    act(() => useStore.setState({ identityKey: 'bob@one' }))
    render(<Templates client={client} />)
    expect(screen.queryByRole('button', { name: 'Sentry: 1 template' })).toBeNull()
  })

  it('drops a list that answers after the workspace changed', async () => {
    seed()
    let answer = (_: { triggers: Trigger[] }) => {}
    const { client } = server([], {
      triggerList: vi.fn((id: string) => id === workspace.id ? new Promise<{ triggers: Trigger[] }>((resolve) => { answer = resolve }) : Promise.resolve({ triggers: [] })),
    })
    render(<Templates client={client} />)
    act(() => useStore.getState().setActiveWorkspace(otherWorkspace.id))
    await act(async () => answer({ triggers: [trigger()] }))
    expect(section().getByRole('button', { name: 'Datadog: Connect' })).toBeDefined()
  })
})
