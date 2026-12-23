import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { unsentWork } from '@/components/auto-update'
import { AppShell } from '@/components/shell/app-shell'
import { api } from '@/lib/api'
import type { AttentionItem, RoomPostResult } from '@/lib/types'
import { refreshAttention, useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { hydrate } from '@/store/sync'
import { toast } from 'sonner'
import { alice, bob, fakeApi, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

Element.prototype.scrollIntoView = vi.fn()

const base = { workspace_id: workspace.id, harness: 'claude', since: '2026-08-14T10:02:00Z' }

async function showNeedsYou(items: AttentionItem[]) {
  atViewport(390, { pointer: 'coarse' })
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]) }))
  useStore.setState({
    runs: {},
    route: { name: 'needs-you', params: {} },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
  const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items })
  onTestFinished(() => {
    list.mockRestore()
    useAttention.setState({ items: null })
  })
  render(<AppShell />)
  return within(await screen.findByRole('list', { name: 'Needs you' }))
}

describe('Needs you cards', () => {
  it('leads with the kept local commit even before the session loads, and offers its full reason', async () => {
    const error = `it holds work a commit cannot carry: local branch "export" at ${'1234abcd'.repeat(5)}, which no branch or tag of the workspace holds`
    const cards = await showNeedsYou([{ ...base, kind: 'checkout-kept', run_id: 'run_q', title: 'Export', reason: `Checkout kept for branch export: ${error}` }])
    const summary = cards.getByRole('button', { name: /Checkout kept.*1234abcd/ })
    expect(summary.textContent).not.toContain('a commit cannot carry')
    fireEvent.click(summary)
    expect(cards.getByText(error).tagName).toBe('PRE')
  })

  describe('checkouts kept for the subsessions of an ended session', () => {
    const refusal = (branch: string, error: string) => ({ branch, error, outcome: 'checkout-kept', head: '', size: 0, whole: true, bound: 0, note: '', kept: true }) as const
    const ended = { status: 'completed', state: '', finished_at: '2026-08-14T10:20:00Z', sandbox: { state: 'none' } } as const
    const lead: AttentionItem = {
      ...base, kind: 'checkout-kept', run_id: 'run_lead', title: 'Ship the parser', reason: 'Checkouts kept for 2 subsessions',
      kept: [
        { run_id: 'run_a', title: 'Fix the lexer', branch: 'cloudfield/lexer', repository: 'parser', reason: 'gitengine: keep the checkout of session run_a: a stash holds work' },
        { run_id: 'run_b', title: 'Write the docs', branch: 'cloudfield/docs', reason: 'an untracked file holds work' },
        { run_id: 'run_a', title: 'Fix the lexer', branch: 'cloudfield/lexer', repository: 'parser-tools', reason: 'a rebase is under way' },
      ],
    }
    const load = (own?: ReturnType<typeof refusal>) => act(() => {
      useStore.setState((s) => ({ info: { ...s.info!, features: ['sandbox', 'discard'] } }))
      const { upsertRun } = useStore.getState()
      upsertRun(run({ ...ended, id: 'run_lead', task: 'Ship the parser', publish_refusals: own && [own] }))
      upsertRun(run({ ...ended, id: 'run_a', task: 'Fix the lexer', parent_run_id: 'run_lead', publish_refusals: [refusal('cloudfield/lexer', 'a stash holds work')] }))
      upsertRun(run({ ...ended, id: 'run_b', task: 'Write the docs', parent_run_id: 'run_lead', publish_refusals: [refusal('cloudfield/docs', 'an untracked file holds work')] }))
    })
    const buttons = (scope: HTMLElement) => within(scope).queryAllByRole('button').map((button) => button.textContent)

    it('lists each subsession once under its parent, with its branches and reasons, and counts them', async () => {
      const cards = await showNeedsYou([lead])
      load()
      expect(cards.getAllByRole('group')).toHaveLength(1)
      const [lexer, docs, ...rest] = within(cards.getByRole('region', { name: /^Subsessions\s*2$/ })).getAllByRole('listitem')
      expect(rest).toEqual([])
      expect(within(lexer!).getAllByText('cloudfield/lexer').map((branch) => branch.parentElement!.textContent)).toEqual(['cloudfield/lexer in parser', 'cloudfield/lexer in parser-tools'])
      for (const fold of within(lexer!).getAllByRole('button', { name: 'Check local work' })) fireEvent.click(fold)
      for (const text of ['gitengine: keep the checkout of session run_a: a stash holds work', 'a rebase is under way']) expect(within(lexer!).getByText(text)).toBeDefined()
      expect(within(docs!).getByText('cloudfield/docs').parentElement!.textContent).toBe('cloudfield/docs')
      fireEvent.click(within(docs!).getByRole('button', { name: 'Write the docs' }))
      expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run_b' } })
    })

    it('resumes and discards the subsession whose row it is, and only opens the parent from the foot', async () => {
      const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
      const get = vi.spyOn(api, 'runGet').mockReturnValue(new Promise(() => {}))
      onTestFinished(() => {
        resume.mockRestore()
        get.mockRestore()
        useStore.getState().closePaletteDialog()
      })
      const cards = await showNeedsYou([lead])
      load()
      const docs = cards.getByRole('listitem', { name: 'Write the docs' })
      expect(buttons(docs)).toEqual(['Write the docs', 'Check local work', 'Resume', 'Discard…'])
      expect(buttons(cards.getByLabelText('Ship the parser')).slice(-2)).toEqual(['Open', expect.stringMatching(/^Later/)])
      fireEvent.click(within(docs).getByRole('button', { name: 'Discard… Write the docs' }))
      expect(useStore.getState()).toMatchObject({ paletteDialog: 'discard', paletteRunID: 'run_b' })
      act(() => useStore.getState().closePaletteDialog())
      fireEvent.click(within(docs).getByRole('button', { name: 'Resume Write the docs' }))
      const { alone, choose } = useStore.getState().resumeChoice!
      await act(async () => {
        useStore.getState().setResumeChoice(null)
        choose(alone)
      })
      await waitFor(() => expect(resume).toHaveBeenCalledWith('run_b', { detach: true }))
    })

    it("puts the parent's own kept checkout first, with its own Resume and Discard", async () => {
      const cards = await showNeedsYou([lead])
      load(refusal('cloudfield/parser', 'a merge is under way'))
      const card = cards.getByLabelText('Ship the parser')
      const [own, subsessions] = within(card).getAllByRole('region')
      expect(within(own!).getByRole('heading').textContent).toBe('This session')
      expect(within(own!).getByText('cloudfield/parser')).toBeDefined()
      expect(within(own!).getByRole('button', { name: 'Check local work' })).toBeDefined()
      for (const name of ['Resume Ship the parser', 'Discard… Ship the parser']) expect(within(own!).getByRole('button', { name })).toBeDefined()
      expect(buttons(own!)).toEqual(['Check local work', 'Resume', 'Discard…'])
      expect(within(subsessions!).getAllByRole('listitem')).toHaveLength(2)
      expect(buttons(card).slice(-2)).toEqual(['Open', expect.stringMatching(/^Later/)])
    })

    it('leads each repository with a short summary and folds the whole reason under it', async () => {
      const reason = `it holds work a commit cannot carry: local branch "docs" at ${'1234abcd'.repeat(5)}, which no branch or tag of the workspace holds`
      const cards = await showNeedsYou([{ ...lead, kept: [{ ...lead.kept![1]!, reason }, lead.kept![2]!] }])
      const docs = within(cards.getByRole('listitem', { name: 'Write the docs' }))
      expect(docs.queryByText(reason)).toBeNull()
      const fold = docs.getByRole('button', { name: 'Local commit 1234abcd' })
      expect(fold.getAttribute('aria-expanded')).toBe('false')
      fireEvent.click(fold)
      expect(docs.getByText(reason).tagName).toBe('PRE')
      expect(docs.getByRole('button', { name: 'Copy error' })).toBeDefined()
      expect(within(cards.getByRole('listitem', { name: 'Fix the lexer' })).getByRole('button', { name: 'Check local work' })).toBeDefined()
    })

    it('shows five subsessions, counts them all, and opens the rest on request', async () => {
      const kept = Array.from({ length: 7 }, (_, i) => ({ run_id: `run_${i}`, title: `Part ${i}`, branch: `cloudfield/part-${i}`, reason: 'a stash holds work' }))
      const cards = await showNeedsYou([{ ...lead, kept }])
      const section = within(cards.getByRole('region', { name: /^Subsessions\s*7$/ }))
      expect(section.getAllByRole('listitem')).toHaveLength(5)
      fireEvent.click(section.getByRole('button', { name: 'Show 2 more' }))
      expect(section.getAllByRole('listitem')).toHaveLength(7)
      fireEvent.click(section.getByRole('button', { name: 'Show less' }))
      expect(section.getAllByRole('listitem')).toHaveLength(5)
    })

    it('gives the row title its own 44px of height on a touch screen, so its tap area stays off the summary below', async () => {
      const cards = await showNeedsYou([lead])
      expect([...cards.getByRole('button', { name: 'Write the docs' }).classList]).toContain('coarse:min-h-11')
    })

    // jsdom has no layout: these are the classes that keep the title inside its row.
    it('wraps a long unbroken subsession title inside its row, cut with an ellipsis', async () => {
      const title = 'x'.repeat(73)
      const cards = await showNeedsYou([{ ...lead, kept: [{ ...lead.kept![1]!, title }] }])
      const button = within(cards.getByRole('listitem', { name: title })).getByRole('button', { name: title })
      expect([...button.classList]).toContain('max-w-full')
      expect([...button.firstElementChild!.classList]).toEqual(expect.arrayContaining(['line-clamp-2', 'wrap-anywhere']))
    })

    it('says what Resume and Discard do to a session, before the sessions load and after', async () => {
      const cards = await showNeedsYou([lead])
      const says = 'Resume opens that session in a new sandbox. Discard deletes all its kept checkouts and any work saved only there.'
      expect(cards.getByText(says)).toBeDefined()
      load()
      expect(cards.getByText(says)).toBeDefined()
    })

    it('lists every subsession of a deleted parent, the one the item names included, and names no parent', async () => {
      const cards = await showNeedsYou([{ ...lead, run_id: 'run_a', title: 'Fix the lexer' }])
      load()
      act(() => useStore.setState((s) => ({ runs: { run_a: s.runs.run_a!, run_b: s.runs.run_b! } })))
      const card = cards.getByRole('group')
      expect(within(card).getAllByRole('region')).toHaveLength(1)
      expect(within(card).getAllByRole('listitem')).toHaveLength(2)
      expect(within(card).queryByText('Subsession of')).toBeNull()
      expect(buttons(card).slice(-2)).toEqual(['Open', expect.stringMatching(/^Later/)])
    })

    it("says what is kept in the server's words until the parent loads", async () => {
      const cards = await showNeedsYou([lead])
      expect(cards.getByText('Checkouts kept for 2 subsessions')).toBeDefined()
      expect(buttons(cards.getByRole('listitem', { name: 'Write the docs' }))).toEqual(['Write the docs', 'Check local work'])
      load()
      expect(cards.queryByText('Checkouts kept for 2 subsessions')).toBeNull()
    })
  })

  it('opens a session title on its last chosen tab', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'disconnected', run_id: 'run_q', title: 'lost connection', reason: 'Agent disconnected',
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'lost connection', state: 'disconnected' }))
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(cards.getByRole('button', { name: 'lost connection' }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_q', view: 'changes' })
  })

  it('opens a disconnected session on Terminal before its run loads', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'disconnected', run_id: 'run_q', title: 'lost connection', reason: 'Agent disconnected',
    }])
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(cards.getByRole('button', { name: 'Open' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_q', view: 'terminal' } })
  })

  it('opens a conversation the agent did not restore on Chat, where Retry and Start a new conversation are', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'conversation', run_id: 'run_q', title: 'lost conversation', reason: 'Conversation not restored: open the agent conversation: restore conversation sess-1: Session not found',
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'lost conversation', mode: 'acp', acp: true, status: 'needs-attention', state: 'disconnected', conversation_error: 'open the agent conversation: restore conversation sess-1: Session not found' }))
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(await cards.findByRole('button', { name: 'Open chat' }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_q', view: 'session' })
  })

  it("resumes a Standard session whose agent is not running from its row, on Terminal, and holds Resume while it runs", async () => {
    const resume = vi.spyOn(api, 'runResume').mockReturnValue(new Promise(() => {}))
    onTestFinished(() => resume.mockRestore())
    const exited = 'the agent exited with code 0'
    const item: AttentionItem = { ...base, kind: 'conversation', run_id: 'run_q', title: 'stopped agent', reason: `Agent not running: ${exited}` }
    const cards = await showNeedsYou([item])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'stopped agent', mode: 'tui', status: 'needs-attention', state: 'waiting', reason: `agent not running: ${exited}`, conversation_error: exited, conversation_resumable: true }))
    fireEvent.click(await cards.findByRole('button', { name: 'Resume' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_q', view: 'terminal' } })
    expect(resume).toHaveBeenCalledWith('run_q')
    act(() => useStore.getState().navigate('needs-you', {}))
    const again = within(await screen.findByRole('list', { name: 'Needs you' }))
    await waitFor(() => expect(again.getByRole('button', { name: 'Resume' }).hasAttribute('disabled')).toBe(true))
    // The agent runs, which ends the start.
    act(() => useStore.getState().patchRun('run_q', { conversation_error: undefined, conversation_resumable: undefined }))
  })

  it('opens a Standard session whose agent is not running where Cloudfield cannot bring its conversation back', async () => {
    const exited = 'the agent exited with code 0; no conversation was recorded'
    const cards = await showNeedsYou([{ ...base, kind: 'conversation', run_id: 'run_q', title: 'stopped agent', reason: `Agent not running: ${exited}` }])
    act(() => useStore.getState().upsertRun(run({ id: 'run_q', task: 'stopped agent', mode: 'tui', status: 'needs-attention', state: 'waiting', reason: `agent not running: ${exited}`, conversation_error: exited })))
    fireEvent.click(await cards.findByRole('button', { name: 'Open' }))
    expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run_q' } })
    expect(cards.queryByRole('button', { name: 'Resume' })).toBeNull()
  })

  it("names an attached subsession's lead on its request, and not a detached one's", async () => {
    const cards = await showNeedsYou([
      { ...base, kind: 'blocked', run_id: 'run_sub', title: 'fix the parser', reason: 'Blocked: no access' },
      { ...base, kind: 'blocked', run_id: 'run_det', title: 'handed off', reason: 'Blocked: no access' },
    ])
    useStore.getState().upsertRun(run({ id: 'run_lead', task: 'ship parser' }))
    useStore.getState().upsertRun(run({ id: 'run_sub', task: 'fix the parser', state: 'needs-you', parent_run_id: 'run_lead' }))
    useStore.getState().upsertRun(run({ id: 'run_det', task: 'handed off', state: 'needs-you', parent_run_id: 'run_lead', detached: true }))
    const card = cards.getByLabelText('fix the parser')
    const sub = within(card)
    const line = await sub.findByText(/Subsession of/)
    const description = sub.getByText('Blocked: no access').parentElement!
    expect(description.contains(line)).toBe(false)
    expect(card.getAttribute('aria-describedby')?.split(' ')).toContain(line.closest('[id]')!.id)
    expect(within(cards.getByLabelText('handed off')).queryByText(/Subsession of/)).toBeNull()
    fireEvent.click(sub.getByRole('button', { name: 'ship parser' }))
    expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run_lead' } })
  })

  it("names the lead on an ended subsession's question once the page reads the session a load left out", async () => {
    const read = vi.spyOn(api, 'runList').mockImplementation(async (params) => ({
      runs: params?.ids?.includes('run_sub') ? [run({ id: 'run_sub', task: 'fix the parser', state: 'finished', status: 'completed', parent_run_id: 'run_lead' }), run({ id: 'run_lead', task: 'ship parser' })] : [],
    }))
    onTestFinished(() => read.mockRestore())
    const question = { id: 'q-ended', text: 'Which parser?', source: 'ask' as const, state: 'open' as const, urgency: 'soon' as const, ended: true, to_parent: true }
    const cards = await showNeedsYou([{ ...base, kind: 'ask', run_id: 'run_sub', title: 'fix the parser', reason: 'Asked you before it ended', question }])
    act(() => useStore.setState({ runsPaged: true }))
    expect(await cards.findByRole('button', { name: 'ship parser' })).toBeDefined()
    expect(read).toHaveBeenCalledWith({ ids: ['run_sub'], ancestors: true })
    expect(cards.getAllByText(/Subsession of/)).toHaveLength(1)
  })

  it("names an attached subsession's lead on its decisions, and not a detached one's", async () => {
    const decision = (id: string) => ({ id, text: 'Which chart?', source: 'ask' as const, state: 'open' as const, urgency: 'soon' as const, group: { id: 'charts' }, options: [{ id: 'a', label: 'Bars' }, { id: 'b', label: 'Lines' }] })
    await showNeedsYou([
      { ...base, kind: 'ask', run_id: 'run_sub', title: 'fix the parser', reason: 'Asks you', question: decision('q-sub') },
      { ...base, kind: 'ask', run_id: 'run_det', title: 'handed off', reason: 'Asks you', question: decision('q-det') },
    ])
    act(() => {
      useStore.getState().upsertRun(run({ id: 'run_lead', task: 'ship parser' }))
      useStore.getState().upsertRun(run({ id: 'run_sub', task: 'fix the parser', state: 'needs-you', parent_run_id: 'run_lead' }))
      useStore.getState().upsertRun(run({ id: 'run_det', task: 'handed off', state: 'needs-you', parent_run_id: 'run_lead', detached: true }))
    })
    const sub = within(screen.getByLabelText('Decisions for fix the parser'))
    expect(sub.getAllByText(/Subsession of/)).toHaveLength(1)
    expect(sub.getByRole('button', { name: 'ship parser' })).toBeDefined()
    expect(within(screen.getByLabelText('Decisions for handed off')).queryByText(/Subsession of/)).toBeNull()
  })

  it('lists a session the server ended with its reason and Open, after the failures', async () => {
    const reason = 'Ended by a server restart with unmerged work on cloudfield/run-e · open it to continue from the branch'
    const cards = await showNeedsYou([
      { ...base, kind: 'ended', run_id: 'run_e', title: 'ended by a restart', reason },
      { ...base, kind: 'failed', run_id: 'run_f', title: 'failed', reason: 'Agent reported failure' },
    ])
    expect(cards.getAllByRole('listitem').map((item) => item.getAttribute('aria-label') ?? item.firstElementChild?.getAttribute('aria-label'))).toEqual(['failed', 'ended by a restart'])
    const card = within(cards.getByLabelText('ended by a restart'))
    expect(card.getByText(reason)).toBeDefined()
    fireEvent.click(card.getByRole('button', { name: 'Open' }))
    expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run_e' } })
  })

  it('puts Resume in place of Open on an ended session, and on a finished row, where the server reopens them', async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    onTestFinished(() => resume.mockRestore())
    const cards = await showNeedsYou([
      { ...base, kind: 'ended', run_id: 'run_e', title: 'ended by a restart', reason: 'Ended by a server restart before it finished · open it to see where it stopped' },
      { ...base, kind: 'ready', run_id: 'run_r', title: 'reported success', reason: 'Agent reported success' },
    ])
    act(() => {
      useStore.setState((s) => ({ info: { ...s.info!, features: ['sandbox'] } }))
      useStore.getState().upsertRun(run({ id: 'run_e', task: 'ended by a restart', status: 'interrupted', finished_at: '2026-08-14T10:20:00Z', sandbox: { state: 'none' } }))
      useStore.getState().upsertRun(run({ id: 'run_r', task: 'reported success', status: 'completed', finished_at: '2026-08-14T10:20:00Z', sandbox: { state: 'none' } }))
    })
    const card = within(cards.getByLabelText('ended by a restart'))

    fireEvent.click(await card.findByRole('button', { name: 'Resume' }))
    expect(card.queryByRole('button', { name: 'Open' })).toBeNull()
    expect(resume).toHaveBeenCalledWith('run_e')
    fireEvent.click(within(screen.getByRole('region', { name: /^Finished: review/ })).getByRole('button', { name: 'Resume' }))
    expect(resume).toHaveBeenCalledWith('run_r')
  })

  it('shows the reason an older server parked a session at its disk limit with as written, and Resume in place of Open', async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    onTestFinished(() => resume.mockRestore())
    const reason = 'disk limit: 33.1 GB of 32.0 GB'
    const cards = await showNeedsYou([{ ...base, kind: 'needs-input', run_id: 'run_d', title: 'filled its disk', reason }])
    act(() => {
      useStore.setState((s) => ({ info: { ...s.info!, features: ['sandbox'] } }))
      useStore.getState().upsertRun(run({ id: 'run_d', task: 'filled its disk', status: 'needs-attention', state: 'needs-you', reason, sandbox: { state: 'none', released_at: '2026-08-14T10:30:00Z' } }))
    })
    const card = within(cards.getByLabelText('filled its disk'))

    expect(card.getByText(reason)).toBeTruthy()
    fireEvent.click(await card.findByRole('button', { name: 'Resume' }))
    expect(resume).toHaveBeenCalledWith('run_d')
    expect(card.queryByRole('button', { name: 'Open' })).toBeNull()
  })

  it('offers Open, not Resume, on a session with no sandbox whose model provider keeps refusing', async () => {
    const reason = 'The model provider refused 3 turns in a row'
    const cards = await showNeedsYou([{ ...base, kind: 'needs-input', run_id: 'run_r', title: 'keeps being refused', reason }])
    act(() => {
      useStore.setState((s) => ({ info: { ...s.info!, features: ['sandbox'] } }))
      useStore.getState().upsertRun(run({ id: 'run_r', task: 'keeps being refused', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', reason, sandbox: { state: 'none' } }))
    })
    const card = within(cards.getByLabelText('keeps being refused'))
    expect(await card.findByRole('button', { name: 'Open' })).toBeTruthy()
    expect(card.queryByRole('button', { name: 'Resume' })).toBeNull()
  })

  it('opens a Standard request on Terminal and keeps the chosen tab', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'question', run_id: 'run_q', title: 'pick a port', reason: 'Question: answer in the terminal',
      request: { id: 'req_q', kind: 'question', title: 'Which port?' },
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'pick a port' }))
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(await cards.findByRole('button', { name: 'Open terminal' }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_q', view: 'terminal' })
    expect(useStore.getState().runViewMemory.run_q).toBe('changes')
  })

  it('offers what a stalled item\'s rule answers, and says to reply only beside Reply', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'needs-input', run_id: 'run_q', title: 'wait for CI', stalled: 'message-behind-turn',
      reason: 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it. · reply to continue',
    }, {
      ...base, kind: 'needs-input', run_id: 'run_r', title: 'read the report', stalled: 'owed-wake',
      reason: 'Stalled: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn · reply to continue',
    }, {
      ...base, kind: 'needs-input', run_id: 'run_s', title: 'merge the fix', stalled: 'ready-not-queued',
      reason: 'Stalled: a pull request this session waits on can merge and is not queued: merge or queue it',
    }])
    // The store still holds an older status for the first; the others are not loaded.
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'wait for CI', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'owed-wake', reason: 'wait broken: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn' }))
    const behind = within(cards.getByLabelText('wait for CI'))
    await waitFor(() => expect(behind.getByRole('button', { name: 'Open' })).toBeDefined())
    expect(behind.queryByRole('textbox')).toBeNull()
    expect(behind.getByText('Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.')).toBeDefined()
    expect(within(cards.getByLabelText('read the report')).getByRole('textbox', { name: 'Reply to read the report' })).toBeDefined()
    // The item does not say whether its session takes input.
    expect(within(cards.getByLabelText('merge the fix')).getByRole('button', { name: 'Open' })).toBeDefined()
  })

  it('interrupts the turn a message waits behind from its row, saying first that it stops the subagents the turn started', async () => {
    const interrupt = vi.spyOn(api, 'runInterrupt').mockResolvedValue({})
    onTestFinished(() => interrupt.mockRestore())
    const reason = 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.'
    const cards = await showNeedsYou([
      { ...base, kind: 'needs-input', run_id: 'run_q', title: 'wait for CI', stalled: 'message-behind-turn', reason },
      { ...base, kind: 'needs-input', run_id: 'run_h', title: 'held by Bob', stalled: 'message-behind-turn', reason },
    ])
    const behind = 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.'
    act(() => {
      useStore.getState().upsertRun(run({ id: 'run_q', task: 'wait for CI', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'message-behind-turn', reason: behind }))
      useStore.getState().upsertRun(run({ id: 'run_h', task: 'held by Bob', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'message-behind-turn', reason: behind, controller_member_id: bob.id }))
    })
    const card = within(cards.getByLabelText('wait for CI'))
    fireEvent.click(await card.findByRole('button', { name: 'Interrupt', description: 'Interrupting the turn also stops the subagents it started.' }))
    expect(interrupt).toHaveBeenCalledWith('run_q')
    await waitFor(() => expect(card.getByRole('button', { name: 'Interrupt' })).toHaveProperty('disabled', true))

    const held = within(cards.getByLabelText('held by Bob'))
    expect(held.getByRole('button', { name: 'Interrupt', description: /Bob controls this session, so its turn is theirs to interrupt\.$/ })).toHaveProperty('disabled', true)

    act(() => useStore.setState((s) => ({ workspaces: { ...s.workspaces, [workspace.id]: { ...s.workspaces[workspace.id], role: 'viewer' } } })))
    await waitFor(() => expect(card.queryByRole('button', { name: 'Interrupt' })).toBeNull())
    expect(card.getByRole('button', { name: 'Open' })).toBeDefined()
  })

  it('offers Interrupt only while the loaded session itself still shows the stall', async () => {
    const reason = 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.'
    const cards = await showNeedsYou([{ ...base, kind: 'needs-input', run_id: 'run_q', title: 'wait for CI', stalled: 'message-behind-turn', reason }])
    act(() => useStore.getState().upsertRun(run({ id: 'run_q', task: 'wait for CI', mode: 'acp', acp: true, status: 'running', state: 'working' })))
    const card = within(cards.getByLabelText('wait for CI'))
    await waitFor(() => expect(card.getByRole('button', { name: 'Open' })).toBeDefined())
    expect(card.queryByRole('button', { name: 'Interrupt' })).toBeNull()
    expect(card.queryByText('Interrupting the turn also stops the subagents it started.')).toBeNull()
  })

  it('keeps a git command in a reason on one line', async () => {
    const reason = 'Agent asks: may I split the pack with git repack -a -d --max-pack-size=64m, or wait?'
    const cards = await showNeedsYou([{ ...base, kind: 'needs-input', run_id: 'run_r', title: 'repack the vendor tree', reason }])
    const card = within(cards.getByLabelText('repack the vendor tree'))
    expect(card.getByText('git repack -a -d --max-pack-size=64m').className).toContain('whitespace-nowrap')
  })

  it("shows a refused checkout's way out with its command whole", async () => {
    const reason = 'Diff not current: split it in the session with git repack -a -d --max-pack-size=64m, or close the session and Discard its checkout'
    const cards = await showNeedsYou([{ ...base, kind: 'checkout-refused', run_id: 'run_r', title: 'repack the vendor tree', reason }])
    const card = within(cards.getByLabelText('repack the vendor tree'))
    expect(card.getByText('git repack -a -d --max-pack-size=64m').className).toContain('whitespace-nowrap')
  })

  it('shows an interrupt that failed in the server\'s words', async () => {
    const interrupt = vi.spyOn(api, 'runInterrupt').mockRejectedValue(new Error('run.interrupt: the turn is theirs to interrupt'))
    onTestFinished(() => interrupt.mockRestore())
    const reason = 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.'
    const cards = await showNeedsYou([{ ...base, kind: 'needs-input', run_id: 'run_q', title: 'wait for CI', stalled: 'message-behind-turn', reason }])
    act(() => useStore.getState().upsertRun(run({ id: 'run_q', task: 'wait for CI', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'message-behind-turn', reason: 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.' })))
    const card = within(cards.getByLabelText('wait for CI'))
    fireEvent.click(await card.findByRole('button', { name: 'Interrupt' }))
    expect((await card.findByRole('alert')).textContent).toBe('Interrupt failed: run.interrupt: the turn is theirs to interrupt')
    expect(card.getByRole('button', { name: 'Interrupt' })).toHaveProperty('disabled', false)
  })

  it('offers no reply on an older stalled item once its session is held where a message does not help, and says none', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'needs-input', run_id: 'run_q', title: 'read the report', stalled: 'owed-wake',
      reason: 'Stalled: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn · reply to continue',
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'read the report', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'message-behind-turn', reason: 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.' }))
    const card = within(cards.getByLabelText('read the report'))
    await waitFor(() => expect(card.getByRole('button', { name: 'Open' })).toBeDefined())
    expect(card.queryByRole('textbox')).toBeNull()
    expect(card.getByText('Stalled: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn')).toBeDefined()
  })

  it('lets an item that names no stall choose its own action over a stall its session last had', async () => {
    const cards = await showNeedsYou([{ ...base, kind: 'needs-input', run_id: 'run_q', title: 'wait for CI', reason: 'Turn interrupted · reply to continue' }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'wait for CI', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'message-behind-turn', reason: 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.' }))
    await waitFor(() => expect(within(cards.getByLabelText('wait for CI')).getByRole('textbox', { name: 'Reply to wait for CI' })).toBeDefined())
  })

  it('keeps a typed reply in sight, unsent, when its row turns to a stall a message does not answer', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'needs-input', run_id: 'run_q', title: 'read the report', stalled: 'owed-wake',
      reason: 'Stalled: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn · reply to continue',
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'read the report', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'owed-wake', status_seq: 2, reason: 'wait broken: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn' }))
    const card = within(cards.getByLabelText('read the report'))
    fireEvent.change(await card.findByRole('textbox'), { target: { value: 'carry on' } })
    act(() => useStore.getState().applyRunStatus('run_q', { to: 'needs-attention', state: 'needs-you', cause: 'stall', stalled: 'message-behind-turn', reason: 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.', status_seq: 3 }, '2026-11-29T03:45:00Z'))
    expect(card.getByRole('textbox')).toHaveProperty('value', 'carry on')
    expect(card.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', true)
    expect(card.getByText('A message no longer answers what this session needs. Open it instead.')).toBeDefined()

    const behind = 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.'
    act(() => useAttention.setState({ items: [{ ...base, kind: 'needs-input', run_id: 'run_q', title: 'read the report', stalled: 'message-behind-turn', reason: behind }] }))
    expect(await card.findByRole('button', { name: 'Interrupt', description: 'Interrupting the turn also stops the subagents it started.' })).toBeDefined()
    expect(card.getByRole('textbox')).toHaveProperty('value', 'carry on')
  })

  it('reviews a permission in Chat and keeps the chosen tab', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'permission', run_id: 'run_q', title: 'edit a file', reason: 'Permission requested',
      request: {
        id: 'req_q', kind: 'permission', title: 'Edit main.go',
        options: [{ id: 'allow', label: 'Allow', kind: 'allow_once' }, { id: 'deny', label: 'Deny', kind: 'reject_once' }],
      },
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'edit a file', mode: 'acp', acp: true }))
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(cards.getByRole('button', { name: 'Review' }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_q', view: 'session' })
    expect(useStore.getState().runViewMemory.run_q).toBe('changes')
  })

  it('replies to a room question with run.room.post, correlated to the question', async () => {
    const posted: RoomPostResult = { message: roomMessage({ kind: 'reply', body: 'Use port 8080', state: 'sent' }) }
    const post = vi.spyOn(api, 'runRoomPost').mockResolvedValue(posted)
    onTestFinished(() => post.mockRestore())
    const cards = await showNeedsYou([{
      ...base, kind: 'room-question', run_id: 'run_q', title: 'pick a port', reason: 'Bob asked you: Which port?',
      message: { id: 'msg_q', body: 'Which port?', from: 'mem_bob' },
    }])

    const field = cards.getByRole('textbox', { name: 'Reply to pick a port' })
    fireEvent.change(field, { target: { value: 'Use port 8080' } })
    fireEvent.keyDown(field, { key: 'Enter', ctrlKey: true })

    await waitFor(() => expect(post).toHaveBeenCalledOnce())
    expect(post.mock.calls[0]![0]).toMatchObject({ run_id: 'run_q', kind: 'reply', body: 'Use port 8080', correlation_id: 'msg_q' })
    // The question's text is the reason already, so it is not repeated below it.
    expect(cards.getAllByText(/Which port\?/)).toHaveLength(1)
  })

  it('keeps a typed reply when its card is put off with Later', async () => {
    const post = vi.spyOn(api, 'runRoomPost').mockResolvedValue({ message: roomMessage({ kind: 'reply', body: 'Use port 8080', state: 'sent' }) })
    onTestFinished(() => post.mockRestore())
    const cards = await showNeedsYou([{
      ...base, kind: 'room-question', run_id: 'run_q', title: 'pick a port', reason: 'Bob asked you: Which port?',
      message: { id: 'msg_q', body: 'Which port?', from: 'mem_bob' },
    }])
    expect(unsentWork()).toBe(false)
    fireEvent.input(cards.getByRole('textbox', { name: 'Reply to pick a port' }), { target: { value: 'Use port 8080' } })
    expect(unsentWork(), 'an automatic restart waits for the reply').toBe(true)
    fireEvent.click(cards.getByRole('button', { name: /^Later/ }))
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(post).not.toHaveBeenCalled()
    expect(cards.getByRole('textbox', { name: 'Reply to pick a port' })).toHaveProperty('value', 'Use port 8080')
  })

  it('answers an Enhanced question form, sending values only with Accept', async () => {
    const respond = vi.spyOn(api, 'runInputRespond').mockResolvedValue({ status: 'answered' })
    onTestFinished(() => respond.mockRestore())
    const cards = await showNeedsYou([{
      ...base, kind: 'question', run_id: 'run_f', title: 'set up the database', reason: 'Question from the agent',
      request: {
        id: 'req_f', kind: 'question', title: 'Which database?',
        options: [{ id: 'accept', label: 'Accept' }, { id: 'decline', label: 'Decline' }],
        schema: { type: 'object', properties: { db: { type: 'string' } }, required: ['db'] },
      },
    }])

    const accept = cards.getByRole('button', { name: 'Accept' })
    expect(accept).toHaveProperty('disabled', true)
    fireEvent.change(cards.getByRole('textbox', { name: /db/ }), { target: { value: 'postgres' } })
    fireEvent.click(accept)

    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_f', 'req_f', 'accept', { db: 'postgres' }))
    // A second tap could only be refused, so the answered card offers none.
    expect(await cards.findByText('Answered')).toBeDefined()
    expect(cards.queryByRole('button', { name: 'Decline' })).toBeNull()
  })
})

describe('a retiring edge address', () => {
  const edge = {
    edge_url: 'https://edge-old.example.test', server_id: 'wqc4lsjvzdzrwq3k5dabdtajwj',
    owner: null, connected: true, claimed: true,
  }
  const replacement = 'https://edge-new.example.test'

  type Notice = { state: 'retiring' | 'retired'; replacement: string; date?: string; restart_pending?: boolean; moved_to?: string }
  /** `later`, when given, is what the read on entering Needs you answers; a rejected promise is a failed read. */
  async function show(role: 'super_admin' | 'collaborator', notice?: Notice, later?: () => Promise<typeof edge & { notice?: Notice }>) {
    atViewport(390, { pointer: 'coarse' })
    useStore.getState().setOnboarded(true)
    await hydrate(useStore, fakeApi({
      workspaceListFull: vi.fn(async () => [workspace]),
      serverInfo: vi.fn(async () => ({ ...serverInfo, member: { ...serverInfo.member, role } })),
      serverEdge: vi.fn(async () => ({ ...edge, notice })),
    }))
    expect(useStore.getState().edge?.notice).toEqual(notice)
    const read = vi.spyOn(api, 'serverEdge').mockImplementation(later ?? (async () => ({ ...edge, notice })))
    onTestFinished(() => read.mockRestore())
    useStore.setState({ runs: {}, route: { name: 'needs-you', params: {} }, capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] } })
    const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items: [] })
    onTestFinished(() => {
      list.mockRestore()
      useAttention.setState({ items: null })
    })
    render(<AppShell />)
  }

  it('asks a super admin to move the server, with the command', async () => {
    await show('super_admin', { state: 'retiring', replacement, date: '2027-03-01' })
    const card = (await screen.findByText('https://edge-old.example.test is retiring on 2027-03-01')).closest('[data-edge-notice]') as HTMLElement
    expect(within(card).getByText(`sudo cloudfield-server edge move ${replacement}`)).toBeTruthy()
    expect(within(card).getByText(`Move this server to ${replacement}, another address of the same edge. Run on the server's host, adding the service's --config <file> if it has one.`)).toBeTruthy()
    expect(screen.queryByText('Nothing needs you')).toBeNull()
    fireEvent.click(within(card).getByRole('button', { name: 'Remote access' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'edge' } })
  })

  it('reads server.edge again on entering, so a notice that arrived since shows', async () => {
    await show('super_admin', undefined, async () => ({ ...edge, notice: { state: 'retiring', replacement } }))
    await screen.findByText('https://edge-old.example.test is retiring')
    expect(api.serverEdge).toHaveBeenCalled()
  })

  it('keeps the last notice and offers Retry when the read on entering fails', async () => {
    await show('super_admin', { state: 'retiring', replacement }, async () => {
      throw new Error('server.edge: connection reset')
    })
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByText("Showing the last answer: reading the server's edge again failed")).toBeTruthy()
    expect(within(alert).getByText('server.edge: connection reset')).toBeTruthy()
    expect(screen.getByText('https://edge-old.example.test is retiring')).toBeTruthy()
    expect(screen.queryByText('Nothing needs you')).toBeNull()
    vi.mocked(api.serverEdge).mockResolvedValue({ ...edge })
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    await screen.findByText('Nothing needs you')
    expect(document.querySelector('[data-edge-notice]')).toBeNull()
  })

  it('leaves a failed edge read to the banner while saved state shows', async () => {
    await show('super_admin', { state: 'retiring', replacement }, async () => {
      throw new Error('server.edge: connection reset')
    })
    await screen.findByRole('alert')
    act(() => useStore.setState({ staleSince: 1 }))
    expect(screen.queryByText("Showing the last answer: reading the server's edge again failed")).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Retry' })).toHaveLength(1)
    expect(screen.getByText('https://edge-old.example.test is retiring')).toBeTruthy()
  })

  it('says to restart once the options file names the new address', async () => {
    await show('super_admin', { state: 'retired', replacement, restart_pending: true, moved_to: replacement })
    const card = (await screen.findByText('https://edge-old.example.test is retired')).closest('[data-edge-notice]') as HTMLElement
    expect(within(card).getByText('sudo systemctl restart aether-server')).toBeTruthy()
    expect(within(card).queryByText(/edge move/)).toBeNull()
  })

  it('shows a retired address the same way', async () => {
    await show('super_admin', { state: 'retired', replacement })
    const card = (await screen.findByText('https://edge-old.example.test is retired')).closest('[data-edge-notice]') as HTMLElement
    expect(within(card).getByText(`sudo cloudfield-server edge move ${replacement}`)).toBeTruthy()
  })

  it.each([
    ['a super admin with no notice', 'super_admin', undefined],
    ['another member', 'collaborator', { state: 'retiring' as const, replacement }],
  ] as const)('shows nothing to %s', async (_, role, notice) => {
    await show(role, notice)
    await screen.findByText('Nothing needs you')
    expect(document.querySelector('[data-edge-notice]')).toBeNull()
    expect(screen.queryByText(/cloudfield-server/)).toBeNull()
  })
})

