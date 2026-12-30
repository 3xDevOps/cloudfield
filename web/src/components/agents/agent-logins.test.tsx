import { act, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { type ComponentProps } from 'react'
import { firstAutomaticLogin, LoginList, useAgentLogins, useLoginEdits } from '@/components/agents/agent-logins'
import type { Api } from '@/lib/api'
import { clockTime } from '@/lib/format'
import type { AgentLogin, AgentLoginListResult } from '@/lib/types'
import { useStore } from '@/store'
import { alice, fakeApi } from '@/test/fixtures'
import { stillWaiting } from '@/store/optimistic'
import { useLoginUsage } from './agent-usage'

const logins: AgentLogin[] = [
  { id: 'default', name: 'default', kind: 'subscription', plan: 'max', email: 'alice@example.test', organization_name: 'Alice personal', automatic: true, position: 0 },
  { id: 'lgn-work0000001', name: 'work', kind: 'subscription', plan: 'pro', email: 'alice@work.example.test', organization_name: 'Example Co', automatic: true, position: 1 },
  { id: 'lgn-console0001', name: 'console', kind: 'console', email: 'alice@example.test', organization_name: 'Alice API', per_use: true, automatic: false, position: 2 },
]

function LoginsWithUsage(props: Omit<ComponentProps<typeof LoginList>, 'usage' | 'client' | 'edits'> & { client: Api }) {
  const usage = useLoginUsage(props.client, props.logins)
  const edits = useLoginEdits(props.logins, props.onChanged)
  return <LoginList {...props} usage={usage} edits={edits} firstAutomatic={props.firstAutomatic ?? firstAutomaticLogin(props.logins)?.id} />
}

async function choose(user: ReturnType<typeof userEvent.setup>, name: string, action: 'Rename' | 'Remove') {
  await user.click(screen.getByRole('button', { name: `More for ${name}` }))
  await user.click(screen.getByRole('menuitem', { name: `${action} ${name}` }))
}

function show(over: Parameters<typeof fakeApi>[0] = {}) {
  const client = fakeApi(over)
  const onChanged = vi.fn(async () => true)
  render(<LoginsWithUsage logins={logins} client={client} onChanged={onChanged} />)
  return { client, onChanged }
}

const row = (name: string) => screen.getByRole('listitem', { name: `Login ${name}` })

describe('login list', () => {
  it('lists the logins in order with what each one is', async () => {
    const { client } = show({
      accountUsage: vi.fn(async (params: { login?: string } = {}) => ({
        account_member_id: alice.id,
        login: params.login,
        providers: params.login ? [] : [{ provider: 'claude' as const, status: 'ok' as const, windows: [{ id: 'five_hour', label: '5-hour', used_percent: 42 }], checked_at: '2026-11-26T10:00:00Z' }],
      })),
    })
    const items = within(screen.getByRole('list', { name: 'Claude Code logins in priority order' })).getAllByRole('listitem')
    expect(items.map((item) => item.getAttribute('aria-label'))).toEqual(['Login default', 'Login work', 'Login console'])

    expect(items.map((item) => item.textContent?.charAt(0))).toEqual(['1', '2', '3'])
    expect(row('default').textContent).toContain('Subscription / max / alice@example.test / Alice personal')
    expect(within(row('default')).getByText('Used by default')).toBeDefined()
    expect(row('work').textContent).not.toContain('Used by default')
    expect(await within(row('default')).findByRole('meter', { name: 'Login default 5-hour used', value: { now: 42 } })).toBeDefined()
    expect(within(row('work')).queryByText('Billed per use')).toBeNull()
    expect(within(row('console')).getByTitle('Billed per use to Alice API').textContent).toContain('Billed per use')
    expect(client.accountUsage).toHaveBeenCalledWith({})
    expect(client.accountUsage).toHaveBeenCalledWith({ login: 'lgn-work0000001' })

    expect(within(row('default')).queryByRole('button', { name: 'More for default' })).toBeNull()
    expect(row('default').textContent).toContain('Your default login, kept in your home. It cannot be renamed or removed.')
    expect(within(row('work')).getByRole('button', { name: 'More for work' })).toBeDefined()
    expect(within(row('default')).getByRole('button', { name: 'Move default up' })).toHaveProperty('disabled', true)
    expect(within(row('default')).getByRole('button', { name: 'Move default down' })).toHaveProperty('disabled', false)
    expect(within(row('console')).getByRole('button', { name: 'Move console down' })).toHaveProperty('disabled', true)
    expect(within(screen.getByRole('region', { name: 'Claude Code logins' })).getByRole('link', { name: 'How logins work' }).getAttribute('href')).toBe('https://github.com/cloudfield-ai/cloudfield/blob/main/docs/agents.md#several-logins')
  })

  it('marks the first automatic login that can sign in and preserves each refusal', () => {
    const list = [logins[0]!, { ...logins[1]!, problem: 'Claude OAuth access token is expired' }, { ...logins[2]!, automatic: true }]
    render(<LoginsWithUsage logins={list} defaultProblem="Signed out" firstAutomatic={firstAutomaticLogin(list, true)?.id} client={fakeApi()} onChanged={async () => true} />)
    expect(row('default').textContent).toContain('Signed out')
    expect(row('work').textContent).toContain('Claude OAuth access token is expired')
    expect(row('console').contains(screen.getByText('Used by default'))).toBe(true)
  })

  it('sends the whole order, Automatic and a rename, then reads the list again', async () => {
    const user = userEvent.setup()
    const { client, onChanged } = show({
      agentLoginOrder: vi.fn(async () => ({})),
      agentLoginAutomatic: vi.fn(async () => ({})),
      agentLoginRename: vi.fn(async () => ({})),
    })
    await user.click(within(row('work')).getByRole('button', { name: 'Move work down' }))
    expect(client.agentLoginOrder).toHaveBeenCalledWith('claude', ['default', 'lgn-console0001', 'lgn-work0000001'])
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))

    await user.click(screen.getByRole('switch', { name: 'Automatic, console' }))
    expect(client.agentLoginAutomatic).toHaveBeenCalledWith('claude', 'lgn-console0001', true)
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(2))

    await choose(user, 'work', 'Rename')
    const field = screen.getByRole('textbox', { name: 'New name for work' })
    expect(document.activeElement).toBe(field)
    await user.clear(field)
    await user.type(field, 'office')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(client.agentLoginRename).toHaveBeenCalledWith('claude', 'lgn-work0000001', 'office')
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(3))
  })

  it('corrects spaces and capitals in a new name as typed, and leaves the rest for the server to refuse', async () => {
    const user = userEvent.setup()
    const refusal = `login name "my_work": use lowercase letters, digits and '-', starting with a letter or digit`
    const { client } = show({ agentLoginRename: vi.fn(async () => { throw new Error(refusal) }) })
    await choose(user, 'work', 'Rename')
    const field = screen.getByRole<HTMLInputElement>('textbox', { name: 'New name for work' })
    for (const [typed, corrected] of [['My Work', 'my-work'], [' personal', 'personal'], ['Personal', 'personal'], ['My_Work', 'my_work']]) {
      await user.clear(field)
      await user.type(field, typed)
      expect(field.value).toBe(corrected)
    }
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(client.agentLoginRename).toHaveBeenCalledWith('claude', 'lgn-work0000001', 'my_work')
    expect((await screen.findByRole('alert')).textContent).toBe(refusal)
  })

  it('sends a pasted new name as shown, a trailing non-breaking space included, for the server to refuse', async () => {
    const user = userEvent.setup()
    const refusal = `login name "my-work\\u00a0": use lowercase letters, digits and '-', starting with a letter or digit`
    const { client } = show({ agentLoginRename: vi.fn(async () => { throw new Error(refusal) }) })
    await choose(user, 'work', 'Rename')
    const field = screen.getByRole<HTMLInputElement>('textbox', { name: 'New name for work' })
    await user.clear(field)
    await user.paste('My Work\u00a0')
    expect(field.value).toBe('my-work\u00a0')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(client.agentLoginRename).toHaveBeenCalledWith('claude', 'lgn-work0000001', 'my-work\u00a0')
    expect((await screen.findByRole('alert')).textContent).toBe(refusal)
  })

  it('shows a refused rename and a refused order verbatim', async () => {
    const user = userEvent.setup()
    show({
      agentLoginRename: vi.fn(async () => { throw new Error('you already have a login named "console"') }),
      agentLoginOrder: vi.fn(async () => { throw new Error('login_ids must name each of your logins once, default included') }),
    })
    await choose(user, 'work', 'Rename')
    const field = screen.getByRole('textbox', { name: 'New name for work' })
    expect(document.activeElement).toBe(field)
    await user.clear(field)
    await user.type(field, 'console')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect((await screen.findByRole('alert')).textContent).toBe('you already have a login named "console"')
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'More for work' }))

    await user.click(within(row('work')).getByRole('button', { name: 'Move work up' }))
    expect((await screen.findByRole('alert')).textContent).toBe('login_ids must name each of your logins once, default included')
  })

  it('keeps the arrows off until the list is read again after a move, and reads it again after a refused one', async () => {
    const user = userEvent.setup()
    let reread = () => {}
    const onChanged = vi.fn(() => new Promise<boolean>((resolve) => { reread = () => resolve(true) }))
    const client = fakeApi({
      agentLoginOrder: vi.fn<Api['agentLoginOrder']>().mockResolvedValueOnce({}).mockRejectedValueOnce(new Error('login_ids must name each of your logins once, default included')),
    })
    render(<LoginsWithUsage logins={logins} client={client} onChanged={onChanged} />)
    await user.click(within(row('default')).getByRole('button', { name: 'Move default down' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    expect(within(row('work')).getByRole('button', { name: 'Move work down' })).toHaveProperty('disabled', true)
    await act(async () => reread())
    expect(within(row('work')).getByRole('button', { name: 'Move work down' })).toHaveProperty('disabled', false)

    await user.click(within(row('work')).getByRole('button', { name: 'Move work down' }))
    expect((await screen.findByRole('alert')).textContent).toBe('login_ids must name each of your logins once, default included')
    expect(onChanged).toHaveBeenCalledTimes(2)
  })

  it('distinguishes a 95% launch warning from a running session switching logins', async () => {
    show({
      accountUsage: vi.fn(async (params: { login?: string } = {}) => ({
        account_member_id: alice.id,
        login: params.login,
        providers: [{ provider: 'claude' as const, status: 'ok' as const, windows: [
          { id: 'five_hour', label: '5 hours', used_percent: params.login ? 20 : 95 },
        ], checked_at: new Date().toISOString() }],
      })),
    })
    expect(await within(row('default')).findByText(/At its limit/)).toBeDefined()
    expect(await within(row('work')).findByRole('meter', { name: 'Login work 5 hours used', value: { now: 20 } })).toBeDefined()
    const region = screen.getByRole('region', { name: 'Claude Code logins' })
    expect(region.textContent).toContain('Reaching a usage limit does not switch logins.')
  })

  it('says which login is at its limit and when it serves again, in days past 24 hours', async () => {
    const hour = 3_600_000
    const at = (hours: number) => new Date(Date.now() + hours * hour).toISOString()
    const windows: Record<string, { id: string; label: string; used_percent: number; resets_at: string }[]> = {
      default: [{ id: 'five_hour', label: '5 hours', used_percent: 94, resets_at: at(3) }, { id: 'seven_day', label: '7 days', used_percent: 58, resets_at: at(90) }],
      'lgn-work0000001': [{ id: 'five_hour', label: '5 hours', used_percent: 95, resets_at: at(1) }, { id: 'seven_day', label: '7 days', used_percent: 100, resets_at: at(40) }],
    }
    show({
      accountUsage: vi.fn(async (params: { login?: string } = {}) => ({
        account_member_id: alice.id,
        login: params.login,
        providers: [{ provider: 'claude' as const, status: 'ok' as const, windows: windows[params.login ?? 'default'] ?? [], checked_at: at(0) }],
      })),
    })
    expect(await within(row('work')).findByText('work: At its limit (7 days), resets in 1d 16h')).toBeDefined()
    expect(await within(row('default')).findByText('resets in 3d 18h')).toBeDefined()
    expect(row('default').textContent).not.toContain('At its limit')
    expect(row('console').textContent).not.toContain('At its limit')
  })

  it('says a login is at its limit only for the windows and the current read the server starts a session on', async () => {
    const resets = new Date(Date.now() + 72 * 3_600_000).toISOString()
    const usage: Record<string, { status: 'ok' | 'stale'; windows: { id: string; label: string; used_percent: number; resets_at: string }[] }> = {
      default: { status: 'ok', windows: [{ id: 'five_hour', label: '5 hours', used_percent: 40, resets_at: resets }, { id: 'seven_day', label: '7 days', used_percent: 40, resets_at: resets }, { id: 'seven_day_opus', label: '7 days (Opus)', used_percent: 97, resets_at: resets }] },
      'lgn-work0000001': { status: 'stale', windows: [{ id: 'five_hour', label: '5 hours', used_percent: 96, resets_at: resets }] },
    }
    show({
      accountUsage: vi.fn(async (params: { login?: string } = {}) => ({
        account_member_id: alice.id,
        login: params.login,
        providers: [{ provider: 'claude' as const, checked_at: resets, error: 'claude usage: 429 Too Many Requests', ...(usage[params.login ?? 'default'] ?? { status: 'ok' as const, windows: [] }) }],
      })),
    })
    expect(await within(row('default')).findByRole('meter', { name: 'Login default 7 days (Opus) used' })).toBeDefined()
    expect(await within(row('work')).findByRole('meter', { name: 'Login work 5 hours used' })).toBeDefined()
    expect(row('default').textContent).not.toContain('At its limit')
    expect(row('work').textContent).not.toContain('At its limit')
  })

  it('marks only a login whose session reports usage credits in use', () => {
    const at = new Date(Date.now() - 60_000).toISOString()
    render(<LoginsWithUsage logins={[logins[0]!, { ...logins[1]!, using_credits_at: at }]} client={fakeApi()} onChanged={async () => true} />)
    expect(within(row('work')).getByText('Using usage credits')).toBeDefined()
    expect(row('work').textContent).toContain(`A session on this login reported using usage credits at ${clockTime(at)}.`)
    expect(within(row('default')).queryByText('Using usage credits')).toBeNull()
  })
  it("says a Console login has no usage windows, and shows any other usage error verbatim", async () => {
    show({
      accountUsage: vi.fn(async (params: { login?: string } = {}) => {
        if (params.login === 'lgn-work0000001') throw new Error('account.usage: claude: credential file unavailable')
        return {
          account_member_id: alice.id,
          login: params.login,
          providers: params.login === 'lgn-console0001'
            ? [{ provider: 'claude' as const, status: 'unsupported' as const, windows: [], checked_at: '2026-11-26T10:00:00Z', error: 'an Anthropic Console sign-in or API key is billed by the API and has no usage windows' }]
            : [],
        }
      }),
    })
    expect(await within(row('console')).findByText('No usage windows')).toBeDefined()
    expect(row('console').textContent).not.toContain('Usage not read')
    expect(await within(row('work')).findByText('account.usage: claude: credential file unavailable')).toBeDefined()
    expect(row('work').textContent).toContain('Usage not read: ')
  })

  it('names the automatic login switch and describes per-use billing', async () => {
    show()
    expect(await screen.findByRole('switch', {
      name: 'Automatic, console',
      description: /billed per use to Alice API/,
    })).toBeDefined()
  })

  it('returns focus to the right login after cancelling removal', async () => {
    const user = userEvent.setup()
    show()
    const more = screen.getByRole('button', { name: 'More for work' })
    more.focus()
    await user.keyboard('{Enter}')
    await user.keyboard('{End}')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('menuitem', { name: 'Remove work' })))
    await user.keyboard('{Enter}')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Cancel' })))
    await user.keyboard('{Escape}')
    await waitFor(() => expect(document.activeElement).toBe(more))
  })

  it('confirms a removal, says Anthropic keeps the sign-in, and shows a refusal verbatim with ways to act on it', async () => {
    const user = userEvent.setup()
    const refusal = 'login "work" is in use by your sessions run-7kq2m9x4ab (they hold it until they end and their sandboxes are removed)'
    const navigate = vi.fn()
    const original = useStore.getState().navigate
    useStore.setState({ navigate })
    onTestFinished(() => { useStore.setState({ navigate: original }) })
    const { client, onChanged } = show({ agentLoginRemove: vi.fn(async () => { throw new Error(refusal) }) })
    await choose(user, 'work', 'Remove')
    const dialog = screen.getByRole('alertdialog', { name: 'Remove the login “work”?' })
    expect(dialog.textContent).toContain('Signed in as alice@work.example.test / Example Co.')
    expect(dialog.textContent).toContain('It does not sign the login out at Anthropic')
    expect(within(dialog).getByRole('button', { name: 'Remove' }).className).toContain('bg-state-failed')
    await user.click(within(dialog).getByRole('button', { name: 'Remove' }))
    expect(client.agentLoginRemove).toHaveBeenCalledWith('claude', 'lgn-work0000001')
    expect(await within(dialog).findByText(refusal)).toBeDefined()
    expect(within(dialog).queryByRole('button', { name: 'Remove' })).toBeNull()
    expect(onChanged).toHaveBeenCalledTimes(1)
    await user.click(within(dialog).getByRole('button', { name: 'Open run-7kq2m9x4ab' }))
    expect(navigate).toHaveBeenCalledWith('run', { runId: 'run-7kq2m9x4ab' })
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it('marks windows kept from a failed refresh as the last read, with the error', async () => {
    show({
      accountUsage: vi.fn(async (params: { login?: string } = {}) => ({
        account_member_id: alice.id,
        login: params.login,
        providers: params.login ? [] : [{ provider: 'claude' as const, status: 'stale' as const, windows: [{ id: 'five_hour', label: '5-hour', used_percent: 42 }], checked_at: '2026-11-26T10:00:00Z', error: 'claude usage: 429 Too Many Requests' }],
      })),
    })
    expect(await within(row('default')).findByText('claude usage: 429 Too Many Requests')).toBeDefined()
    expect(row('default').textContent).toContain('Last read, not current: claude usage: 429 Too Many Requests')
    expect(within(row('default')).getByRole('meter', { name: 'Login default 5-hour used', value: { now: 42 } })).toBeDefined()
  })

  it('reads the list again after a refused rename and after a call the server may have run without answering', async () => {
    const user = userEvent.setup()
    const { onChanged } = show({
      agentLoginRename: vi.fn(async () => { throw new Error('you already have a login named "console"') }),
      agentLoginAutomatic: vi.fn(async () => { throw new Error('agent.login.automatic: server did not answer agent.login.automatic within 1m0s') }),
    })
    await choose(user, 'work', 'Rename')
    await user.clear(screen.getByRole('textbox', { name: 'New name for work' }))
    await user.type(screen.getByRole('textbox', { name: 'New name for work' }), 'console')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await user.click(screen.getByRole('switch', { name: 'Automatic, work' }))
    expect((await screen.findByRole('alert')).textContent).toBe('agent.login.automatic: server did not answer agent.login.automatic within 1m0s')
    expect(onChanged).toHaveBeenCalledTimes(2)
  })

  it('shows which control is pending and locks only it, saying when the server is slow', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    onTestFinished(() => { vi.useRealTimers() })
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    let answer = () => {}
    const { client } = show({
      agentLoginAutomatic: vi.fn(() => new Promise<unknown>((resolve) => { answer = () => resolve({}) })),
      agentLoginOrder: vi.fn(() => new Promise<unknown>(() => {})),
    })
    await user.click(screen.getByRole('switch', { name: 'Automatic, work' }))
    expect(within(row('work')).getByRole('status').textContent).toBe('Saving…')
    // Locked, it keeps its focus, and a second press sends nothing.
    expect(document.activeElement).toBe(screen.getByRole('switch', { name: 'Automatic, work' }))
    await user.click(screen.getByRole('switch', { name: 'Automatic, work' }))
    expect(client.agentLoginAutomatic).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('switch', { name: 'Automatic, work' }).getAttribute('aria-disabled')).toBe('true')
    expect(screen.getByRole('switch', { name: 'Automatic, default' }).getAttribute('aria-disabled')).toBe(null)
    expect(within(row('work')).getByRole('button', { name: 'Move work up' })).toHaveProperty('disabled', false)
    expect(within(row('console')).getByRole('button', { name: 'More for console' })).toHaveProperty('disabled', false)
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000) })
    expect(within(row('work')).getByRole('status').textContent).toBe(stillWaiting)
    await act(async () => answer())
    expect(within(row('work')).queryByRole('status')).toBeNull()
    expect(screen.getByRole('switch', { name: 'Automatic, work' }).getAttribute('aria-disabled')).toBe(null)

    await user.click(within(row('console')).getByRole('button', { name: 'Move console up' }))
    expect(client.agentLoginOrder).toHaveBeenCalledWith('claude', ['default', 'lgn-console0001', 'lgn-work0000001'])
    expect(within(row('console')).getByRole('status').textContent).toBe('Moving…')
    expect(within(row('default')).getByRole('button', { name: 'Move default down' })).toHaveProperty('disabled', true)
    expect(screen.getByRole('switch', { name: 'Automatic, default' }).getAttribute('aria-disabled')).toBe(null)
    expect(within(row('work')).getByRole('button', { name: 'More for work' })).toHaveProperty('disabled', false)
  })
})

