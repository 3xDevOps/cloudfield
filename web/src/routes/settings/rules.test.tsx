import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useStore } from '@/store'
import { run } from '@/test/fixtures'
import { memoryEntry } from '@/test/memory-fake'
import { budget, rule, seedRules, showRules } from '@/test/member-rules'
import { atViewport } from '@/test/viewport'

const headings = () => screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)

// Rows with selects and dialogs render slowly in jsdom on a loaded machine.
vi.setConfig({ testTimeout: 20_000 })

describe('Settings › Rules', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    seedRules()
  })

  it('groups rules enforced, judged, lapsed, off', async () => {
    showRules([
      rule({ id: 'rul-off', words: 'off rule', state: 'off', ended_reason: 'off' }),
      rule({ id: 'rul-judged', words: 'ask me about anything touching billing logic', enforcement: 'judged', sentence: undefined }),
      rule({ id: 'rul-held', words: '', held: true, sentence: 'Asks you before closing any session in shop.', said_at: '2026-12-15T09:00:00Z', held_at: '2026-12-12T09:00:00Z' }),
      rule({ id: 'rul-lapsed', words: 'lapsed rule', state: 'retired', ended_reason: 'lapsed', lapsed: true }),
      rule({ id: 'rul-old', words: 'older enforced', said_at: '2026-12-01T10:00:00Z' }),
      rule(),
    ])
    await screen.findByText('“Never merge into the release branch without me.”')
    expect(headings()).toEqual(['Add a rule', 'Enforced', 'Judged', 'Lapsed', 'Off', 'Always comes to you'])
    expect(document.getElementById('rule-list')).not.toBeNull()
    expect(document.getElementById('rule-add')).not.toBeNull()
    const enforced = screen.getByRole('region', { name: 'Enforced, 3 rules' })
    const rows = within(enforced).getAllByRole('listitem')
    expect(rows.map((row) => row.getAttribute('data-rule'))).toEqual(['rul-1', 'rul-old', 'rul-held'])
    expect(screen.getByRole('region', { name: 'Judged, 1 rules' })).toBeDefined()
    expect(screen.getByRole('region', { name: 'Lapsed, 1 rules' })).toBeDefined()
    expect(screen.queryByText('“off rule”')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: /Off/ }))
    expect(await screen.findByText('“off rule”')).toBeDefined()
  })

  it('a lapsed rule shows Ended with its date, never the Enforced badge', async () => {
    showRules([rule({ id: 'rul-lapsed', until_at: '2026-12-11', state: 'retired', ended_reason: 'lapsed', lapsed: true, applied_count: 2 })])
    const row = (await screen.findByText('“Never merge into the release branch without me.”')).closest('li')!
    expect(within(row).getByText('Ended 11 Dec')).toBeDefined()
    expect(within(row).queryByText('Enforced')).toBeNull()
    expect(within(row).queryByText(/^Enforced as/)).toBeNull()
    expect(within(row).getByText('It no longer applies.')).toBeDefined()
    expect(within(row).getByRole('button', { name: 'Keep…' })).toBeDefined()
    expect(within(row).getByRole('button', { name: 'Remove' })).toBeDefined()
    expect(within(row).queryByRole('switch')).toBeNull()
    expect(within(row).getByText(/applied 2 times$/).textContent).not.toContain('until')
  })

  it('a row shows the words, caption and enforced sentence', async () => {
    showRules([rule()])
    const row = (await screen.findByText('“Never merge into the release branch without me.”')).closest('li')!
    expect(within(row).getByText('Enforced')).toBeDefined()
    expect(within(row).getByText('shop')).toBeDefined()
    expect(within(row).getByText('You said this on 14 Dec in the Assistant · because CI is flaky on the release branch this week · until 21 Dec · applied 12 times')).toBeDefined()
    expect(within(row).getByText('Enforced as: Asks you before any merge into release/* in shop.')).toBeDefined()
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeDefined()
    expect(within(row).getByRole('button', { name: 'History 2' })).toBeDefined()
    expect(within(row).getByRole('switch', { name: '“Never merge into the release branch without me.”' }).getAttribute('aria-checked')).toBe('true')
  })

  it('a judged rule counts uses and says when it is not counted', async () => {
    showRules([
      rule({ id: 'rul-a', words: 'counted', enforcement: 'judged', sentence: undefined, used_count: 2, source: 'settings', reason: 'billing bugs cost real money', reason_by: 'assistant', until_at: undefined }),
      rule({ id: 'rul-b', words: 'uncounted', enforcement: 'judged', sentence: undefined, workspace_id: undefined, reason: '', until_at: undefined }),
    ])
    expect(await screen.findByText('You wrote this on 14 Dec in Settings · because billing bugs cost real money (the Assistant’s summary) · used 2 times')).toBeDefined()
    expect(screen.getByText('You said this on 14 Dec in the Assistant · Judged: not counted')).toBeDefined()
    expect(within(screen.getByText('“uncounted”').closest('li')!).getByText('All my workspaces')).toBeDefined()
  })

  it('Off saves at once and Undo turns it back on', async () => {
    const state = vi.fn(async ({ state: next }: { state: 'active' | 'off' }) => ({ rule: rule({ state: next, ended_reason: next === 'off' ? 'off' as const : '' as const, changed_at: next === 'off' ? '2026-12-15T10:00:00Z' : '2026-12-15T10:01:00Z' }) }))
    showRules([rule()], { assistantMemoryRuleState: state })
    const toggle = await screen.findByRole('switch', { name: '“Never merge into the release branch without me.”' })
    await userEvent.click(toggle)
    expect(state).toHaveBeenCalledWith({ id: 'rul-1', state: 'off', expected_changed_at: '2026-12-14T10:00:00Z' })
    const off = (await screen.findByText('Rule off: Never merge into the release branch without me.')).closest<HTMLElement>('[data-sonner-toast]')!
    await waitFor(() => expect(document.activeElement?.getAttribute('data-rule-switch')).toBe('rul-1'))
    expect(screen.getByRole('switch', { name: '“Never merge into the release branch without me.”' }).getAttribute('aria-checked')).toBe('false')
    await userEvent.click(within(off).getByRole('button', { name: 'Undo' }))
    expect(state).toHaveBeenLastCalledWith({ id: 'rul-1', state: 'active', expected_changed_at: '2026-12-15T10:00:00Z' })
    await waitFor(() => expect(screen.getByRole('switch', { name: '“Never merge into the release branch without me.”' }).getAttribute('aria-checked')).toBe('true'))
  })

  it('Edit saves a new version and Undo restores the one it replaced', async () => {
    const edited = rule({ id: 'rul-2', words: 'Never merge into release without me.', changed_at: '2026-12-15T10:00:00Z' })
    let held = [rule()]
    const edit = vi.fn(async () => {
      held = [edited]
      return { rule: edited }
    })
    const undo = vi.fn(async () => {
      held = [rule()]
      return { rule: { ...edited, state: 'retired' as const, ended_reason: 'undo' as const }, restored: rule() }
    })
    showRules([], { assistantMemoryRules: vi.fn(async () => ({ rules: held, budget })), assistantMemoryRuleEdit: edit, assistantMemoryRuleUndo: undo })
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    expect(screen.getByText('Changing the words does not change what is enforced. To change that, say it in the conversation.')).toBeDefined()
    const words = screen.getByRole('textbox', { name: 'Rule words' })
    fireEvent.change(words, { target: { value: 'Never merge into release without me.' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(edit).toHaveBeenCalledWith({ id: 'rul-1', expected_changed_at: '2026-12-14T10:00:00Z', words: 'Never merge into release without me.' })
    expect(await screen.findByText('“Never merge into release without me.”')).toBeDefined()
    const saved = screen.getByText('Rule saved').closest<HTMLElement>('[data-sonner-toast]')!
    await userEvent.click(within(saved).getByRole('button', { name: 'Undo' }))
    expect(undo).toHaveBeenCalledWith('rul-2')
    expect(await screen.findByText('“Never merge into the release branch without me.”')).toBeDefined()
    expect(screen.queryByText('“Never merge into release without me.”')).toBeNull()
  })

  it('a lapsed rule is kept with a new end, or removed from the page', async () => {
    const lapsed = rule({ id: 'rul-l', words: 'lapsed rule', until_at: '2026-12-11', state: 'retired', ended_reason: 'lapsed', lapsed: true })
    const edit = vi.fn(async () => ({ rule: rule({ id: 'rul-k', words: 'lapsed rule', until_at: '2026-12-22' }) }))
    const remove = vi.fn(async () => ({ rule: { ...lapsed, reviewed_at: '2026-12-15T10:00:00Z' } }))
    const client = showRules([lapsed, rule({ id: 'rul-l2', words: 'second lapsed', state: 'retired', ended_reason: 'lapsed', lapsed: true, said_at: '2026-12-01T10:00:00Z' })], { assistantMemoryRuleEdit: edit, assistantMemoryRuleRemove: remove })
    vi.mocked(client.assistantMemoryRules).mockResolvedValue({ rules: [rule({ id: 'rul-k', words: 'lapsed rule', until_at: '2026-12-22' })], budget })
    const row = (await screen.findByText('“lapsed rule”')).closest('li')!
    await userEvent.click(within(row).getByRole('button', { name: 'Keep…' }))
    await userEvent.click(within(row).getByRole('button', { name: 'Keep' }))
    expect(edit).toHaveBeenCalledWith(expect.objectContaining({ id: 'rul-l', expected_changed_at: lapsed.changed_at, until: { at: expect.stringMatching(/^\d{4}-\d{2}-\d{2}$/) } }))
    expect(await screen.findByRole('region', { name: 'Enforced, 1 rules' })).toBeDefined()
  })

  it('Remove takes a lapsed rule off the page', async () => {
    const lapsed = rule({ id: 'rul-l', words: 'lapsed rule', state: 'retired', ended_reason: 'lapsed', lapsed: true })
    const remove = vi.fn(async () => ({ rule: { ...lapsed, reviewed_at: '2026-12-15T10:00:00Z' } }))
    const client = showRules([lapsed], { assistantMemoryRuleRemove: remove })
    const row = (await screen.findByText('“lapsed rule”')).closest('li')!
    vi.mocked(client.assistantMemoryRules).mockResolvedValue({ rules: [{ ...lapsed, reviewed_at: '2026-12-15T10:00:00Z' }], budget })
    await userEvent.click(within(row).getByRole('button', { name: 'Remove' }))
    expect(remove).toHaveBeenCalledWith('rul-l')
    await waitFor(() => expect(screen.queryByText('“lapsed rule”')).toBeNull())
  })

  it('a hold row has no words and lifts only after Lift', async () => {
    const hold = rule({ id: 'rul-h', words: '', held: true, sentence: 'Asks you before closing any session in shop.', said_at: '2026-11-28T10:00:00Z', held_at: '2026-12-12T10:00:00Z', applied_count: 4, reason: '', until_at: undefined })
    const lift = vi.fn(async () => ({ rule: { ...hold, state: 'retired' as const, ended_reason: 'lifted' as const } }))
    const client = showRules([hold], { assistantMemoryRuleLiftHold: lift })
    const row = (await screen.findByText('Restriction kept · Review or lift')).closest('li')!
    expect(within(row).queryByText(/“/)).toBeNull()
    expect(within(row).getByText('Asks you before closing any session in shop.')).toBeDefined()
    expect(within(row).getByText('Since 28 Nov · words forgotten 12 Dec · applied 4 times')).toBeDefined()
    expect(within(row).getByRole('button', { name: 'Review restriction: Asks you before closing any session in shop.' })).toBeDefined()
    await userEvent.click(within(row).getByRole('button', { name: 'Lift restriction: Asks you before closing any session in shop.' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Lift this restriction?' })
    expect(within(dialog).getByText('Your Assistant will no longer ask you before closing any session in shop because of it. Your other rules and the default still apply.')).toBeDefined()
    expect(lift).not.toHaveBeenCalled()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(lift).not.toHaveBeenCalled()
    vi.mocked(client.assistantMemoryRules).mockResolvedValue({ rules: [], budget })
    await userEvent.click(within(row).getByRole('button', { name: /^Lift restriction/ }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Lift' }))
    expect(lift).toHaveBeenCalledWith('rul-h')
    await waitFor(() => expect(screen.queryByText('Restriction kept · Review or lift')).toBeNull())
  })

  it('a list holding a widening row shows no row and no Turn on', async () => {
    showRules([rule({ id: 'rul-w', words: 'just merge the docs', direction: 'widen' }), rule()])
    await screen.findByText('“Never merge into the release branch without me.”')
    expect(screen.queryByText('“just merge the docs”')).toBeNull()
    expect(screen.queryByRole('button', { name: /Turn on/ })).toBeNull()
    expect(screen.getByRole('region', { name: 'Enforced, 1 rules' })).toBeDefined()
  })

  it('the Judged group states that a model applies it and can miss one', async () => {
    showRules([rule({ enforcement: 'judged', sentence: undefined })])
    const group = await screen.findByRole('region', { name: 'Judged, 1 rules' })
    expect(within(group).getByText('A judged rule is applied by your Assistant from your words. It can miss one; when it does, nothing is done that an enforced rule stops.')).toBeDefined()
  })

  it('TestNarrowingWaitShownOnRuleAndSession: a rule with two waiting items reads Waiting on you: 2 · oldest 1 h 20 min with a link to each, a hold the same, a rule with none shows no line', async () => {
    const oldest = new Date(Date.now() - 80 * 60_000).toISOString()
    useStore.setState({ runs: { run_a: run({ id: 'run_a', title: 'Fix checkout' }), run_b: run({ id: 'run_b', title: 'Release notes' }) } as never })
    const waiting = { count: 2, oldest_at: oldest, items: [{ kind: 'card' as const, id: 'card-a', run_id: 'run_a', since: oldest }, { kind: 'card' as const, id: 'card-b', run_id: 'run_b', since: oldest }] }
    showRules([
      rule({ waiting }),
      rule({ id: 'rul-h', words: '', held: true, sentence: 'Asks you before closing any session in shop.', waiting: { count: 1, oldest_at: oldest, items: [{ kind: 'card', id: 'card-c', run_id: 'run_a', since: oldest }] } }),
      rule({ id: 'rul-none', words: 'nothing waits', waiting: { count: 0, oldest_at: oldest, items: [] } }),
    ])
    const row = (await screen.findByText('“Never merge into the release branch without me.”')).closest('li')!
    expect(within(row).getByText('Waiting on you: 2 · oldest 1 h 20 min')).toBeDefined()
    expect(within(row).getByRole('button', { name: 'Card on Fix checkout' })).toBeDefined()
    await userEvent.click(within(row).getByRole('button', { name: 'Card on Release notes' }))
    expect(useStore.getState().assistantCard).toBe('card-b')
    expect(useStore.getState().assistantOpen).toBe(true)
    const hold = screen.getByText('Restriction kept · Review or lift').closest('li')!
    expect(within(hold).getByText('Waiting on you: 1 · oldest 1 h 20 min')).toBeDefined()
    expect(within(hold).getByRole('button', { name: 'Card on Fix checkout' })).toBeDefined()
    const none = screen.getByText('“nothing waits”').closest('li')!
    expect(within(none).queryByText(/Waiting on you/)).toBeNull()
  })

  it('re-reads when a card is answered, so its line leaves at once', async () => {
    const oldest = new Date(Date.now() - 5 * 60_000).toISOString()
    const client = showRules([rule({ waiting: { count: 1, oldest_at: oldest, items: [{ kind: 'card', id: 'card-a', since: oldest }] } })])
    expect(await screen.findByText('Waiting on you: 1 · oldest 5 min')).toBeDefined()
    vi.mocked(client.assistantMemoryRules).mockResolvedValue({ rules: [rule()], budget })
    act(() => useStore.setState({ assistantStatus: { state: 'idle', agents: [], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true } as never }))
    await waitFor(() => expect(screen.queryByText(/Waiting on you/)).toBeNull())
  })

  it('states the Assistant off, memory off and a temporary chat, and keeps every control', async () => {
    useStore.setState({ assistantStatus: { state: 'idle', agents: [], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true, use_assistant: false, preferences_enabled: false, temporary: true } as never })
    showRules([rule()])
    expect(await screen.findByText('The Assistant is off. Your rules are kept and wait. When you turn it on, it lists what resumes before anything passes.')).toBeDefined()
    expect(screen.getByText('Memory is off, but your rules still apply.')).toBeDefined()
    expect(screen.getByText('Your current conversation is temporary. Your rules still apply in it.')).toBeDefined()
    expect(screen.getByRole('switch', { name: /Never merge/ })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Edit' })).toBeDefined()
    expect(screen.getByRole('textbox', { name: 'Add a rule' })).toBeDefined()
  })

  it('with only assistant-rules the page is read-mostly: Off and Lift, no Add, Edit or On', async () => {
    seedRules(['assistant-rules'])
    showRules([
      rule(),
      rule({ id: 'rul-off', words: 'off rule', state: 'off', ended_reason: 'off' }),
      rule({ id: 'rul-h', words: '', held: true, sentence: 'Asks you before closing any session in shop.' }),
    ])
    await screen.findByText('“Never merge into the release branch without me.”')
    expect(screen.queryByRole('textbox', { name: 'Add a rule' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull()
    expect(screen.getByRole('switch', { name: /Never merge/ })).toBeDefined()
    expect(screen.getByRole('button', { name: /^Lift restriction/ })).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: /Off/ }))
    await screen.findByText('“off rule”')
    expect(screen.queryByRole('switch', { name: '“off rule”' })).toBeNull()
  })

  it('an empty list says how to add one and still names what always comes to you', async () => {
    showRules([])
    expect(await screen.findByText('No rules yet')).toBeDefined()
    expect(screen.getByText('Say “ask me before merging anything” to your Assistant, or add one above.')).toBeDefined()
    expect(screen.getByText('Questions with pictures, anything on a teammate’s session, sign-ins and keys, and anything that changes what your Assistant may do.')).toBeDefined()
    expect(screen.getByText(/Approval rules from Always approve on a card are in Settings → Assistant\./)).toBeDefined()
  })

  it('a read error shows the server text and tries again', async () => {
    const list = vi.fn().mockRejectedValueOnce(new Error('database is locked')).mockResolvedValue({ rules: [rule()], budget })
    showRules([], { assistantMemoryRules: list })
    expect(await screen.findByText('Couldn’t read your rules')).toBeDefined()
    expect(screen.getByText(/database is locked/)).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('“Never merge into the release branch without me.”')).toBeDefined()
  })

  it('a link to a missing rule says it may have been forgotten', async () => {
    useStore.setState({ route: { name: 'settings', params: { section: 'rules', entry: 'rul-gone' } } })
    showRules([rule()])
    expect(await screen.findByText('That rule does not exist. It may have been forgotten.')).toBeDefined()
  })

  it('History opens the rule detail with its versions', async () => {
    const read = vi.fn(async () => ({ rule: rule(), chain: [rule({ id: 'rul-0', words: 'Never merge release without me', state: 'superseded', ended_reason: 'edit', created_at: '2026-12-10T10:00:00Z' }), rule()], events: [] }))
    showRules([rule()], { assistantMemoryRule: read })
    await userEvent.click(await screen.findByRole('button', { name: 'History 2' }))
    expect(useStore.getState().route.params.entry).toBe('rul-1')
    const sheet = await screen.findByRole('dialog', { name: 'History' })
    expect(await within(sheet).findByText('Version 2 · 14 Dec · Active')).toBeDefined()
    expect(within(sheet).getByText('Never merge release without me')).toBeDefined()
    expect(read).toHaveBeenCalledWith({ id: 'rul-1' })
  })

  it('History draws the change between two versions as the Memory page does', async () => {
    const patch = 'diff --git a/rules/never-merge.md b/rules/never-merge.md\n--- a/rules/never-merge.md\n+++ b/rules/never-merge.md\n@@ -1 +1 @@\n-Never merge release without me\n+Never merge into the release branch without me.\n'
    const chain = [rule({ id: 'rul-0', words: 'Never merge release without me', state: 'superseded', ended_reason: 'edit', created_at: '2026-12-10T10:00:00Z' }), rule()]
    const read = vi.fn(async (params: { from?: string }) => ({ rule: rule(), chain, events: [], ...(params.from && { patch }) }))
    useStore.setState({ route: { name: 'settings', params: { section: 'rules', entry: 'rul-1' } } })
    showRules([rule()], { assistantMemoryRule: read })
    const sheet = await screen.findByRole('dialog', { name: 'History' })
    expect(await within(sheet).findByRole('heading', { name: 'Version 1 → 2' })).toBeDefined()
    await waitFor(() => expect([...sheet.querySelectorAll('code')].map((c) => c.textContent)).toContain('+Never merge into the release branch without me.'))
    expect(read).toHaveBeenCalledWith({ id: 'rul-1', from: 'rul-0', to: 'rul-1' })
  })

  it('Forget the words forgets the rule’s entry through the Memory page’s Forget dialog', async () => {
    const entry = memoryEntry({ id: 'mem-9', path: 'rules/never-merge.md', kind: 'rule', rule_id: 'rul-1', version: 2 })
    const list = vi.fn(async () => ({ entries: [memoryEntry({ id: 'mem-8', path: 'rules/other.md', kind: 'rule', rule_id: 'rul-7' }), entry] }))
    const forget = vi.fn(async (params: { confirm: boolean }) => (params.confirm ? { forgotten: ['mem-9'] } : { preview: { entries: 2, versions: 2, search_rows: 1, earlier_wordings: 1, keeps_restriction: true } }))
    const read = vi.fn(async () => ({ rule: rule(), chain: [rule()], events: [] }))
    useStore.setState({ route: { name: 'settings', params: { section: 'rules', entry: 'rul-1' } } })
    const client = showRules([rule()], { assistantMemoryRule: read, assistantMemoryList: list, assistantMemoryForget: forget })
    const sheet = await screen.findByRole('dialog', { name: 'History' })
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Forget the words…' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Forget rules/never-merge.md?' })
    expect(within(dialog).getByText('This cannot be undone. Forgotten entries are gone for good.')).toBeDefined()
    await within(dialog).findByText(/The restriction: it shows on Rules as "Restriction kept" until you lift it\./)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Forget for good' }))
    await waitFor(() => expect(forget).toHaveBeenLastCalledWith({ id: 'mem-9', expected_version: 2, confirm: true }))
    expect(list).toHaveBeenCalledWith({ folder: 'rules', page: undefined })
    expect(await screen.findByText('Forgot rules/never-merge.md.')).toBeDefined()
    expect(useStore.getState().route.params.entry).toBeUndefined()
    await waitFor(() => expect(client.assistantMemoryRules).toHaveBeenCalledTimes(2))
  })

  it('a migrated rule offers Keep versions, which cannot be switched back', async () => {
    const settings = vi.fn(async (params: { memory_history?: true } = {}) => ({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true, memory_history: params.memory_history === true }))
    showRules([rule({ from_preference: true, keeps_history: false, enforcement: 'judged', sentence: undefined })], { assistantSettings: settings })
    const toggle = await screen.findByRole('switch', { name: 'Keep versions of rules from before memory' })
    await waitFor(() => expect((toggle as HTMLButtonElement).disabled).toBe(false))
    await userEvent.click(toggle)
    expect(settings).toHaveBeenLastCalledWith({ memory_history: true })
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('true'))
    expect((toggle as HTMLButtonElement).disabled).toBe(true)
  })

  it('on a phone Edit and History stay visible and the switch label is one 44 px target', async () => {
    atViewport(390)
    showRules([rule()])
    const row = (await screen.findByText('“Never merge into the release branch without me.”')).closest('li')!
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeDefined()
    expect(within(row).getByRole('button', { name: 'History 2' })).toBeDefined()
    expect(within(row).queryByRole('button', { name: 'Actions' })).toBeNull()
    const label = within(row).getByText('On').closest('label')!
    expect(label.className).toContain('min-h-11')
    expect(label.className).toContain('min-w-11')
    expect(screen.getByRole('button', { name: 'Add a rule…' })).toBeDefined()
    expect(screen.queryByRole('textbox', { name: 'Add a rule' })).toBeNull()
  })
})