describe('Needs you keys', () => {
  const ask = (runID: string): AttentionItem => ({
    ...base, kind: 'permission', run_id: runID, title: `session ${runID}`, reason: 'Permission requested',
    request: { id: `req_${runID}`, kind: 'permission', title: 'Run go vet?', options: [{ id: 'allow', label: 'Allow', kind: 'allow_once' }, { id: 'deny', label: 'Reject', kind: 'reject_once' }] },
  })
  const held = (cards: Awaited<ReturnType<typeof showNeedsYou>>) => cards.getAllByRole('listitem').findIndex((item) => item.querySelector('[aria-keyshortcuts="Escape"]'))
  const order = (cards: Awaited<ReturnType<typeof showNeedsYou>>) => cards.getAllByRole('listitem').map((item) => item.dataset.queueKey)

  it('moves with J and K, answers the request in hand with a digit, and puts it off with Esc', async () => {
    const respond = vi.spyOn(api, 'runInputRespond').mockResolvedValue({ status: 'answered' })
    onTestFinished(() => respond.mockRestore())
    const cards = await showNeedsYou([ask('run_a'), ask('run_b'), ask('run_c')])
    expect(held(cards)).toBe(0)
    fireEvent.keyDown(window, { key: 'j' })
    expect(held(cards)).toBe(1)
    expect(document.activeElement).toBe(cards.getAllByRole('listitem')[1])
    fireEvent.keyDown(window, { key: 'k' })
    expect(held(cards)).toBe(0)
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(order(cards)).toEqual(['run_b', 'run_c', 'run_a'])
    expect(held(cards)).toBe(0)
    expect(document.activeElement).toBe(cards.getAllByRole('listitem')[0])
    expect(respond).not.toHaveBeenCalled()
    fireEvent.keyDown(window, { key: '2' })
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_b', 'req_run_b', 'deny'))
    expect(respond).toHaveBeenCalledOnce()
    fireEvent.click(within(cards.getAllByRole('listitem')[1]!).getByRole('button', { name: /^Later/ }))
    expect(order(cards)).toEqual(['run_b', 'run_a', 'run_c'])
  })

  it('answers no request out of sight: a digit on Past questions sends nothing', async () => {
    const respond = vi.spyOn(api, 'runInputRespond').mockResolvedValue({ status: 'answered' })
    const history = vi.spyOn(api, 'questionHistory').mockResolvedValue({ items: [] })
    onTestFinished(() => [respond, history].forEach((spy) => spy.mockRestore()))
    const cards = await showNeedsYou([ask('run_a'), ask('run_b')])
    act(() => useStore.getState().navigate('needs-you', { tab: 'history' }))
    await screen.findByText('No past questions yet')
    fireEvent.keyDown(window, { key: '1' })
    expect(held(cards)).toBe(-1)
    expect(respond).not.toHaveBeenCalled()
  })
})

