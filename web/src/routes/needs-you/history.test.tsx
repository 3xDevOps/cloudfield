import { act, fireEvent, render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AppShell } from '@/components/shell/app-shell'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import type { AttentionItem, QuestionHistoryItem } from '@/lib/types'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { hydrate } from '@/store/sync'
import { alice, bob, fakeApi, serverInfo, workspace } from '@/test/fixtures'

Element.prototype.scrollIntoView = vi.fn()

const options = [{ id: 'wait', label: 'Wait for the review' }, { id: 'merge', label: 'Merge now' }]

function entry(id: string, state: string, over: Partial<QuestionHistoryItem> = {}): QuestionHistoryItem {
  return {
    run_id: 'run_q',
    workspace_id: workspace.id,
    title: `session ${id}`,
    harness: 'claude',
    asked_at: new Date(Date.now() - 60_000).toISOString(),
    closed_at: new Date().toISOString(),
    question: { id, text: `Merge #12 before its review finishes? (${id})`, source: 'ask', options, pick: 'wait', default: 'wait', urgency: 'soon', state },
    ...over,
  }
}

async function showNeedsYou(params: Record<string, string>, methods = ['*'], items: AttentionItem[] = []) {
  useStore.getState().setOnboarded(true)
  // Bob is no super admin, so no read of the server's edge stands in for the empty state.
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]), serverInfo: vi.fn(async () => ({ ...serverInfo, member: bob })) }))
  useStore.setState({ runs: {}, route: { name: 'needs-you', params }, capabilities: { gateway: 'local', methods, ws: ['events'], local: [] } })
  const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items })
  onTestFinished(() => {
    list.mockRestore()
    useAttention.setState({ items: null })
  })
  render(<AppShell />)
}

function readHistory(...answers: (() => Promise<{ items: QuestionHistoryItem[]; next?: string }>)[]) {
  const read = vi.spyOn(api, 'questionHistory')
  for (const answer of answers) read.mockImplementationOnce(answer)
  onTestFinished(() => read.mockRestore())
  return read
}

const panel = () => within(screen.getByRole('tabpanel', { name: 'Past questions' }))

