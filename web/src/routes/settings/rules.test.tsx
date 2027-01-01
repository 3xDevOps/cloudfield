import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError } from '@/lib/api'
import { useStore } from '@/store'
import { run, workspace } from '@/test/fixtures'
import { budget, rule, seedRules, showRules } from '@/test/member-rules'
import { atViewport } from '@/test/viewport'

// Dates of another year show it, so the clock stays in the fixtures' year.
beforeEach(() => {
  vi.setSystemTime('2026-12-16T12:00:00Z')
})
afterEach(() => {
  vi.useRealTimers()
})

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
      rule({ id: 'rul-held', words: '', held: true, sentence: 'I ask you first before I stop, close or archive sessions in shop.', until_at: undefined, said_at: '2026-12-15T09:00:00Z', held_at: '2026-12-12T09:00:00Z' }),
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
    showRules([rule({ id: 'rul-lapsed', until_at: '2026-12-12T00:00:00Z', state: 'retired', ended_reason: 'lapsed', lapsed: true, applied_count: 2 })])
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

  it('a rule scoped to a workspace the member no longer reaches shows its id, no name, and says it is not loaded', async () => {
    showRules([rule({ workspace_name: undefined, unreached: true })])
    const row = (await screen.findByText('“Never merge into the release branch without me.”')).closest('li')!
    expect(within(row).getByText(workspace.id)).toBeDefined()
    expect(within(row).queryByText('shop')).toBeNull()
    expect(within(row).getByText(/Scoped to a workspace you no longer reach; not loaded$/)).toBeDefined()
  })

  it('a row shows the words, caption and enforced sentence', async () => {
    showRules([rule()])
    const row = (await screen.findByText('“Never merge into the release branch without me.”')).closest('li')!
    expect(within(row).getByText('Enforced')).toBeDefined()
    expect(within(row).getByText('shop')).toBeDefined()
    expect(within(row).getByText('You said this on 14 Dec in the Assistant / because CI is flaky on the release branch this week / until 21 Dec / applied 12 times')).toBeDefined()
    expect(within(row).getByText("Enforced as: I ask you first before I merge pull requests in shop on branch release/* (the session's branch or the one it merges into), until Mon 21 Dec.")).toBeDefined()
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeDefined()
    expect(within(row).getByRole('button', { name: 'History 2' })).toBeDefined()
    expect(within(row).getByRole('switch', { name: '“Never merge into the release branch without me.”' }).getAttribute('aria-checked')).toBe('true')
  })

  it('a judged rule says its uses are not counted', async () => {
    showRules([
      rule({ id: 'rul-a', words: 'typed', enforcement: 'judged', sentence: undefined, source: 'settings', reason: 'billing bugs cost real money', reason_by: 'assistant', until_at: undefined }),
      rule({ id: 'rul-b', words: 'uncounted', enforcement: 'judged', sentence: undefined, workspace_id: undefined, reason: '', until_at: undefined }),
    ])
    expect(await screen.findByText('You wrote this on 14 Dec in Settings / because billing bugs cost real money (the Assistant’s summary) / Judged: not counted')).toBeDefined()
    expect(screen.getByText('You said this on 14 Dec in the Assistant / Judged: not counted')).toBeDefined()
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

  it('Edit replaces the quoted words with the editor, labels Why and brings the editor into view', async () => {
    showRules([rule()])
    const scroll = vi.mocked(Element.prototype.scrollIntoView)
    scroll.mockClear()
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    expect(screen.queryByText('“Never merge into the release branch without me.”')).toBeNull()
    const why = screen.getByRole('textbox', { name: 'Why' }) as HTMLInputElement
    expect(why.closest('label')!.textContent).toBe('Why')
    expect(why.placeholder).toBe('')
    expect(scroll).toHaveBeenCalledWith({ block: 'nearest' })
  })

  it('Cancel closes the editor where scrollIntoView answers with a promise', async () => {
    showRules([rule()])
    vi.mocked(Element.prototype.scrollIntoView).mockImplementationOnce(() => Promise.resolve() as unknown as void)
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(await screen.findByText('“Never merge into the release branch without me.”')).toBeDefined()
    expect(screen.queryByRole('textbox', { name: 'Rule words' })).toBeNull()
  })

  it('a server sentence sets its path globs as code on the row', async () => {
    showRules([rule({ sentence: 'I ask you first before I merge pull requests in shop whose changes touch `**/migrations/**`, until Mon 21 Dec.' })])
    const row = (await screen.findByText('“Never merge into the release branch without me.”')).closest('li')!
    expect(within(row).getByText('**/migrations/**').tagName).toBe('CODE')
    expect(row.textContent).toContain('Enforced as: I ask you first before I merge pull requests in shop whose changes touch **/migrations/**, until Mon 21 Dec.')
  })

  it('Edit of a rule that keeps no versions offers no Undo', async () => {
    const kept = rule({ from_preference: true, keeps_history: false })
    const edited = { ...kept, words: 'Never merge into release without me.', changed_at: '2026-12-15T10:00:00Z' }
    const undo = vi.fn()
    showRules([kept], { assistantMemoryRuleEdit: vi.fn(async () => ({ rule: edited })), assistantMemoryRuleUndo: undo })
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Rule words' }), { target: { value: edited.words } })
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await screen.findAllByText('Rule saved')
    const saved = screen.getAllByText('Rule saved').map((t) => t.closest<HTMLElement>('[data-sonner-toast]')!).find((t) => t.dataset.index === '0')!
    expect(within(saved).queryByRole('button', { name: 'Undo' })).toBeNull()
  })

  it('Keep on a lapsed rule sends only its id, version time and new end, and the rule comes back active', async () => {
    const lapsed = rule({ id: 'rul-l', words: 'lapsed rule', until_at: '2026-12-12T00:00:00Z', state: 'retired', ended_reason: 'lapsed', lapsed: true })
    const edit = vi.fn(async () => ({ rule: rule({ id: 'rul-l', words: 'lapsed rule', until_at: '2026-12-23T00:00:00Z' }) }))
    const remove = vi.fn(async () => ({ rule: { ...lapsed, reviewed_at: '2026-12-15T10:00:00Z' } }))
    const client = showRules([lapsed, rule({ id: 'rul-l2', words: 'second lapsed', state: 'retired', ended_reason: 'lapsed', lapsed: true, said_at: '2026-12-01T10:00:00Z' })], { assistantMemoryRuleEdit: edit, assistantMemoryRuleRemove: remove })
    vi.mocked(client.assistantMemoryRules).mockResolvedValue({ rules: [rule({ id: 'rul-l', words: 'lapsed rule', until_at: '2026-12-23T00:00:00Z' })], budget })
    const row = (await screen.findByText('“lapsed rule”')).closest('li')!
    await userEvent.click(within(row).getByRole('button', { name: 'Keep…' }))
    await userEvent.click(within(row).getByRole('button', { name: 'Keep' }))
    expect(edit).toHaveBeenCalledWith({ id: 'rul-l', expected_changed_at: lapsed.changed_at, until: { at: expect.stringMatching(/^\d{4}-\d{2}-\d{2}$/) } })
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
    const hold = rule({ id: 'rul-h', words: '', held: true, sentence: 'I ask you first before I stop, close or archive sessions in shop.', said_at: '2026-11-28T10:00:00Z', held_at: '2026-12-12T10:00:00Z', applied_count: 4, reason: '', until_at: undefined })
    const lift = vi.fn(async () => ({ rule: { ...hold, state: 'retired' as const, ended_reason: 'lifted' as const } }))
    const client = showRules([hold], { assistantMemoryRuleLiftHold: lift })
    const row = (await screen.findByText('Restriction kept')).closest('li')!
    expect(within(row).queryByText(/“/)).toBeNull()
    expect(within(row).getByText('I ask you first before I stop, close or archive sessions in shop.')).toBeDefined()
    expect(within(row).getByText('Since 28 Nov / words forgotten 12 Dec / applied 4 times')).toBeDefined()
    expect(within(row).getByRole('button', { name: 'Review restriction: I ask you first before I stop, close or archive sessions in shop.' })).toBeDefined()
    await userEvent.click(within(row).getByRole('button', { name: 'Lift restriction: I ask you first before I stop, close or archive sessions in shop.' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Lift this restriction?' })
    expect(within(dialog).getByText('Your Assistant will no longer “I ask you first before I stop, close or archive sessions in shop.” because of it. Your other rules and the default still apply.')).toBeDefined()
    expect(lift).not.toHaveBeenCalled()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(lift).not.toHaveBeenCalled()
    vi.mocked(client.assistantMemoryRules).mockResolvedValue({ rules: [], budget })
    await userEvent.click(within(row).getByRole('button', { name: /^Lift restriction/ }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Lift restriction' }))
    expect(lift).toHaveBeenCalledWith('rul-h')
    await waitFor(() => expect(screen.queryByText('Restriction kept')).toBeNull())
  })

  it.each([
    "I ask you first before I act on sessions in shop whose changes touch `**/migrations/**`, until Fri 18 Dec.",
    "I ask you first before I merge pull requests in every workspace on branch release/* (the session's branch or the one it merges into).",
    "I ask you first before I launch or relaunch sessions on Fix checkout and its subsessions that touch billing, until Fix checkout ends.",
  ])('Lift quotes the server sentence unchanged in its confirmation: %s', async (sentence) => {
    showRules([rule({ id: 'rul-h', words: '', held: true, sentence, until_at: undefined })])
    const row = (await screen.findByText('Restriction kept')).closest('li')!
    await userEvent.click(within(row).getByRole('button', { name: `Lift restriction: ${sentence}` }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Lift this restriction?' })
    const plain = sentence.replaceAll('`', '')
    expect(dialog.textContent).toContain(`Your Assistant will no longer “${plain}” because of it. Your other rules and the default still apply.`)
    if (sentence.includes('`')) expect(within(dialog).getByText('**/migrations/**').tagName).toBe('CODE')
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

  it('the Enforced group states that the server checks it every time', async () => {
    showRules([rule()])
    const group = await screen.findByRole('region', { name: 'Enforced, 1 rules' })
    expect(within(group).getByText('Enforced: the server checks it every time.')).toBeDefined()
  })

  it('TestNarrowingWaitShownOnRuleAndSession: a rule with two waiting cards reads Waiting on you: 2 / oldest 1 h 20 min with a link to each, a hold the same, a rule with none shows no line', async () => {
    const oldest = new Date(Date.now() - 80 * 60_000).toISOString()
    const newer = new Date(Date.now() - 10 * 60_000).toISOString()
    useStore.setState({ runs: { run_a: run({ id: 'run_a', title: 'Fix checkout' }), run_b: run({ id: 'run_b', title: 'Release notes' }) } as never })
    const card = (id: string, ruleID: string, runID: string, at: string) => ({ id, method: 'run.merge', summary: `merge ${runID}`, params: { run_id: runID }, created_at: at, expires_at: at, state: 'pending', asked_by: { rule_id: ruleID } })
    useStore.setState({ assistantStatus: { state: 'idle', agents: [], auto_approve: false, suggest_auto_approve: false, share_view: true, confirmations: [card('card-a', 'rul-1', 'run_a', oldest), card('card-b', 'rul-1', 'run_b', newer), card('card-c', 'rul-h', 'run_a', oldest)] } as never })
    showRules([
      rule(),
      rule({ id: 'rul-h', words: '', held: true, sentence: 'I ask you first before I stop, close or archive sessions in shop.', until_at: undefined }),
      rule({ id: 'rul-none', words: 'nothing waits' }),
    ])
    const row = (await screen.findByText('“Never merge into the release branch without me.”')).closest('li')!
    expect(within(row).getByText('Waiting on you: 2 / oldest 1 h 20 min')).toBeDefined()
    expect(within(row).getByRole('button', { name: 'Card on Fix checkout' })).toBeDefined()
    await userEvent.click(within(row).getByRole('button', { name: 'Card on Release notes' }))
    expect(useStore.getState().assistantCard).toBe('card-b')
    expect(useStore.getState().assistantOpen).toBe(true)
    const hold = screen.getByText('Restriction kept').closest('li')!
    expect(within(hold).getByText('Waiting on you: 1 / oldest 1 h 20 min')).toBeDefined()
    expect(within(hold).getByRole('button', { name: 'Card on Fix checkout' })).toBeDefined()
    const none = screen.getByText('“nothing waits”').closest('li')!
    expect(within(none).queryByText(/Waiting on you/)).toBeNull()
  })

  it('drops the line once the card is answered', async () => {
    const at = new Date(Date.now() - 5 * 60_000).toISOString()
    const status = (confirmations: unknown[]) => ({ state: 'idle', agents: [], confirmations, auto_approve: false, suggest_auto_approve: false, share_view: true }) as never
    useStore.setState({ assistantStatus: status([{ id: 'card-a', method: 'run.merge', summary: 'merge', params: {}, created_at: at, expires_at: at, asked_by: { rule_id: 'rul-1' } }]) })
    showRules([rule()])
    expect(await screen.findByText('Waiting on you: 1 / oldest 5 min')).toBeDefined()
    act(() => useStore.setState({ assistantStatus: status([]) }))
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
      rule({ id: 'rul-h', words: '', held: true, sentence: 'I ask you first before I stop, close or archive sessions in shop.', until_at: undefined }),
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
    const approval = screen.getByText(/Approval rules from Always approve on a card are in Settings > Assistant\./)
    expect(approval.textContent).toContain('Settings > Assistant.')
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
    expect(await within(sheet).findByText('Version 2, 14 Dec, active')).toBeDefined()
    expect(within(sheet).getByText('Never merge release without me')).toBeDefined()
    expect(within(sheet).queryByText('Active')).toBeNull()
    expect(read).toHaveBeenCalledWith({ id: 'rul-1' })
  })

  it("a rule's detail names its state only when it is not active", async () => {
    const off = rule({ state: 'off', ended_reason: 'off' })
    useStore.setState({ route: { name: 'settings', params: { section: 'rules', entry: 'rul-1' } } })
    showRules([off], { assistantMemoryRule: vi.fn(async () => ({ rule: off, chain: [off], events: [] })) })
    const sheet = await screen.findByRole('dialog', { name: 'History' })
    expect(await within(sheet).findByText('Off')).toBeDefined()
  })

  it('Forget the words forgets the rule’s own entry by its id and version, with no memory list', async () => {
    const words = rule({ entry_id: 'mem-9', entry_version: 2, entry_path: 'rules/never-merge.md' })
    const list = vi.fn(async () => ({ entries: [] }))
    const forget = vi.fn(async (params: { confirm: boolean }) => (params.confirm ? { forgotten: ['mem-9'] } : { preview: { entries: 2, versions: 2, search_rows: 1, earlier_wordings: 1, keeps_restriction: true } }))
    const read = vi.fn(async () => ({ rule: words, chain: [words], events: [] }))
    useStore.setState({ route: { name: 'settings', params: { section: 'rules', entry: 'rul-1' } } })
    const client = showRules([words], { assistantMemoryRule: read, assistantMemoryList: list, assistantMemoryForget: forget })
    const sheet = await screen.findByRole('dialog', { name: 'History' })
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Forget the words…' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Forget rules/never-merge.md?' })
    expect(within(dialog).getByText('This cannot be undone. Forgotten entries are gone for good.')).toBeDefined()
    await within(dialog).findByText(/The restriction: it shows on Rules as "Restriction kept" until you lift it\./)
    expect(forget).toHaveBeenCalledWith({ id: 'mem-9', expected_version: 2, confirm: false })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Forget for good' }))
    await waitFor(() => expect(forget).toHaveBeenLastCalledWith({ id: 'mem-9', expected_version: 2, confirm: true }))
    expect(list).not.toHaveBeenCalled()
    expect(await screen.findByText('Forgot rules/never-merge.md.')).toBeDefined()
    expect(useStore.getState().route.params.entry).toBeUndefined()
    await waitFor(() => expect(client.assistantMemoryRules).toHaveBeenCalledTimes(2))
  })

  it("a rule's History shows the server's error when the read is refused, and missing only for not found", async () => {
    useStore.setState({ route: { name: 'settings', params: { section: 'rules', entry: 'rul-1' } } })
    showRules([rule()], { assistantMemoryRule: vi.fn(async () => { throw new ApiError(503, 'rules are not available on this server') }) })
    const sheet = await screen.findByRole('dialog', { name: 'History' })
    expect((await within(sheet).findByRole('alert')).textContent).toBe('rules are not available on this server')
    expect(within(sheet).queryByText('That rule does not exist. It may have been forgotten.')).toBeNull()
  })

  it('an enforced rule names each approval rule it asks before', async () => {
    const approval = { id: 'ar-1', method: 'run.launch', wording: 'Launch sessions in shop', summary: 'Launch', created_at: '2026-12-01T10:00:00Z', uses: 3 }
    showRules([rule({ overrides: ['ar-1'] })], { assistantRules: vi.fn(async () => [approval]) })
    expect(await screen.findByText('Asks even where your approval rule "Launch sessions in shop" would pass')).toBeDefined()
  })

  it('an enforced rule names only active approval rules it asks before', async () => {
    const approvals = [
      { id: 'ar-1', method: 'run.inject', wording: 'Always approve messages to your own sessions in shop', summary: 'Message', created_at: '2026-12-01T10:00:00Z', uses: 3 },
      { id: 'ar-2', method: 'run.inject', wording: 'Always approve messages to your own sessions in billing', summary: 'Message', created_at: '2026-12-01T10:00:00Z', uses: 1, inactive: 'workspace ws-2 no longer exists or you lost access to it' },
    ]
    showRules([rule({ overrides: ['ar-1', 'ar-2', 'ar-3'] })], { assistantRules: vi.fn(async () => approvals) })
    expect(await screen.findByText('Asks even where your approval rule "Always approve messages to your own sessions in shop" would pass')).toBeDefined()
    expect(screen.queryByText(/billing/)).toBeNull()
    expect(screen.queryByText(/ar-2|ar-3/)).toBeNull()
  })

  it('Forget the words works on the read-mostly page, where memory lists are refused', async () => {
    seedRules(['assistant-rules'])
    const words = rule({ entry_id: 'mem-9', entry_version: 1, entry_path: 'rules/never-merge.md' })
    const list = vi.fn(async () => { throw new Error("the Assistant's memory is not switched on on this server") })
    const forget = vi.fn(async (params: { confirm: boolean }) => (params.confirm ? { forgotten: ['mem-9'] } : { preview: { entries: 1, versions: 1, search_rows: 1 } }))
    useStore.setState({ route: { name: 'settings', params: { section: 'rules', entry: 'rul-1' } } })
    showRules([words], { assistantMemoryRule: vi.fn(async () => ({ rule: words, chain: [words], events: [] })), assistantMemoryList: list, assistantMemoryForget: forget })
    const sheet = await screen.findByRole('dialog', { name: 'History' })
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Forget the words…' }))
    const dialog = await screen.findByRole('alertdialog')
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Forget for good' }))
    await waitFor(() => expect(forget).toHaveBeenLastCalledWith({ id: 'mem-9', expected_version: 1, confirm: true }))
    expect(list).not.toHaveBeenCalled()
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