describe('an agent permission request on Needs you', () => {
  const options = [
    { id: 'allow', label: 'Yes', kind: 'allow_once' },
    { id: 'always', label: "Yes, and don't ask again", kind: 'allow_always' },
    { id: 'deny', label: 'No', kind: 'reject_once' },
  ]
  const permission = (request: Partial<NonNullable<AttentionItem['request']>> = {}): AttentionItem => ({
    ...base, kind: 'permission', run_id: 'run_q', title: 'Claude Code wants to run a command', reason: 'Permission requested',
    request: { id: 'req_q', kind: 'permission', title: 'go test ./...', tool_kind: 'execute', options, ...request },
  })
  const enhanced = { id: 'run_q', task: 'run the tests', mode: 'acp', acp: true, launched_by: alice.id }

  /** A request on a running Enhanced session of the viewer's, on a server with `auto-allow` unless `features` says otherwise. */
  async function show(item: AttentionItem, { features = ['auto-allow'], loaded = true } = {}) {
    const cards = await showNeedsYou([item])
    useStore.setState({ info: { ...useStore.getState().info!, features } })
    if (loaded) useStore.getState().upsertRun(run(enhanced))
    return cards
  }

  function spies(result: { status: 'answered' | 'already_answered' } = { status: 'answered' }) {
    const respond = vi.spyOn(api, 'runInputRespond').mockResolvedValue(result)
    const get = vi.spyOn(api, 'runGet').mockResolvedValue(run({ ...enhanced, auto_allow: { from: 'session', set_by: alice.id, set_at: '2026-11-29T10:00:00Z', source: 'card', client: 'dashboard' } }))
    const defaults = vi.spyOn(api, 'launchDefaultsGet').mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'ask', sessions: 3 } })
    const info = vi.spyOn(toast, 'info').mockImplementation(() => 'x')
    const success = vi.spyOn(toast, 'success').mockImplementation(() => 'x')
    const error = vi.spyOn(toast, 'error').mockImplementation(() => 'x')
    onTestFinished(() => [respond, get, defaults, info, success, error].forEach((spy) => spy.mockRestore()))
    return { respond, get, defaults, info, success, error }
  }

  it('shows the command, Review, No, Yes and both always choices, each with its scope', async () => {
    spies()
    const cards = await show(permission())
    expect(cards.getByText('go test ./...')).toBeDefined()
    expect(cards.getByRole('button', { name: 'Review in session' })).toBeDefined()
    expect(cards.getByRole('button', { name: 'No' })).toBeDefined()
    expect(cards.getByRole('button', { name: 'Yes' })).toBeDefined()
    const group = cards.getByRole('group', { name: 'Always allow' })
    // On a list of cards each choice keeps its own line at every width; the session's card may use two columns.
    expect(group.className).not.toContain('grid-cols-2')
    expect(within(group).getByRole('button', { name: 'Always allow in this session' })).toBeDefined()
    expect(within(group).getByRole('button', { name: 'Always allow in all my sessions' })).toBeDefined()
    expect(within(group).getByText(/every later tool request in this session and its subsessions/)).toBeDefined()
    expect(await within(group).findByText(/your 3 running Enhanced sessions/)).toBeDefined()
    expect(cards.getByText('Sudo requests, plan approvals, questions and link requests still ask you.')).toBeDefined()
    expect(cards.queryByRole('button', { name: 'Deny' })).toBeNull()
  })

  it("says where to turn it off on a session whose own choice ended, which all my sessions turns on by itself", async () => {
    spies()
    const cards = await show(permission())
    useStore.getState().upsertRun(run({ ...enhanced, auto_allow_off: 'session', auto_allow_lost_by: bob.id }))
    expect(await cards.findByText(/This session gets its own, which you turn off in its Details\./)).toBeDefined()
  })

  it('offers this session only to a viewer who did not launch it', async () => {
    spies()
    const cards = await show(permission())
    useStore.getState().upsertRun(run({ ...enhanced, launched_by: bob.id }))
    expect(await cards.findByRole('button', { name: 'Always allow in this session' })).toBeDefined()
    expect(cards.queryByRole('button', { name: 'Always allow in all my sessions' })).toBeNull()
  })

  it.each([
    ['a server without auto-allow', { features: [] as string[] }],
    ['a session this page has not loaded', { loaded: false }],
  ])('answers No and Yes without the always choices on %s', async (_, over) => {
    const { respond } = spies()
    const cards = await show(permission(), over)
    expect(cards.queryByRole('group', { name: 'Always allow' })).toBeNull()
    fireEvent.click(cards.getByRole('button', { name: 'Yes' }))
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_q', 'req_q', 'allow', undefined, undefined))
  })

  it('answers No with the reject_once option by id', async () => {
    const { respond, get } = spies()
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'No' }))
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_q', 'req_q', 'deny', undefined, undefined))
    expect(await cards.findByText('Answered')).toBeDefined()
    expect(get).not.toHaveBeenCalled()
  })

  it('turns Always allow on in this session, then reads the session', async () => {
    const { respond, get, defaults, success } = spies()
    const cards = await show(permission())
    await waitFor(() => expect(defaults).toHaveBeenCalled())
    defaults.mockClear()
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in this session' }))
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_q', 'req_q', 'allow', undefined, 'session'))
    await waitFor(() => expect(useStore.getState().runs.run_q?.auto_allow?.from).toBe('session'))
    expect(get).toHaveBeenCalledWith('run_q')
    expect(defaults).not.toHaveBeenCalled()
    await waitFor(() => expect(success).toHaveBeenCalledWith('Answered. Always allow is on in this session.'))
  })

  it('turns it on in all my sessions, then reads the session and the launch defaults', async () => {
    const { respond, get, defaults, success } = spies()
    const cards = await show(permission())
    await waitFor(() => expect(defaults).toHaveBeenCalled())
    defaults.mockClear()
    defaults.mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 3 } })
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in all my sessions' }))
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_q', 'req_q', 'allow', undefined, 'member'))
    await waitFor(() => expect(defaults).toHaveBeenCalled())
    expect(get).toHaveBeenCalledWith('run_q')
    // The setting as read again, for the sessions the member launches; never "all your sessions are on".
    await waitFor(() => expect(success).toHaveBeenCalledWith('Answered. Your Always allow setting is on for the sessions you launch.'))
  })

  it('does not say the setting is on when the launch defaults read after the answer still say ask', async () => {
    const { info, success } = spies()
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in all my sessions' }))
    await waitFor(() => expect(info).toHaveBeenCalledWith('Answered. Check Settings > Launch to see whether your Always allow setting is on.'))
    expect(success).not.toHaveBeenCalled()
  })

  it('says neither on nor still asking when the session could not be read after the answer', async () => {
    const { get, info, success } = spies()
    get.mockRejectedValue(new Error('run.get: no answer'))
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in this session' }))
    await waitFor(() => expect(info).toHaveBeenCalledWith("Answered. Check the session's Details to see whether Always allow is on in it."))
    expect(success).not.toHaveBeenCalled()
    expect(info).not.toHaveBeenCalledWith(expect.stringContaining('still asks'))
  })

  it('does not say Always allow is on when the session read after the answer still asks', async () => {
    const { get, info, success } = spies()
    // Someone's off on this session keeps it asking whatever the member's setting.
    get.mockResolvedValue(run({ ...enhanced, auto_allow_off: 'session' }))
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in all my sessions' }))
    await waitFor(() => expect(info).toHaveBeenCalledWith('Answered. Check Settings > Launch to see whether your Always allow setting is on. This session still asks; its Details say why.'))
    expect(success).not.toHaveBeenCalled()
  })

  it('does not say Always allow is on when an earlier answer won', async () => {
    const { info, success } = spies({ status: 'already_answered' })
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in this session' }))
    await waitFor(() => expect(info).toHaveBeenCalledWith('Already answered: an earlier answer won, so Always allow was not turned on'))
    expect(success).not.toHaveBeenCalled()
  })

  it('says the state is unknown when the always answer fails, and reads it', async () => {
    const { respond, get, error } = spies()
    respond.mockRejectedValue(new Error('run.input.respond: session run_q is not running'))
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in this session' }))
    expect((await cards.findByRole('alert')).textContent).toBe('run.input.respond: session run_q is not running')
    expect(error).toHaveBeenCalledWith("Always allow may not be on, check the session's Details: run.input.respond: session run_q is not running")
    await waitFor(() => expect(get).toHaveBeenCalledWith('run_q'))
    // The answer is not taken as given: the card still offers its choices.
    expect(cards.queryByText('Answered')).toBeNull()
  })

  it('sends no second answer after a failed always answer until the list is read again', async () => {
    const { respond } = spies()
    respond.mockRejectedValue(new Error('run.input.respond: no answer'))
    const cards = await show(permission())
    const held: (() => void)[] = []
    let released = false
    // Every read settles: one left pending holds refreshAttention's single in-flight read for 15 s and keeps
    // the next cases' lists empty. The shell's 250 ms list throttle may start a read before or after release.
    vi.mocked(api.attentionList).mockImplementation(() => released
      ? Promise.resolve({ items: [permission()] })
      : new Promise((resolve) => { held.push(() => resolve({ items: [permission()] })) }))
    const release = () => {
      released = true
      held.forEach((resolve) => resolve())
    }
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in this session' }))
    expect((await cards.findByRole('alert')).textContent).toBe('run.input.respond: no answer')
    await waitFor(() => expect(cards.getByRole('button', { name: 'Yes' })).toHaveProperty('disabled', true))
    fireEvent.click(cards.getByRole('button', { name: 'Yes' }))
    expect(respond).toHaveBeenCalledOnce()
    // Still pending on the server: the card answers again, and keeps the error in view.
    await act(async () => release())
    await waitFor(() => expect(cards.getByRole('button', { name: 'Yes' })).toHaveProperty('disabled', false))
    expect(cards.getByRole('alert').textContent).toBe('run.input.respond: no answer')
  })

  it('sends nothing from a painted snapshot', async () => {
    const { respond } = spies()
    const cards = await show(permission())
    act(() => useStore.setState({ staleSince: Date.now() }))
    for (const name of ['No', 'Yes', 'Always allow in this session', 'Always allow in all my sessions']) {
      const button = cards.getByRole('button', { name })
      expect(button).toHaveProperty('disabled', true)
      fireEvent.click(button)
    }
    expect(respond).not.toHaveBeenCalled()
  })

  it.each([
    ['a plan approval', { tool_kind: 'switch_mode' }],
    ['a request from an older server, without a tool kind', { tool_kind: undefined }],
    // The card would show nothing to approve: the title is the reason, or part of it.
    ['a tool call without a title', { title: 'Permission requested' }],
    // The card shows the title only; the diff, or a read's real path, is in the session's card.
    ['a read', { tool_kind: 'read' }],
    ['a search', { tool_kind: 'search' }],
    ['a fetch', { tool_kind: 'fetch' }],
    ['a title of spaces', { title: '   ' }],
    ['an edit', { tool_kind: 'edit' }],
    ['a delete', { tool_kind: 'delete' }],
    ['a move', { tool_kind: 'move' }],
    ['a think call', { tool_kind: 'think' }],
    ['an other call', { tool_kind: 'other' }],
    ['a title the reason already holds', { title: 'requested' }],
  ])('keeps Deny and Review on %s', async (_, request) => {
    spies()
    const cards = await show(permission(request))
    expect(cards.getByRole('button', { name: 'Deny' })).toBeDefined()
    expect(cards.getByRole('button', { name: 'Review' })).toBeDefined()
    expect(cards.queryByRole('button', { name: 'Yes' })).toBeNull()
    expect(cards.queryByRole('group', { name: 'Always allow' })).toBeNull()
  })

  it('sends no No or Yes when another option shares the reject_once id, and offers to open the session instead', async () => {
    const { respond } = spies()
    const cards = await show(permission({ options: [{ id: 'allow', label: 'Yes', kind: 'allow_once' }, { id: 'deny', label: 'Always', kind: 'allow_always' }, { id: 'deny', label: 'No', kind: 'reject_once' }] }))
    expect(cards.queryByRole('button', { name: 'No' })).toBeNull()
    expect(cards.queryByRole('button', { name: 'Deny' })).toBeNull()
    expect(cards.queryByRole('button', { name: 'Yes' })).toBeNull()
    // The condition's own button opens the session, as for any request the card does not answer.
    expect(cards.getByRole('button', { name: 'Answer' })).toBeDefined()
    expect(respond).not.toHaveBeenCalled()
  })

  it('stays locked after a failed always answer while the list cannot be read, and Read again unlocks it', async () => {
    const { respond } = spies()
    respond.mockRejectedValue(new Error('run.input.respond: no answer'))
    const cards = await show(permission())
    vi.mocked(api.attentionList).mockRejectedValue(new Error('attention.list: no answer'))
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in this session' }))
    expect(await cards.findByText(/The answer may have gone through, and the list could not be read again\./)).toBeDefined()
    expect(cards.getByRole('button', { name: 'Yes' })).toHaveProperty('disabled', true)
    vi.mocked(api.attentionList).mockResolvedValue({ items: [permission()] })
    fireEvent.click(cards.getByRole('button', { name: 'Read again' }))
    await waitFor(() => expect(cards.getByRole('button', { name: 'Yes' })).toHaveProperty('disabled', false))
  })

  it('is not unlocked by a list read that started before the failed always answer', async () => {
    const { respond } = spies()
    respond.mockRejectedValue(new Error('run.input.respond: no answer'))
    const cards = await show(permission())
    const reads: (() => void)[] = []
    // A third read, which the shell's 250 ms list throttle may start, must settle, as above.
    vi.mocked(api.attentionList).mockImplementation(() => reads.length < 2
      ? new Promise((resolve) => { reads.push(() => resolve({ items: [permission()] })) })
      : Promise.resolve({ items: [permission()] }))
    void refreshAttention()
    fireEvent.click(cards.getByRole('button', { name: 'Always allow in this session' }))
    expect(await cards.findByRole('alert')).toBeDefined()
    await act(async () => reads[0]!())
    expect(cards.getByRole('button', { name: 'Yes' })).toHaveProperty('disabled', true)
    await waitFor(() => expect(reads).toHaveLength(2))
    await act(async () => reads[1]!())
    await waitFor(() => expect(cards.getByRole('button', { name: 'Yes' })).toHaveProperty('disabled', false))
  })

  it("keeps a later request's refusal when an earlier one fails late", async () => {
    const { respond } = spies()
    let failFirst = () => {}
    respond.mockImplementationOnce(() => new Promise((_, reject) => { failFirst = () => reject(new Error('refused: req_q')) }))
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'No' }))
    vi.mocked(api.attentionList).mockResolvedValue({ items: [permission({ id: 'req_r', title: 'go vet ./...' })] })
    act(() => useAttention.setState({ items: [permission({ id: 'req_r', title: 'go vet ./...' })] }))
    respond.mockRejectedValueOnce(new Error('refused: req_r'))
    fireEvent.click(await cards.findByRole('button', { name: 'No' }))
    expect((await cards.findByRole('alert')).textContent).toBe('refused: req_r')
    await act(async () => failFirst())
    expect(cards.getByRole('alert').textContent).toBe('refused: req_r')
  })

  it('opens the session on the request the card shows', async () => {
    spies()
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'Review in session' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_q', view: 'session', request: 'req_q' } })
  })

  it("keeps a refusal with its request: the session's next request on the card does not show it", async () => {
    const { respond } = spies()
    respond.mockRejectedValue(new Error('run.input.respond: request req_q is not pending'))
    const cards = await show(permission())
    fireEvent.click(cards.getByRole('button', { name: 'No' }))
    expect((await cards.findByRole('alert')).textContent).toBe('run.input.respond: request req_q is not pending')
    act(() => useAttention.setState({ items: [permission({ id: 'req_r', title: 'go vet ./...' })] }))
    expect(await cards.findByText('go vet ./...')).toBeDefined()
    expect(cards.queryByRole('alert')).toBeNull()
  })

  it('keeps Approve and Deny on a sudo request', async () => {
    spies()
    const cards = await show(permission({ id: 'sudo-1', options: [{ id: 'allow-once', label: 'Allow', kind: 'allow_once' }, { id: 'deny', label: 'Deny', kind: 'reject_once' }] }))
    expect(cards.getByRole('button', { name: 'Approve' })).toBeDefined()
    expect(cards.getByRole('button', { name: 'Deny' })).toBeDefined()
    expect(cards.queryByRole('group', { name: 'Always allow' })).toBeNull()
  })

  it('says the request is theirs while another member holds control', async () => {
    spies()
    const cards = await show(permission())
    useStore.getState().upsertRun(run({ ...enhanced, controller_member_id: bob.id }))
    expect(await cards.findByText(/controls this session, so the request is theirs to answer/)).toBeDefined()
    expect(cards.queryByRole('button', { name: 'Yes' })).toBeNull()
    expect(cards.queryByRole('group', { name: 'Always allow' })).toBeNull()
  })
})