describe('Needs you tabs', () => {
  it('are absent on a gateway without question.history', async () => {
    await showNeedsYou({ tab: 'history' }, ['attention.list', 'run.list'])
    await screen.findByText('Nothing needs you')
    expect(screen.queryByRole('tablist')).toBeNull()
    expect(screen.queryByRole('button', { name: 'See past questions' })).toBeNull()
  })

  it('open Waiting, keep the tab in the route, and offer past questions from an empty Waiting', async () => {
    const read = readHistory(async () => ({ items: [] }))
    await showNeedsYou({})
    expect(screen.getByRole('tab', { name: 'Waiting' }).getAttribute('aria-selected')).toBe('true')
    expect(read).not.toHaveBeenCalled()
    fireEvent.click(await screen.findByRole('button', { name: 'See past questions' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { tab: 'history' } })
    expect(await panel().findByText('No past questions yet')).toBeDefined()
    expect(read).toHaveBeenCalledWith()
    await userEvent.click(screen.getByRole('tab', { name: 'Waiting' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} })
  })

  it('keep an answer typed on Waiting across a look at Past questions', async () => {
    readHistory(async () => ({ items: [] }))
    await showNeedsYou({}, ['*'], [{
      kind: 'ask', run_id: 'run_q', workspace_id: workspace.id, title: 'merge the fix', harness: 'claude', reason: 'Question for you',
      question: { id: 'q-open', text: 'Merge #12 now?', source: 'ask', options, pick: 'wait', urgency: 'soon', state: 'open', answers: true },
    }])
    fireEvent.click(await screen.findByRole('button', { name: 'Answer in words' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Answer to merge the fix' }), { target: { value: 'after the review' } })
    await userEvent.click(screen.getByRole('tab', { name: 'Past questions' }))
    await panel().findByText('No past questions yet')
    await userEvent.click(screen.getByRole('tab', { name: 'Waiting' }))
    expect((screen.getByRole('textbox', { name: 'Answer to merge the fix' }) as HTMLTextAreaElement).value).toBe('after the review')
  })

  it('open Waiting for a link to a question', async () => {
    await showNeedsYou({ tab: 'history', question: 'q-a1' })
    expect(screen.getByRole('tab', { name: 'Waiting' }).getAttribute('aria-selected')).toBe('true')
  })
})

describe('History', () => {
  it('says in words what was decided, newest day first', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 7, 12) })
    onTestFinished(() => {
      vi.useRealTimers()
    })
    const thisYear = new Date(2026, 11, 1, 9, 5).toISOString()
    const lastYear = new Date(2025, 2, 4, 15, 30).toISOString()
    readHistory(async () => ({
      items: [
        entry('q-1', 'answered', { answer_option: 'merge', answered_by: bob.id }),
        entry('q-2', 'answered', { answer_text: 'rebase onto main first', answered_by: alice.id, answered_through: 'Slack' }),
        entry('q-3', 'answered_late', { answer_option: 'merge', answered_by: bob.id }),
        entry('q-4', 'defaulted'),
        entry('q-5', 'dismissed', { answered_by: bob.id }),
        entry('q-6', 'superseded'),
        entry('q-9', 'withdrawn'),
        entry('q-7', 'vanished', { closed_at: thisYear }),
        entry('q-8', 'defaulted', { closed_at: lastYear }),
      ],
    }))
    await showNeedsYou({ tab: 'history' })
    const row = async (id: string) => within((await panel().findByText(`Merge #12 before its review finishes? (${id})`)).closest('li')!)
    expect((await row('q-1')).getByText('You answered: Merge now')).toBeDefined()
    expect((await row('q-1')).getByText('Its pick: Wait for the review')).toBeDefined()
    expect((await row('q-2')).getByText('Alice answered through Slack: rebase onto main first')).toBeDefined()
    expect((await row('q-2')).getByText('Its pick: Wait for the review')).toBeDefined()
    expect((await row('q-3')).getByText('You answered after its default was taken: Merge now')).toBeDefined()
    expect((await row('q-3')).getByText('It had gone ahead on its default: Wait for the review')).toBeDefined()
    expect((await row('q-4')).getByText('Went ahead on its default: Wait for the review')).toBeDefined()
    expect((await row('q-4')).queryByText(/Its pick/)).toBeNull()
    expect((await row('q-5')).getByText('You dismissed it')).toBeDefined()
    expect((await row('q-6')).getByText('Not answered here: the session got a prompt or reported again')).toBeDefined()
    expect((await row('q-9')).getByText('The session withdrew it')).toBeDefined()
    expect((await row('q-7')).getByText('vanished')).toBeDefined()
    expect(panel().getAllByRole('heading', { level: 2 }).map((heading) => heading.textContent)).toEqual([
      'Today',
      new Date(thisYear).toLocaleDateString(undefined, { month: 'short', day: 'numeric' }),
      new Date(lastYear).toLocaleDateString(undefined, { dateStyle: 'medium' }),
    ])
    const clock = (iso: string) => new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
    expect((await row('q-1')).getByText('now')).toBeDefined()
    expect((await row('q-7')).getByText(clock(thisYear))).toBeDefined()
    expect((await row('q-8')).getByText(clock(lastYear))).toBeDefined()

    fireEvent.click((await row('q-1')).getByRole('button', { name: 'session q-1' }))
    expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run_q' } })
  })

  it('shows a skeleton while the first page loads, then the server\'s error with Retry', async () => {
    let fail: (err: Error) => void = () => {}
    readHistory(
      () => new Promise((_, reject) => {
        fail = reject
      }),
      async () => ({ items: [entry('q-1', 'defaulted')] }),
    )
    await showNeedsYou({ tab: 'history' })
    expect(await panel().findByLabelText('Loading')).toBeDefined()
    await act(async () => fail(new Error('question.history: connection reset')))
    const alert = panel().getByRole('alert')
    expect(within(alert).getByText('question.history: connection reset')).toBeDefined()
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    expect(await panel().findByText('Went ahead on its default: Wait for the review')).toBeDefined()
    expect(panel().queryByRole('alert')).toBeNull()
  })

  it('says the server is too old when it does not know question.history', async () => {
    readHistory(async () => {
      throw new ApiError(200, 'question.history: method not found', codeMethodNotFound)
    })
    await showNeedsYou({ tab: 'history' })
    const status = await panel().findByRole('status')
    expect(within(status).getByText('This server does not keep past questions')).toBeDefined()
    expect(within(status).getByText('question.history: method not found')).toBeDefined()
    expect(within(status).getByText('Update the server to see them.')).toBeDefined()
  })

  it('loads more at the end, and keeps the older pages when a question event reads the first again', async () => {
    const read = readHistory(
      async () => ({ items: [entry('q-3', 'defaulted'), entry('q-2', 'defaulted')], next: 'c1' }),
      async () => ({ items: [entry('q-1', 'defaulted')] }),
      async () => ({ items: [entry('q-4', 'dismissed'), entry('q-3', 'defaulted')], next: 'c0' }),
    )
    await showNeedsYou({ tab: 'history' })
    await panel().findByText(/\(q-2\)/)
    fireEvent.click(panel().getByRole('button', { name: 'Load more' }))
    await panel().findByText(/\(q-1\)/)
    expect(read).toHaveBeenLastCalledWith({ before: 'c1' })
    expect(panel().queryByRole('button', { name: 'Load more' })).toBeNull()

    act(() => useStore.getState().noteQuestionEvent())
    await panel().findByText(/\(q-4\)/)
    expect(panel().getAllByText(/^Merge #12/).map((text) => text.textContent)).toEqual(['q-4', 'q-3', 'q-2', 'q-1'].map((id) => `Merge #12 before its review finishes? (${id})`))
    expect(panel().queryByRole('button', { name: 'Load more' })).toBeNull()
  })

  it('lists a question once when a refresh moves it up from an older page', async () => {
    readHistory(
      async () => ({ items: [entry('q-3', 'defaulted'), entry('q-2', 'defaulted')], next: 'c1' }),
      async () => ({ items: [entry('q-1', 'defaulted')] }),
      async () => ({ items: [entry('q-1', 'answered_late', { answer_option: 'merge', answered_by: bob.id }), entry('q-3', 'defaulted')], next: 'c0' }),
    )
    await showNeedsYou({ tab: 'history' })
    await panel().findByText(/\(q-2\)/)
    fireEvent.click(panel().getByRole('button', { name: 'Load more' }))
    await panel().findByText(/\(q-1\)/)

    act(() => useStore.getState().noteQuestionEvent())
    await panel().findByText('You answered after its default was taken: Merge now')
    expect(panel().getAllByText(/^Merge #12/).map((text) => text.textContent)).toEqual(['q-1', 'q-3', 'q-2'].map((id) => `Merge #12 before its review finishes? (${id})`))
  })

  it('drops a read that answers after the identity changed', async () => {
    let answer: (page: { items: QuestionHistoryItem[] }) => void = () => {}
    readHistory(
      () => new Promise((resolve) => {
        answer = resolve
      }),
      async () => ({ items: [entry('q-new', 'defaulted')] }),
    )
    await showNeedsYou({ tab: 'history' })
    act(() => useStore.setState({ identityKey: 'another-server' }))
    await panel().findByText(/\(q-new\)/)
    await act(async () => answer({ items: [entry('q-old', 'defaulted')] }))
    expect(panel().queryByText(/\(q-old\)/)).toBeNull()
  })

  it('keeps the earlier versions a replacement retired under the answered one', async () => {
    readHistory(async () => ({
      items: [entry('q-v', 'answered', {
        answer_option: 'merge', answer_kind: 'option', answer_version: 3, answered_by: bob.id,
        earlier: [
          { version: 1, asked_at: '2026-12-04T10:00:00Z', options: [{ id: 'wait', label: 'Wait' }, { id: 'skip', label: 'Skip the review' }], pick: 'skip' },
          { version: 2, asked_at: '2026-12-04T11:00:00Z', options },
        ],
      })],
    }))
    await showNeedsYou({ tab: 'history' })
    fireEvent.click(await panel().findByText('Asked earlier · 2'))
    const rows = () => panel().getAllByRole('listitem').map((row) => row.textContent)
    await waitFor(() => expect(rows()).toContainEqual(expect.stringMatching(/^Asked .* · A Wait, B Skip the reviewAgent picks B$/)))
    expect(panel().getByText('Agent picks B')).toBeDefined()
    expect(panel().queryByText(/[Vv]ersion/)).toBeNull()
    expect(rows()).toContainEqual(expect.stringMatching(/^Asked .* · A Wait for the review, B Merge now$/))
  })

  it('names a decision\'s options by letter, as Focus showed them, and a plain question\'s by label', async () => {
    const grouped = (id: string) => {
      const item = entry(id, 'answered', { answer_option: 'merge', answer_kind: 'option', answer_version: 1, answered_by: bob.id })
      return { ...item, question: { ...item.question, group: { id: 'g' } } }
    }
    const pictured = (id: string) => {
      const item = entry(id, 'answered', { answer_option: 'merge', answer_kind: 'option', answer_version: 1, answered_by: bob.id })
      const picture = { packet_id: 'pkt-d', artifact_id: 'art-d', viewport: 'desktop' as const, caption: 'd', alt: 'd', expired: true }
      return { ...item, question: { ...item.question, options: [options[0], { ...options[1], pictures: [picture] }] } }
    }
    readHistory(async () => ({
      items: [grouped('q-g'), pictured('q-d'), entry('q-plain', 'answered', { answer_option: 'merge', answer_kind: 'option', answer_version: 1, answered_by: bob.id })],
    }))
    await showNeedsYou({ tab: 'history' })
    expect(await panel().findAllByText('You answered: B · Merge now')).toHaveLength(2)
    expect(panel().getAllByText('Its pick: A · Wait for the review')).toHaveLength(2)
    expect(panel().getByText('You answered: Merge now')).toBeDefined()
    expect(panel().getByText('Its pick: Wait for the review')).toBeDefined()
  })

  it('zooms an earlier picture from its thumbnail, and offers no zoom for an expired one', async () => {
    vi.spyOn(api, 'devArtifactDownload').mockResolvedValue(new Blob(['png']))
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:x'), revokeObjectURL: vi.fn() }))
    const shot = (artifact_id: string, over = {}) => ({ packet_id: 'pkt-z', artifact_id, viewport: 'desktop' as const, caption: artifact_id, alt: artifact_id, width: 1440, height: 900, ...over })
    readHistory(async () => ({
      items: [entry('q-z', 'answered', {
        answer_option: 'merge', answer_kind: 'option', answer_version: 2, answered_by: bob.id,
        earlier: [{ version: 1, asked_at: '2026-12-04T10:00:00Z', options: [
          { id: 'wait', label: 'Wait', pictures: [shot('art-live')] },
          { id: 'skip', label: 'Skip', pictures: [shot('art-gone', { expired: true })] },
        ] }],
      })],
    }))
    await showNeedsYou({ tab: 'history' })
    fireEvent.click(await panel().findByText('Asked earlier · 1'))
    const zoom = await panel().findByRole('button', { name: 'Zoom Wait, Desktop, picture 1' })
    expect(panel().getByText('B, Skip, Desktop, picture 1: This picture has expired.')).toBeDefined()
    expect(panel().queryByRole('button', { name: 'Zoom Skip, Desktop, picture 1' })).toBeNull()
    fireEvent.click(zoom)
    const dialog = await screen.findByRole('dialog', { name: 'A · Wait' })
    expect(within(dialog).getByText('Desktop · 1440 × 900 · Revision unknown')).toBeDefined()
  })

  it('reads the pictures of an earlier version only once opened, and shows expired and denied ones as such', async () => {
    const download = vi.spyOn(api, 'devArtifactDownload').mockImplementation(async ({ artifact_id }) => {
      if (artifact_id === 'art-denied') throw new ApiError(200, 'bob owns this capture', -32001)
      return new Blob(['png'])
    })
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:x'), revokeObjectURL: vi.fn() }))
    onTestFinished(() => download.mockRestore())
    const shot = (artifact_id: string, over = {}) => ({ packet_id: 'pkt-h', artifact_id, viewport: 'desktop' as const, caption: artifact_id, alt: artifact_id, ...over })
    readHistory(async () => ({
      items: [entry('q-p', 'answered', {
        answer_option: 'merge', answer_kind: 'option', answer_version: 2, answered_by: bob.id,
        earlier: [{ version: 1, asked_at: '2026-12-04T10:00:00Z', options: [
          { id: 'wait', label: 'Wait', pictures: [shot('art-live')] },
          { id: 'skip', label: 'Skip', pictures: [shot('art-gone', { expired: true }), shot('art-denied')] },
        ] }],
      })],
    }))
    await showNeedsYou({ tab: 'history' })
    const summary = await panel().findByText('Asked earlier · 1')
    expect(download).not.toHaveBeenCalled()
    fireEvent.click(summary)
    expect(await panel().findByRole('img', { name: 'A, Wait, Desktop, picture 1' })).toBeDefined()
    expect(panel().getByText('B, Skip, Desktop, picture 1: This picture has expired.')).toBeDefined()
    expect(await panel().findByText('You can’t view this picture.')).toBeDefined()
    expect(download.mock.calls.map(([params]) => params.artifact_id).sort()).toEqual(['art-denied', 'art-live'])
  })

  it.each([
    ['an access change', () => useStore.getState().noteReachChange()],
    ['a snapshot without one of their workspaces', () => useStore.getState().setWorkspaces([workspace])],
  ])('reads past questions and their earlier pictures again after %s', async (_, change) => {
    const download = vi.spyOn(api, 'devArtifactDownload').mockResolvedValue(new Blob(['png']))
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:x'), revokeObjectURL: vi.fn() }))
    onTestFinished(() => download.mockRestore())
    const page = async () => ({
      items: [entry('q-r', 'answered', {
        answer_option: 'merge', answer_kind: 'option', answer_version: 2, answered_by: bob.id,
        earlier: [{ version: 1, asked_at: '2026-12-04T10:00:00Z', options: [
          { id: 'wait', label: 'Wait', pictures: [{ packet_id: 'pkt-r', artifact_id: 'art-reach', viewport: 'desktop' as const, caption: 'reach', alt: 'reach' }] },
        ] }],
      })],
    })
    const read = readHistory(page, page)
    await showNeedsYou({ tab: 'history' })
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace, 'ws-other': { ...workspace, id: 'ws-other', name: 'other' } } }))
    const summary = await panel().findByText('Asked earlier · 1')
    fireEvent.click(summary)
    expect(await panel().findByRole('img', { name: 'A, Wait, Desktop, picture 1' })).toBeDefined()
    act(change)
    expect(screen.queryByRole('img', { name: 'A, Wait, Desktop, picture 1' })).toBeNull()
    fireEvent.click(await panel().findByText('Asked earlier · 1'))
    expect(await panel().findByRole('img', { name: 'A, Wait, Desktop, picture 1' })).toBeDefined()
    expect(read).toHaveBeenCalledTimes(2)
    expect(download.mock.calls.map(([params]) => params.artifact_id)).toEqual(['art-reach', 'art-reach'])
  })
})
