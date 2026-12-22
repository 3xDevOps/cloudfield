import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { type ComponentProps } from 'react'
import { firstAutomaticLogin, LoginList, useAgentLogins, useLoginEdits } from '@/components/agents/agent-logins'
import type { Api } from '@/lib/api'
import { clockTime } from '@/lib/format'
import type { AgentLogin, AgentLoginListResult, Member } from '@/lib/types'
import { useStore } from '@/store'
import { alice, bob, fakeApi, serverInfo } from '@/test/fixtures'
import { stillWaiting } from '@/store/optimistic'
import { useLoginUsage } from './agent-usage'

const logins: AgentLogin[] = [
  { id: 'default', name: 'default', kind: 'subscription', plan: 'max', email: 'alice@example.test', organization_name: 'Alice personal', automatic: true, shared: true, position: 0 },
  { id: 'lgn-work0000001', name: 'work', kind: 'subscription', plan: 'pro', email: 'alice@work.example.test', organization_name: 'Example Co', automatic: true, shared: false, position: 1 },
  { id: 'lgn-console0001', name: 'console', kind: 'console', email: 'alice@example.test', organization_name: 'Alice API', per_use: true, automatic: false, shared: true, position: 2 },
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

function show(over: Parameters<typeof fakeApi>[0] = {}, sharedWith: Member[] | null = [bob]) {
  const client = fakeApi(over)
  const onChanged = vi.fn(async () => true)
  render(<LoginsWithUsage logins={logins} sharedWith={sharedWith} client={client} onChanged={onChanged} />)
  return { client, onChanged }
}

const row = (name: string) => screen.getByRole('listitem', { name: `Login ${name}` })

describe('login list', () => {
  it('lists the logins in order with what each one is and whom shares reach', async () => {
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
    expect(within(row('default')).getByText('Tried first')).toBeDefined()
    expect(row('work').textContent).not.toContain('Tried first')
    expect(row('default').textContent).toContain(`Sessions of the teammates you share your account with (${bob.display_name}) can run on this login too.`)
    expect(await within(row('default')).findByRole('meter', { name: 'Login default 5-hour used', value: { now: 42 } })).toBeDefined()
    expect(row('work').textContent).not.toContain('Sessions of')
    expect(row('work').textContent).not.toContain('your sessions')
    expect(within(row('work')).queryByText('Billed per use')).toBeNull()
    expect(within(row('console')).getByTitle('Billed per use to Alice API').textContent).toContain('Billed per use')
    expect(row('console').textContent).toContain('No new teammate session starts or moves onto it while Automatic is off; one already on it keeps running.')
    expect(row('console').textContent).not.toContain('Automatic sessions can move here')
    expect(screen.getByText(`Your account is shared with ${bob.display_name}: logins on for shares serve their sessions too.`, { exact: false })).toBeDefined()
    expect(client.accountUsage).toHaveBeenCalledWith({})
    expect(client.accountUsage).toHaveBeenCalledWith({ login: 'lgn-work0000001' })

    expect(within(row('default')).queryByRole('button', { name: 'More for default' })).toBeNull()
    expect(row('default').textContent).toContain('Your default login, kept in your home. It cannot be renamed or removed.')
    expect(within(row('work')).getByRole('button', { name: 'More for work' })).toBeDefined()
    expect(within(row('default')).getByRole('button', { name: 'Move default up' })).toHaveProperty('disabled', true)
    expect(within(row('default')).getByRole('button', { name: 'Move default down' })).toHaveProperty('disabled', false)
    expect(within(row('console')).getByRole('button', { name: 'Move console down' })).toHaveProperty('disabled', true)
    expect(screen.getByRole('region', { name: 'Claude Code logins' }).textContent).toContain('At launch, Cloudfield considers automatic logins in order and checks usage.')
    expect(within(screen.getByRole('region', { name: 'Claude Code logins' })).getByRole('link', { name: 'How logins work' }).getAttribute('href')).toBe('https://github.com/3xDevOps/cloudfield/blob/main/docs/agents.md#several-logins')
  })

  it('says when the account is shared with nobody', () => {
    show({}, [])
    expect(row('default').textContent).not.toContain('Sessions of')
    expect(screen.getByText('Your account is not shared with anyone.', { exact: false })).toBeDefined()
  })

  it('marks the first automatic login that can sign in and preserves each refusal', () => {
    const list = [logins[0]!, { ...logins[1]!, problem: 'Claude OAuth access token is expired' }, { ...logins[2]!, automatic: true }]
    render(<LoginsWithUsage logins={list} defaultProblem="Signed out" firstAutomatic={firstAutomaticLogin(list, true)?.id} sharedWith={[]} client={fakeApi()} onChanged={async () => true} />)
    expect(row('default').textContent).toContain('Signed out')
    expect(row('work').textContent).toContain('Claude OAuth access token is expired')
    expect(row('console').contains(screen.getByText('Tried first'))).toBe(true)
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
    render(<LoginsWithUsage logins={logins} sharedWith={[]} client={client} onChanged={onChanged} />)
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
    expect(region.textContent).toContain('At launch')
    fireEvent.click(within(region).getByRole('button', { name: 'How it works' }))
    expect(region.textContent).toContain('only with fallback enabled and a recognized usage-limit response')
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

  it('turns Use for shares through agent.login.share, and shows its refusal verbatim and reads the list again', async () => {
    const user = userEvent.setup()
    const refusal = 'you have no login "lgn-work0000001"'
    const share = vi.fn<Api['agentLoginShare']>().mockResolvedValueOnce({}).mockRejectedValueOnce(new Error(refusal))
    const { client, onChanged } = show({ agentLoginShare: share })
    expect(screen.getByRole('switch', { name: 'Use for shares, work' }).getAttribute('aria-checked')).toBe('false')
    await user.click(screen.getByRole('switch', { name: 'Use for shares, work' }))
    expect(client.agentLoginShare).toHaveBeenCalledWith('claude', 'lgn-work0000001', true)
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    await user.click(screen.getByRole('switch', { name: 'Use for shares, default' }))
    expect(client.agentLoginShare).toHaveBeenLastCalledWith('claude', 'default', false)
    expect((await screen.findByRole('alert')).textContent).toBe(refusal)
    expect(onChanged).toHaveBeenCalledTimes(2)
  })

  describe('usage credits', () => {
    const detail = "When this plan's limit is reached, sessions stay on this login and spend its usage credits. Turn usage credits on for this account at claude.ai first."
    const showWork = (work: Partial<AgentLogin>) =>
      render(<LoginsWithUsage logins={[logins[0]!, { ...logins[1]!, ...work }, logins[2]!]} sharedWith={[]} client={fakeApi()} onChanged={async () => true} />)
    beforeEach(() => { useStore.setState({ info: { ...serverInfo, features: ['logins', 'logins-usage-credits'] } }) })
    afterEach(() => { useStore.setState({ info: null }) })

    it('turns the switch through agent.login.usage_credits, pending until the list is read, and shows its refusal verbatim', async () => {
      const user = userEvent.setup()
      const refusal = 'login "default" is billed per use, so it has no plan limit and spends no usage credits'
      let answer = () => {}
      const credits = vi.fn<Api['agentLoginUsageCredits']>()
        .mockImplementationOnce(() => new Promise<unknown>((resolve) => { answer = () => resolve({}) }))
        .mockRejectedValueOnce(new Error(refusal))
      const { onChanged } = show({ agentLoginUsageCredits: credits })
      const work = screen.getByRole('switch', { name: 'Use usage credits, work', description: detail })
      expect(work.getAttribute('aria-checked')).toBe('false')
      await user.click(work)
      expect(credits).toHaveBeenCalledWith('claude', 'lgn-work0000001', true)
      expect(work.getAttribute('aria-disabled')).toBe('true')
      expect(within(row('work')).getByRole('status').textContent).toBe('Saving…')
      expect(screen.getByRole('switch', { name: 'Automatic, work' }).getAttribute('aria-disabled')).toBe(null)
      await act(async () => answer())
      expect(onChanged).toHaveBeenCalledTimes(1)
      expect(work.getAttribute('aria-disabled')).toBe(null)
      await user.click(screen.getByRole('switch', { name: 'Use usage credits, default' }))
      expect((await screen.findByRole('alert')).textContent).toBe(refusal)
      expect(onChanged).toHaveBeenCalledTimes(2)
    })

    it("says teammates' sessions spend the credits too, only where they can run on a login with the switch on", () => {
      const carol = { ...bob, id: 'member-carol', display_name: 'Carol' }
      const on = { usage_credits: true, automatic: true, shared: true }
      for (const [work, sharedWith, added] of [
        [on, [bob], ` Sessions of ${bob.display_name} here spend them too.`],
        [on, [bob, carol], ` Sessions of ${bob.display_name} and Carol here spend them too.`],
        [{ ...on, usage_credits: false }, [bob], ''],
        [{ ...on, shared: false }, [bob], ''],
        [{ ...on, automatic: false }, [bob], ''],
        [on, [], ''],
        [on, null, ''],
      ] as const) {
        const { unmount } = render(<LoginsWithUsage logins={[logins[0]!, { ...logins[1]!, ...work }]} sharedWith={sharedWith && [...sharedWith]} client={fakeApi()} onChanged={async () => true} />)
        expect(screen.getByRole('switch', { name: 'Use usage credits, work', description: `${detail}${added}` })).toBeDefined()
        unmount()
      }
    })

    it('turns the switch off on a login that has it on', async () => {
      const user = userEvent.setup()
      const credits = vi.fn<Api['agentLoginUsageCredits']>().mockResolvedValue({})
      render(<LoginsWithUsage logins={[logins[0]!, { ...logins[1]!, usage_credits: true }]} sharedWith={[]} client={fakeApi({ agentLoginUsageCredits: credits })} onChanged={async () => true} />)
      const work = screen.getByRole('switch', { name: 'Use usage credits, work' })
      expect(work.getAttribute('aria-checked')).toBe('true')
      await user.click(work)
      expect(credits).toHaveBeenCalledWith('claude', 'lgn-work0000001', false)
    })

    it('lets a login that is no longer a subscription turn a switch left on off, and says it does nothing', async () => {
      const user = userEvent.setup()
      const credits = vi.fn<Api['agentLoginUsageCredits']>().mockResolvedValue({})
      render(<LoginsWithUsage logins={[logins[0]!, { ...logins[2]!, usage_credits: true }]} sharedWith={[]} client={fakeApi({ agentLoginUsageCredits: credits })} onChanged={async () => true} />)
      const left = screen.getByRole('switch', { name: 'Use usage credits, console', description: 'Does nothing here: only a Claude subscription login spends usage credits.' })
      expect(left.getAttribute('aria-checked')).toBe('true')
      await user.click(left)
      expect(credits).toHaveBeenCalledWith('claude', 'lgn-console0001', false)
    })

    it('offers the switch on subscription logins alone, and on none against a server without it', () => {
      show()
      expect(screen.getAllByRole('switch', { name: /^Use usage credits/ }).map((item) => item.getAttribute('aria-label'))).toEqual(['Use usage credits, default', 'Use usage credits, work'])
      act(() => useStore.setState({ info: { ...serverInfo, features: ['logins'] } }))
      expect(screen.queryByRole('switch', { name: /^Use usage credits/ })).toBeNull()
    })

    it("says until when a login refused at its limit is passed over, and drops it once that passes", () => {
      vi.useFakeTimers({ now: new Date(2026, 11, 21, 14, 0) })
      onTestFinished(() => { vi.useRealTimers() })
      const until = new Date(2026, 11, 21, 14, 25).toISOString()
      showWork({ usage_credits: true, credits_refused_until: until })
      const words = `Claude refused at the limit. Passed over until ${clockTime(until)}.`
      expect(within(row('work')).getByText(words)).toBeDefined()
      expect(row('default').textContent).not.toContain('Claude refused')
      act(() => { vi.advanceTimersByTime(26 * 60_000) })
      expect(screen.queryByText(words)).toBeNull()
    })

    it('marks a login whose session reports usage credits in use, switch on or off, and claims nothing without a report', () => {
      const at = new Date(Date.now() - 60_000).toISOString()
      for (const usage_credits of [true, false]) {
        const { unmount } = showWork({ usage_credits, using_credits_at: at })
        expect(within(row('work')).getByText('Using usage credits')).toBeDefined()
        expect(row('work').textContent).toContain(`A session on this login reported using usage credits at ${clockTime(at)}.`)
        expect(within(row('default')).queryByText('Using usage credits')).toBeNull()
        unmount()
      }
      showWork({ usage_credits: true })
      expect(screen.queryByText('Using usage credits')).toBeNull()
      expect(row('work').textContent).not.toContain('Claude refused')
    })
  })

  describe('usage limit', () => {
    const at100 = 'Sessions start on this login until its plan limit.'
    const below = (percent: number) => `From ${percent}% used, new sessions start on another login with usage left.`
    const slider = (name: string) => screen.getByRole<HTMLInputElement>('slider', { name: `Use only up to, ${name}` })
    const withWork = (work: Partial<AgentLogin>, client = fakeApi(), onChanged = async () => true) =>
      render(<LoginsWithUsage logins={[logins[0]!, { ...logins[1]!, ...work }, logins[2]!]} sharedWith={[bob]} client={client} onChanged={onChanged} />)
    beforeEach(() => { useStore.setState({ info: { ...serverInfo, features: ['logins', 'logins-usage-credits', 'logins-usage-limit'] } }) })
    afterEach(() => { useStore.setState({ info: null }) })

    it('shows each subscription login its limit, 100% where the server keeps none, and what it does', () => {
      withWork({ usage_limit: 60 })
      expect(screen.getAllByRole('slider').map((item) => item.getAttribute('aria-label'))).toEqual(['Use only up to, default', 'Use only up to, work'])
      for (const [name, percent, detail] of [['default', 100, at100], ['work', 60, below(60)]] as const) {
        const item = slider(name)
        expect([item.value, item.min, item.max, item.step, item.getAttribute('aria-valuetext')]).toEqual([`${percent}`, '5', '100', '5', `${percent}%`])
        expect(screen.getByRole('slider', { name: `Use only up to, ${name}`, description: detail })).toBe(item)
        expect(within(row(name)).getByText(`${percent}%`)).toBeDefined()
      }
    })

    it('follows a drag and saves once, on release, pending until the list is read', async () => {
      let answer = () => {}
      const limit = vi.fn<Api['agentLoginUsageLimit']>(() => new Promise<unknown>((resolve) => { answer = () => resolve({}) }))
      const onChanged = vi.fn(async () => true)
      withWork({}, fakeApi({ agentLoginUsageLimit: limit }), onChanged)
      const work = slider('work')
      fireEvent.pointerDown(work)
      for (const value of ['80', '70', '65']) fireEvent.change(work, { target: { value } })
      expect(limit).not.toHaveBeenCalled()
      expect(work.getAttribute('aria-valuetext')).toBe('65%')
      expect(row('work').textContent).toContain(below(65))
      // The release can land off the track.
      fireEvent.pointerUp(document.body)
      fireEvent.blur(work)
      expect(limit.mock.calls).toEqual([['claude', 'lgn-work0000001', 65]])
      expect(work.getAttribute('aria-disabled')).toBe('true')
      expect(within(row('work')).getByRole('status').textContent).toBe('Saving…')
      // Its place is kept, so nothing below moves.
      expect(within(row('work')).getByText(below(65)).className).toContain('invisible')
      fireEvent.change(work, { target: { value: '40' } })
      fireEvent.keyUp(work)
      expect(work.value).toBe('65')
      await act(async () => answer())
      expect(onChanged).toHaveBeenCalledTimes(1)
      expect(limit).toHaveBeenCalledTimes(1)
      expect(work.getAttribute('aria-disabled')).toBe(null)
    })

    it('saves on key up and on blur, and nothing where the value is back as stored', () => {
      const limit = vi.fn<Api['agentLoginUsageLimit']>(() => new Promise<unknown>(() => {}))
      withWork({ usage_limit: 60 }, fakeApi({ agentLoginUsageLimit: limit }))
      fireEvent.change(slider('work'), { target: { value: '65' } })
      fireEvent.change(slider('work'), { target: { value: '60' } })
      fireEvent.keyUp(slider('work'), { key: 'ArrowLeft' })
      fireEvent.blur(slider('work'))
      expect(limit).not.toHaveBeenCalled()
      fireEvent.change(slider('work'), { target: { value: '55' } })
      fireEvent.keyUp(slider('work'), { key: 'ArrowLeft' })
      fireEvent.change(slider('default'), { target: { value: '95' } })
      fireEvent.blur(slider('default'))
      expect(limit.mock.calls).toEqual([['claude', 'lgn-work0000001', 55], ['claude', 'default', 95]])
    })

    it("drops a drag the browser takes over to scroll", () => {
      const client = fakeApi()
      withWork({ usage_limit: 60 }, client)
      fireEvent.pointerDown(slider('work'))
      fireEvent.change(slider('work'), { target: { value: '30' } })
      fireEvent.pointerCancel(slider('work'))
      fireEvent.blur(slider('work'))
      expect(slider('work').value).toBe('60')
      expect(client.agentLoginUsageLimit).not.toHaveBeenCalled()
    })

    it('saves what the finger that drags lets go of, whatever another finger does', () => {
      const limit = vi.fn<Api['agentLoginUsageLimit']>(() => new Promise<unknown>(() => {}))
      withWork({ usage_limit: 60 }, fakeApi({ agentLoginUsageLimit: limit }))
      const work = slider('work')
      fireEvent.pointerDown(work, { pointerId: 1, isPrimary: true })
      fireEvent.change(work, { target: { value: '40' } })
      fireEvent.pointerDown(document.body, { pointerId: 2 })
      fireEvent.pointerUp(document.body, { pointerId: 2 })
      fireEvent.pointerDown(work, { pointerId: 3 })
      fireEvent.pointerCancel(work, { pointerId: 3 })
      fireEvent.pointerUp(work, { pointerId: 3 })
      fireEvent.blur(work)
      expect(limit).not.toHaveBeenCalled()
      fireEvent.change(work, { target: { value: '25' } })
      fireEvent.pointerUp(document.body, { pointerId: 1 })
      expect(limit.mock.calls).toEqual([['claude', 'lgn-work0000001', 25]])
    })

    it('keeps a mouse drag while a finger, primary in its own right, touches the slider', () => {
      const limit = vi.fn<Api['agentLoginUsageLimit']>(() => new Promise<unknown>(() => {}))
      withWork({ usage_limit: 60 }, fakeApi({ agentLoginUsageLimit: limit }))
      const work = slider('work')
      fireEvent.pointerDown(work, { pointerId: 1, pointerType: 'mouse', isPrimary: true })
      fireEvent.change(work, { target: { value: '40' } })
      fireEvent.pointerDown(work, { pointerId: 2, pointerType: 'touch', isPrimary: true })
      fireEvent.pointerUp(work, { pointerId: 2, pointerType: 'touch', isPrimary: true })
      expect(limit).not.toHaveBeenCalled()
      fireEvent.change(work, { target: { value: '30' } })
      fireEvent.pointerUp(document.body, { pointerId: 1, pointerType: 'mouse', isPrimary: true })
      expect(limit.mock.calls).toEqual([['claude', 'lgn-work0000001', 30]])
    })

    it("shows the server's refusal verbatim and goes back to the stored value", async () => {
      const refusal = 'login "work" is billed per use, so it has no plan usage to limit'
      withWork({ usage_limit: 80 }, fakeApi({ agentLoginUsageLimit: vi.fn(async () => { throw new Error(refusal) }) }))
      fireEvent.change(slider('work'), { target: { value: '50' } })
      fireEvent.blur(slider('work'))
      expect((await screen.findByRole('alert')).textContent).toBe(refusal)
      await waitFor(() => expect(slider('work').value).toBe('80'))
    })

    it('hides against a server without it, and on other logins unless one still has a limit to set back', () => {
      const { unmount } = withWork({ kind: 'console', usage_limit: 60 })
      expect(screen.getByRole('slider', { name: 'Use only up to, work', description: 'Does nothing here: only a Claude subscription login has plan usage to limit. Set it back to 100%.' })).toBeDefined()
      expect(screen.queryByRole('slider', { name: 'Use only up to, console' })).toBeNull()
      unmount()
      act(() => useStore.setState({ info: { ...serverInfo, features: ['logins', 'logins-usage-credits'] } }))
      withWork({ usage_limit: 60 })
      expect(screen.queryByRole('slider')).toBeNull()
    })

    describe('on the usage bars', () => {
      const client = (over: Parameters<typeof fakeApi>[0] = {}) => fakeApi({
        accountUsage: vi.fn(async (params: { login?: string } = {}) => ({
          account_member_id: alice.id, login: params.login,
          providers: [{ provider: 'claude' as const, status: 'ok' as const, checked_at: new Date().toISOString(), windows: [{ id: 'five_hour', label: '5 hours', used_percent: 62 }] }],
        })),
        ...over,
      })
      const mark = (name: string) => row(name).querySelector<HTMLElement>('[data-slot="limit-line"]')

      it('keeps the mark at the stored limit through a drag, and moves it when the save lands', async () => {
        const api = client({ agentLoginUsageLimit: vi.fn(async () => ({})) })
        const list = (usage_limit: number) => <LoginsWithUsage logins={[logins[0]!, { ...logins[1]!, usage_limit }]} sharedWith={[]} client={api} onChanged={async () => true} />
        const { rerender } = render(list(60))
        await waitFor(() => expect(mark('work')?.style.left).toBe('60%'))
        expect(within(row('work')).getByRole('meter', { value: { text: '62% used; use only up to 60%' } })).toBeDefined()
        fireEvent.pointerDown(slider('work'), { pointerId: 1 })
        fireEvent.change(slider('work'), { target: { value: '30' } })
        expect(slider('work').value).toBe('30')
        expect(mark('work')?.style.left).toBe('60%')
        await act(async () => { fireEvent.pointerUp(document.body, { pointerId: 1 }) })
        rerender(list(30))
        expect(mark('work')?.style.left).toBe('30%')
      })

      it('draws none on a login that is not a subscription, or against a server without the limit', async () => {
        const { unmount } = withWork({ kind: 'console', usage_limit: 60 }, client())
        expect(await within(row('work')).findByRole('meter', { value: { text: '62% used' } })).toBeDefined()
        expect(mark('work')).toBeNull()
        unmount()
        act(() => useStore.setState({ info: { ...serverInfo, features: ['logins'] } }))
        withWork({ usage_limit: 60 }, client())
        expect(await within(row('work')).findByRole('meter', { value: { text: '62% used' } })).toBeDefined()
        expect(mark('work')).toBeNull()
      })
    })

    it('says only that usage credits have no effect while the limit is below 100%, on or off', () => {
      for (const usage_credits of [true, false]) {
        const { unmount } = withWork({ usage_credits, usage_limit: 80, shared: true })
        const credits = screen.getByRole('switch', { name: 'Use usage credits, work', description: 'No effect while Use only up to is below 100%.' })
        expect(credits.getAttribute('aria-disabled')).toBe(null)
        unmount()
      }
      withWork({ usage_credits: true, usage_limit: 100, shared: true })
      expect(row('work').textContent).toContain('sessions stay on this login and spend its usage credits')
      expect(row('work').textContent).not.toContain('No effect')
    })

    it('says at 100% that sessions go on to spend usage credits where they are on', () => {
      withWork({ usage_credits: true })
      expect(screen.getByRole('slider', { name: 'Use only up to, work', description: 'Sessions start on this login up to its plan limit, then spend usage credits.' })).toBeDefined()
      expect(screen.getByRole('slider', { name: 'Use only up to, default', description: at100 })).toBeDefined()
    })

    it('explains what the limit counts and lets through under How it works, where a login has one to set', () => {
      const words = 'Use only up to counts 5 hour and 7 day usage. A running session keeps going past it, and a session still starts here when no other login has usage left.'
      const { unmount } = withWork({})
      fireEvent.click(screen.getByRole('button', { name: 'How it works' }))
      expect(screen.getByText(words)).toBeDefined()
      unmount()
      const lone = render(<LoginsWithUsage logins={[{ ...logins[0]!, usage_limit: 60 }]} sharedWith={[]} client={fakeApi()} onChanged={async () => true} />)
      fireEvent.click(screen.getByRole('button', { name: 'How it works' }))
      expect(screen.getByText(words)).toBeDefined()
      lone.unmount()
      act(() => useStore.setState({ info: { ...serverInfo, features: ['logins'] } }))
      withWork({})
      fireEvent.click(screen.getByRole('button', { name: 'How it works' }))
      expect(screen.queryByText(words)).toBeNull()
    })

    it.each([
      [62, 'work: At its 60% limit (5 hours)', 'text-muted'],
      [96, 'work: At its limit (5 hours)', 'text-text'],
    ])('says a login limited to 60%% that reads %i%% is there, and warns only at the plan limit', async (used, words, tone) => {
      const windows = [{ id: 'five_hour', label: '5 hours', used_percent: used }]
      withWork({ usage_limit: 60 }, fakeApi({
        accountUsage: vi.fn(async (params: { login?: string } = {}) => ({
          account_member_id: alice.id, login: params.login,
          providers: [{ provider: 'claude' as const, status: 'ok' as const, windows, checked_at: new Date().toISOString() }],
        })),
      }))
      const line = await within(row('work')).findByText(words)
      expect(line.className.split(' ')).toContain(tone)
      expect(!!line.querySelector('svg')).toBe(used >= 95)
      expect(row('default').textContent?.includes('At its')).toBe(used >= 95)
    })
  })

  it("says a Console login has no usage windows, and shows any other usage error verbatim", async () => {
    show({
      accountUsage: vi.fn(async (params: { login?: string } = {}) => {
        if (params.login === 'lgn-work0000001') throw new Error('account.usage: claude: credential file unavailable')
        return {
          account_member_id: alice.id,
          login: params.login,
          providers: params.login === 'lgn-console0001'
            ? [{ provider: 'claude' as const, status: 'unsupported' as const, windows: [], checked_at: '2026-11-26T10:00:00Z', error: 'an Anthropic Console sign-in is billed by the API and has no usage windows' }]
            : [],
        }
      }),
    })
    expect(await within(row('console')).findByText('No usage windows')).toBeDefined()
    expect(row('console').textContent).not.toContain('Usage not read')
    expect(await within(row('work')).findByText('account.usage: claude: credential file unavailable')).toBeDefined()
    expect(row('work').textContent).toContain('Usage not read: ')
  })

  it('says sessions can move onto a login billed per use and whom that charges, and whose sessions it serves', () => {
    const client = fakeApi()
    const { unmount } = render(<LoginsWithUsage logins={logins.map((login) => ({ ...login, automatic: true }))} sharedWith={[]} client={client} onChanged={async () => true} />)
    expect(row('console').textContent).toContain('Sessions can move here when the automatic logins above it run out, charged per use to Alice API.')
    expect(row('work').textContent).not.toContain('Sessions can move here')
    unmount()

    const carol = { ...bob, id: 'member-carol', display_name: 'Carol' }
    const shared = logins.map((login) => ({ ...login, automatic: true }))
    const { unmount: again } = render(<LoginsWithUsage logins={shared} sharedWith={[bob, carol]} client={client} onChanged={async () => true} />)
    expect(row('console').textContent).toContain(`Sessions of the teammates you share your account with (${bob.display_name} and Carol) can run on this login too, charged per use to Alice API.`)
    expect(row('default').textContent).toContain(`Sessions of the teammates you share your account with (${bob.display_name} and Carol) can run on this login too.`)
    expect(row('default').textContent).not.toContain('charged')
    again()

    render(<LoginsWithUsage logins={shared.map((login) => ({ ...login, organization_name: undefined }))} sharedWith={[bob]} client={client} onChanged={async () => true} />)
    expect(row('console').textContent).toContain(`Sessions of the teammates you share your account with (${bob.display_name}) can run on this login too, charged per use to login console.`)
    expect(within(row('console')).getByTitle('Billed per use to login console')).toBeDefined()
  })

  it('names each switch by login and keeps its billing or sharing description', async () => {
    const client = fakeApi()
    const shared = logins.map((login) => ({ ...login, automatic: true }))
    render(<LoginsWithUsage logins={shared} sharedWith={[bob]} client={client} onChanged={async () => true} />)
    expect(await screen.findByRole('switch', {
      name: 'Automatic, console',
      description: 'Sessions can move here when the automatic logins above it run out, charged per use to Alice API.',
    })).toBeDefined()
    expect(screen.getByRole('switch', {
      name: 'Use for shares, console',
      description: `Sessions of the teammates you share your account with (${bob.display_name}) can run on this login too, charged per use to Alice API.`,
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
    const refusal = "login \"work\" is in use by your sessions run-7kq2m9x4ab (they hold it until they end and their sandboxes are removed) and 1 of your teammates' sessions, which hold it until they end and their containers go (revoking the share you gave a teammate, with cloudfield account revoke <member-id>, moves their running sessions off it)"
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
    expect(dialog.textContent).toContain("Use for shares is off, so no teammate's session starts or moves onto this login now; one already on it holds it until it ends.")
    expect(within(dialog).queryByRole('button', { name: 'Remove' })).toBeNull()
    expect(onChanged).toHaveBeenCalledTimes(1)
    await user.click(within(dialog).getByRole('button', { name: 'Open run-7kq2m9x4ab' }))
    expect(navigate).toHaveBeenCalledWith('run', { runId: 'run-7kq2m9x4ab' })
    expect(screen.queryByRole('alertdialog')).toBeNull()

    await choose(user, 'work', 'Remove')
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Remove' }))
    await user.click(await screen.findByRole('button', { name: 'Revoke a share on Members' }))
    expect(navigate).toHaveBeenLastCalledWith('members')
  })

  it('claims nothing about shares while whom the account is shared with is unread, and shows why it is', () => {
    const { unmount } = render(<LoginsWithUsage logins={logins} sharedWith={null} client={fakeApi()} onChanged={async () => true} />)
    const section = screen.getByRole('region', { name: 'Claude Code logins' })
    expect(section.textContent).not.toContain('not shared')
    expect(section.textContent).not.toContain('Sessions of')
    unmount()

    render(<LoginsWithUsage logins={logins} sharedWith={null} sharedError="account.list: server unreachable: dial tcp: connection refused" client={fakeApi()} onChanged={async () => true} />)
    expect(screen.getByRole('region', { name: 'Claude Code logins' }).textContent).toContain('Whom your account is shared with was not read: account.list: server unreachable: dial tcp: connection refused')
    expect(screen.getByRole('region', { name: 'Claude Code logins' }).textContent).not.toContain('not shared with anyone')
  })

  it('says a share cannot use a default login kept as an API key or a Console profile', () => {
    for (const kind of ['api_key', 'console'] as const) {
      const { unmount } = render(<LoginsWithUsage logins={[{ ...logins[0]!, kind, plan: undefined }, logins[1]!]} sharedWith={[bob]} client={fakeApi()} onChanged={async () => true} />)
      expect(row('default').textContent).toContain('A share cannot use this kind of login.')
      expect(row('default').textContent).not.toContain('Sessions of')
      unmount()
    }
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
      agentLoginShare: vi.fn(async () => { throw new Error('agent.login.share: server did not answer agent.login.share within 1m0s') }),
    })
    await choose(user, 'work', 'Rename')
    await user.clear(screen.getByRole('textbox', { name: 'New name for work' }))
    await user.type(screen.getByRole('textbox', { name: 'New name for work' }), 'console')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await user.click(screen.getByRole('switch', { name: 'Use for shares, work' }))
    expect((await screen.findByRole('alert')).textContent).toBe('agent.login.share: server did not answer agent.login.share within 1m0s')
    expect(onChanged).toHaveBeenCalledTimes(2)
  })

  it('shows which control is pending and locks only it, saying when the server is slow', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    onTestFinished(() => { vi.useRealTimers() })
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    let answer = () => {}
    const { client } = show({
      agentLoginShare: vi.fn(() => new Promise<unknown>((resolve) => { answer = () => resolve({}) })),
      agentLoginOrder: vi.fn(() => new Promise<unknown>(() => {})),
    })
    await user.click(screen.getByRole('switch', { name: 'Use for shares, work' }))
    expect(within(row('work')).getByRole('status').textContent).toBe('Saving…')
    // Locked, it keeps its focus, and a second press sends nothing.
    expect(document.activeElement).toBe(screen.getByRole('switch', { name: 'Use for shares, work' }))
    await user.click(screen.getByRole('switch', { name: 'Use for shares, work' }))
    expect(client.agentLoginShare).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('switch', { name: 'Use for shares, work' }).getAttribute('aria-disabled')).toBe('true')
    expect(screen.getByRole('switch', { name: 'Automatic, work' }).getAttribute('aria-disabled')).toBe(null)
    expect(screen.getByRole('switch', { name: 'Use for shares, default' }).getAttribute('aria-disabled')).toBe(null)
    expect(within(row('work')).getByRole('button', { name: 'Move work up' })).toHaveProperty('disabled', false)
    expect(within(row('console')).getByRole('button', { name: 'More for console' })).toHaveProperty('disabled', false)
    await act(async () => { await vi.advanceTimersByTimeAsync(5_000) })
    expect(within(row('work')).getByRole('status').textContent).toBe(stillWaiting)
    await act(async () => answer())
    expect(within(row('work')).queryByRole('status')).toBeNull()
    expect(screen.getByRole('switch', { name: 'Use for shares, work' }).getAttribute('aria-disabled')).toBe(null)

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
  return list ? <LoginsWithUsage logins={list} sharedWith={[]} client={client} onChanged={reload} /> : null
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
    const bobs = [{ id: 'default', name: 'default', automatic: true, shared: true, position: 0 }]
    await act(async () => answers[2]!(bobs))
    expect(result.current.logins).toEqual(bobs)
  })

  it('links only the sessions a refusal lists, never a login named like one', async () => {
    const user = userEvent.setup()
    const named = { ...logins[1]!, name: 'run-abcdefghij' }
    const client = fakeApi({ agentLoginRemove: vi.fn(async () => { throw new Error('login "run-abcdefghij" is in use by your sessions run-7kq2m9x4ab, run-8kq2m9x4ab (end them)') }) })
    render(<LoginsWithUsage logins={[logins[0]!, named]} sharedWith={[]} client={client} onChanged={async () => true} />)
    await choose(user, 'run-abcdefghij', 'Remove')
    const dialog = screen.getByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: 'Remove' }))
    expect(await within(dialog).findByRole('button', { name: 'Open run-7kq2m9x4ab' })).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Open run-8kq2m9x4ab' })).toBeDefined()
    expect(within(dialog).queryByRole('button', { name: 'Open run-abcdefghij' })).toBeNull()
  })
})