/** A server keeping the logins in the order the calls leave them, read through the page's hook. */
function ServedLogins({ client }: { client: Api }) {
  const { logins: list, reload } = useAgentLogins(client, true)
  return list ? <LoginsWithUsage logins={list} client={client} onChanged={reload} /> : null
}

describe('login list against a server', () => {
  it('builds each move on the order the server answered for the one before', async () => {
    const user = userEvent.setup()
    let served = [...logins]
    const client = fakeApi({
      agentLoginState: vi.fn(async () => ({ agent: 'claude', logins: served.map((login, position) => ({ ...login, position })) })),
      agentLoginOrder: vi.fn(async (_agent: string, ids: string[]) => {
        served = ids.map((id) => served.find((login) => login.id === id)!)
        return {}
      }),
    })
    render(<ServedLogins client={client} />)
    await user.click(await within(await screen.findByRole('listitem', { name: 'Login console' })).findByRole('button', { name: 'Move console up' }))
    await waitFor(() => expect(within(row('console')).getByRole('button', { name: 'Move console up' })).toHaveProperty('disabled', false))
    await user.click(within(row('console')).getByRole('button', { name: 'Move console up' }))
    expect(client.agentLoginOrder).toHaveBeenLastCalledWith('claude', ['lgn-console0001', 'default', 'lgn-work0000001'])
    await waitFor(() => expect(within(screen.getByRole('list', { name: 'Claude Code logins in priority order' })).getAllByRole('listitem').map((item) => item.getAttribute('aria-label'))).toEqual(['Login console', 'Login default', 'Login work']))
  })
})