describe("a carried session's requests on Needs you", () => {
  const mergeTitle = 'Merge acme/app#7 at 1a2b3c4 into main (squash, as ada-gh)'
  const forceTitle = 'Force-push fix-login-form to acme/app on GitHub (o1a2b3c..n4d5e6f, 2 commits rewritten)'
  const carried = (id: string, title: string, allow: string, deny: string, kind = 'merge'): AttentionItem => ({
    ...base, kind: 'permission', run_id: 'run_c', title: 'Fix the login form', reason: 'Permission requested',
    request: {
      id, kind: 'permission', title, carry: true, carry_kind: kind,
      options: [{ id: 'allow-once', label: allow, kind: 'allow_once' }, { id: 'deny-once', label: deny, kind: 'reject_once' }],
    },
  })
  const items = [carried('carry-merge', mergeTitle, 'Merge', 'Not now'), carried('carry-force', forceTitle, 'Force push', 'Keep history', 'force_push')]

  async function show() {
    const cards = await showNeedsYou(items)
    useStore.getState().upsertRun(run({ id: 'run_c', task: 'Fix the login form', controller_member_id: bob.id }))
    const card = (title: string) => within(cards.getByText(title).closest('li')!)
    return { cards, merge: card(mergeTitle), force: card(forceTitle) }
  }

  it('shows each request of one session with its whole title and the server labels, and its owner answers each by id while a peer controls the session', async () => {
    const respond = vi.spyOn(api, 'runInputRespond').mockResolvedValue({ status: 'answered' })
    onTestFinished(() => respond.mockRestore())
    const { cards, merge, force } = await show()
    expect(cards.queryByText(/controls this session/)).toBeNull()
    expect(merge.queryByRole('button', { name: 'Review' })).toBeNull()
    fireEvent.click(merge.getByRole('button', { name: 'Merge' }))
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_c', 'carry-merge', 'allow-once'))
    expect(await merge.findByText('Answered')).toBeDefined()
    fireEvent.click(force.getByRole('button', { name: 'Keep history' }))
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_c', 'carry-force', 'deny-once'))
    expect(await force.findByText('Answered')).toBeDefined()
  })

  it('labels only a start request as one, and keeps a merge or force push a permission, each with its approval first', async () => {
    const startTitle = 'Start "Fix the login form" as an ordinary session, with your GitHub login? It cannot start as a carried session: a repository uses Git LFS.'
    const cards = await showNeedsYou([...items, carried('carry-start', startTitle, 'Start with my GitHub login', 'Keep it stopped', 'unconfined_start')])
    const card = (title: string) => within(cards.getByText(title).closest('li')!)
    for (const [title, allow] of [[mergeTitle, 'Merge'], [forceTitle, 'Force push']]) {
      expect(card(title).getByText('Permission requested')).toBeDefined()
      expect(card(title).queryByText('Start request')).toBeNull()
      expect(within(card(title).getByRole('group', { name: /^Answers to / })).getAllByRole('button')[0]!.getAttribute('aria-label')).toBe(allow)
    }
    const start = card(startTitle)
    expect(start.getByText('Start request')).toBeDefined()
    expect(start.queryByText('Permission requested')).toBeNull()
    expect(within(start.getByRole('group', { name: /^Answers to / })).getAllByRole('button')[0]!.getAttribute('aria-label')).toBe('Start with my GitHub login')
  })

  it('brings a linked start request into view and focus, where it is answered, on each link to it', async () => {
    const startTitle = 'Start "Fix the login form" as an ordinary session, with your GitHub login? It cannot start as a carried session: a repository uses Git LFS.'
    const cards = await showNeedsYou([...items, carried('carry-start', startTitle, 'Start with my GitHub login', 'Keep it stopped', 'unconfined_start')])
    const start = cards.getByText(startTitle).closest('li')!
    expect(document.activeElement).not.toBe(start)
    act(() => useStore.getState().navigate('needs-you', { request: 'carry-start' }))
    await waitFor(() => expect(document.activeElement).toBe(start))
    expect(within(start).getByRole('button', { name: 'Start with my GitHub login' })).toBeDefined()

    // A second notification for the same request, after focus moved on, brings it back.
    const elsewhere = within(cards.getByText(mergeTitle).closest('li')!).getByRole('button', { name: 'Merge' })
    act(() => elsewhere.focus())
    expect(document.activeElement).toBe(elsewhere)
    act(() => useStore.getState().navigate('needs-you', { request: 'carry-start' }))
    await waitFor(() => expect(document.activeElement).toBe(start))
  })

  it("on the server's own dashboard shows Start disabled, with why under it, and answers Keep it stopped", async () => {
    const respond = vi.spyOn(api, 'runInputRespond').mockResolvedValue({ status: 'answered' })
    onTestFinished(() => respond.mockRestore())
    const startTitle = 'Start "Fix the login form" as an ordinary session, with your GitHub login? It cannot start as a carried session: a repository uses Git LFS.'
    const cards = await showNeedsYou([...items, carried('carry-start', startTitle, 'Start with my GitHub login', 'Keep it stopped', 'unconfined_start')])
    act(() => useStore.setState({ capabilities: { gateway: 'server', methods: ['*'], ws: ['events'] } }))
    const start = within(cards.getByText(startTitle).closest('li')!)
    const allow = start.getByRole('button', { name: 'Start with my GitHub login' }) as HTMLButtonElement
    expect(allow.disabled).toBe(true)
    const why = start.getByText('Starting it needs the Cloudfield app or CLI on a signed-in device.')
    expect(allow.getAttribute('aria-describedby')).toBe(why.id)
    expect(cards.getByText(mergeTitle).closest('li')!.querySelector('button[aria-describedby]')).toBeNull()
    fireEvent.click(start.getByRole('button', { name: 'Keep it stopped' }))
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_c', 'carry-start', 'deny-once'))
  })

  it("shows a start request's question, why it cannot start carried, and the earlier start's error as text in a block", async () => {
    const startTitle = 'Start "Fix the login form" as an ordinary session, with your GitHub login? It cannot start as a carried session: a repository uses Git LFS. The start you allowed before failed: git checkout: <b>refused</b>.'
    const start = carried('carry-start', startTitle, 'Start with my GitHub login', 'Keep it stopped', 'unconfined_start')
    start.request = { ...start.request!, carry_question: 'Start "Fix the login form" as an ordinary session, with your GitHub login?',
      carry_reason: 'It cannot start as a carried session: a repository uses Git LFS.', carry_failed: 'git checkout: <b>refused</b>' }
    const cards = await showNeedsYou([...items, start])
    const card = within(cards.getByText(start.request.carry_question!).closest('li')!)
    expect(card.getByText(start.request.carry_reason!)).toBeDefined()
    const failed = card.getByText('git checkout: <b>refused</b>')
    expect(failed.tagName).toBe('PRE')
    expect(failed.querySelector('b')).toBeNull()
    expect(card.queryByText(startTitle)).toBeNull()
  })

  it("shows the server's refusal in its own words", async () => {
    const refusal = 'run.input.respond: permission denied: allowing this needs Ada, whose GitHub login it uses'
    const respond = vi.spyOn(api, 'runInputRespond').mockRejectedValue(new Error(refusal))
    onTestFinished(() => respond.mockRestore())
    const { merge } = await show()
    fireEvent.click(merge.getByRole('button', { name: 'Merge' }))
    expect(await merge.findByText(refusal)).toBeDefined()
    expect(merge.queryByText('Answered')).toBeNull()
  })
})