describe('login list reads', () => {
  it('keeps the newest read when an older one answers last', async () => {
    const answers: ((list: AgentLogin[]) => void)[] = []
    const client = fakeApi({ agentLoginState: vi.fn(() => new Promise<AgentLoginListResult>((resolve) => { answers.push((list) => resolve({ agent: 'claude', logins: list })) })) })
    const { result } = renderHook(() => useAgentLogins(client, true))
    let newest = Promise.resolve(true)
    act(() => { newest = result.current.reload() })
    await act(async () => {
      answers[1]!(logins)
      await newest
    })
    await act(async () => answers[0]!([logins[0]!]))
    expect(result.current.logins).toEqual(logins)
  })

  it("shows nothing of the member the gateway was bound to before, and drops that member's late answer", async () => {
    useStore.setState({ identityKey: 'member:alice' })
    onTestFinished(() => { useStore.setState({ identityKey: null }) })
    const answers: ((list: AgentLogin[]) => void)[] = []
    const client = fakeApi({ agentLoginState: vi.fn(() => new Promise<AgentLoginListResult>((resolve) => { answers.push((list) => resolve({ agent: 'claude', logins: list })) })) })
    const { result } = renderHook(() => useAgentLogins(client, true))
    await act(async () => answers[0]!(logins))
    expect(result.current.logins).toEqual(logins)

    const late = act(() => { result.current.reload() })
    await late
    act(() => useStore.setState({ identityKey: 'member:bob' }))
    expect(result.current.logins).toBeNull()
    await act(async () => answers[1]!(logins))
    expect(result.current.logins).toBeNull()
    const bobs = [{ id: 'default', name: 'default', automatic: true, position: 0 }]
    await act(async () => answers[2]!(bobs))
    expect(result.current.logins).toEqual(bobs)
  })

  it('links only the sessions a refusal lists, never a login named like one', async () => {
    const user = userEvent.setup()
    const named = { ...logins[1]!, name: 'run-abcdefghij' }
    const client = fakeApi({ agentLoginRemove: vi.fn(async () => { throw new Error('login "run-abcdefghij" is in use by your sessions run-7kq2m9x4ab, run-8kq2m9x4ab (end them)') }) })
    render(<LoginsWithUsage logins={[logins[0]!, named]} client={client} onChanged={async () => true} />)
    await choose(user, 'run-abcdefghij', 'Remove')
    const dialog = screen.getByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: 'Remove' }))
    expect(await within(dialog).findByRole('button', { name: 'Open run-7kq2m9x4ab' })).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Open run-8kq2m9x4ab' })).toBeDefined()
    expect(within(dialog).queryByRole('button', { name: 'Open run-abcdefghij' })).toBeNull()
  })
})
