import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { AppShell } from '@/components/shell/app-shell'
import { api, ApiError } from '@/lib/api'
import type { AttentionItem, AttentionQuestion, QuestionOption, QuestionPicture } from '@/lib/types'
import { confirmReadMs, useAsks, useAttempts, useBusy, useExpired } from '@/components/focus/decision'
import { useBatches, useSentAnswers } from '@/components/focus/group'
import { answeredHere, useAnswerRefusals } from '@/routes/needs-you/ask-card'
import { refreshAttention, useAttention } from '@/routes/needs-you/attention'
import { clockTime } from '@/lib/format'
import { useStore } from '@/store'
import { hydrate } from '@/store/sync'
import { alice, bob, fakeApi, otherWorkspace, run, runRecords, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

Element.prototype.scrollIntoView = vi.fn()

const picture = (option: string, viewport: 'desktop' | 'phone'): QuestionPicture => ({
  packet_id: `pkt-${option}`, artifact_id: `art-${option}-${viewport}`, viewport, caption: `${option} at ${viewport} size`, alt: `${option} chart, ${viewport}`, revision: '7bd31ae0', verified: true,
})

const chart: AttentionQuestion = {
  id: 'q-chart',
  version: 2,
  group: { id: 'insights' },
  text: 'How should Insights show session activity?',
  source: 'ask',
  options: ['a', 'b', 'c'].map((id, index) => ({ id, label: ['Daily bars', 'Hourly map', 'Trend line'][index], pictures: [picture(id, 'desktop'), picture(id, 'phone')] })),
  pick: 'b',
  reason: 'Peak hours are easy to spot.',
  default: 'a',
  deadline: '2026-12-04T16:00:00Z',
  urgency: 'soon',
  state: 'open',
}
const repictured = (version: number): AttentionQuestion => ({
  ...chart,
  version,
  options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map((p) => ({ ...p, digest: `sha-${version}` })) })),
})
const weekStart: AttentionQuestion = {
  id: 'q-week', version: 1, group: { id: 'insights' }, text: 'Which day starts the week?', source: 'ask',
  options: [{ id: 'mon', label: 'Monday' }, { id: 'sun', label: 'Sunday' }], urgency: 'blocking', in_person: true, state: 'open',
}
const paused: AttentionQuestion = {
  id: 'q-paused', version: 1, group: { id: 'insights' }, text: 'Include paused sessions?', source: 'ask',
  options: [{ id: 'yes', label: 'Yes' }, { id: 'no', label: 'No' }], urgency: 'fyi', state: 'open',
}
const plain: AttentionQuestion = { id: 'q-plain', text: 'Merge #12 now?', source: 'ask', options: [{ id: 'merge', label: 'Merge now' }], urgency: 'soon', state: 'open' }

const ask = (runID: string, q: AttentionQuestion): AttentionItem => ({
  kind: 'ask', run_id: runID, workspace_id: workspace.id, title: `session ${runID}`, harness: 'claude', reason: 'Asks you', since: '2026-12-04T13:00:00Z', question: q,
})
const permission: AttentionItem = { kind: 'permission', run_id: 'run_a', workspace_id: workspace.id, title: 'session run_a', harness: 'claude', reason: 'Permission requested' }

const all = [permission, ask('run_a', chart), ask('run_a', weekStart), ask('run_a', paused), ask('run_b', plain)]

async function showNeedsYou(items: AttentionItem[], focus?: string) {
  atViewport(1280)
  localStorage.clear()
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]) }))
  useStore.setState({
    runs: {},
    route: { name: 'needs-you', params: focus ? { question: focus } : {} },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
  const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items })
  const download = vi.spyOn(api, 'devArtifactDownload').mockResolvedValue(new Blob(['png']))
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn((blob: Blob) => `blob:${blob.size}`), revokeObjectURL: vi.fn() }))
  onTestFinished(() => {
    list.mockRestore()
    download.mockRestore()
    useAttention.setState({ items: null, error: undefined })
    useAnswerRefusals.setState({}, true)
    answeredHere.clear()
    useSentAnswers.setState({}, true)
    useBatches.setState({}, true)
    useAsks.setState({}, true)
    useBusy.setState({}, true)
    useExpired.setState({}, true)
  })
  render(<AppShell />)
  return { list }
}

/** Puts items on the page as a list read would: a read already in flight finds the same items, so it cannot put older ones back. */
const relist = (items: AttentionItem[]) => {
  vi.mocked(api.attentionList).mockResolvedValue({ items })
  act(() => useAttention.setState({ items }))
}

/** The zoomed area's size, as a browser lays it out; every other element measures nothing. */
const zoomArea = (width: number, height: number) => {
  const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    return (this.getAttribute('aria-label')?.endsWith('picture, zoomed') ? { width, height } : { width: 0, height: 0 }) as DOMRect
  })
  onTestFinished(() => rect.mockRestore())
}
const sizedChart: AttentionQuestion = { ...chart, options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map((p) => ({ ...p, width: 880, height: 480 })) })) }

/** Resize observers that fire when a test says an element changed size; jsdom lays nothing out. */
const resizes = () => {
  const watched: { callback: ResizeObserverCallback; targets: Element[] }[] = []
  const stub = globalThis.ResizeObserver
  globalThis.ResizeObserver = class {
    targets: Element[] = []
    constructor(callback: ResizeObserverCallback) {
      watched.push({ callback, targets: this.targets })
    }
    observe(target: Element) {
      this.targets.push(target)
    }
    unobserve() {}
    disconnect() {
      this.targets.length = 0
    }
  } as unknown as typeof ResizeObserver
  onTestFinished(() => {
    globalThis.ResizeObserver = stub
  })
  return (el: Element) => act(() => watched.filter((w) => w.targets.includes(el)).forEach((w) => w.callback([], {} as ResizeObserver)))
}

const picturesRequest = () => {
  const spy = vi.spyOn(api, 'questionPicturesRequest')
  onTestFinished(() => spy.mockRestore())
  return spy
}
const answer = () => {
  const spy = vi.spyOn(api, 'questionAnswer')
  onTestFinished(() => spy.mockRestore())
  return spy
}

/** The list a read returns once an answer was sent; a read before it, as Confirm's own, still finds what the page shows. */
const listAfterAnswer = (next: { items: AttentionItem[]; defaulted?: AttentionItem[] }) => {
  const sent = vi.mocked(api.questionAnswer).mock.calls.length
  const { items, defaulted } = useAttention.getState()
  const before = { items: items ?? [], defaulted }
  vi.mocked(api.attentionList).mockImplementation(async () => (vi.mocked(api.questionAnswer).mock.calls.length > sent ? next : before))
}

async function openChart() {
  await showNeedsYou(all, 'q-chart')
  return within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
}

describe('Focus in Needs you', () => {
  it('lists a session\'s decisions as one group, the blocker first, beside its plain questions and a permission it also waits on', async () => {
    await showNeedsYou(all)
    const cards = within(await screen.findByRole('list', { name: 'Needs you' }))
    const group = within(cards.getByRole('group', { name: 'Decisions for session run_a' }))
    expect(group.getByText('Blocks work')).toBeDefined()
    expect(group.getByText('Which day starts the week?')).toBeDefined()
    expect(group.getByText('Only you can answer')).toBeDefined()
    expect(group.getByRole('button', { name: `Review ${chart.text}` })).toBeDefined()
    expect(group.getByText('3 options / 6 pictures')).toBeDefined()
    expect(group.getByRole('button', { name: `Review ${paused.text}` })).toBeDefined()
    expect(cards.getByRole('group', { name: 'session run_b: Merge #12 now?' })).toBeDefined()
    expect(cards.getAllByRole('group', { name: /session run_a/ })).toHaveLength(2)

    fireEvent.click(group.getByRole('button', { name: 'Review blocker' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { question: 'q-week' } })
  })

  it('shows the pick\'s pictures, and choosing an option or a size sends nothing', async () => {
    const send = answer()
    const view = await openChart()
    expect(view.getByText('Agent picks B')).toBeDefined()
    expect(view.getByText('2 of 3')).toBeDefined()
    const options = within(view.getByRole('radiogroup', { name: `Options for ${chart.text}` }))
    expect(options.getAllByRole('radio').map((radio) => radio.getAttribute('aria-label'))).toEqual(['A, Daily bars', 'B, Hourly map', 'C, Trend line'])
    expect(options.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('true')
    expect(await view.findByRole('img', { name: 'B, Hourly map, Desktop, picture 1 of 1' })).toBeDefined()

    fireEvent.click(options.getByRole('radio', { name: 'C, Trend line' }))
    const sizes = within(view.getByRole('radiogroup', { name: 'Picture size' }))
    fireEvent.click(sizes.getByRole('radio', { name: 'Phone' }))
    expect(await view.findByRole('img', { name: 'C, Trend line, Phone, picture 1 of 1' })).toBeDefined()
    fireEvent.click(sizes.getByRole('radio', { name: 'Compare desktop and phone' }))
    expect(await view.findByRole('img', { name: 'C, Trend line, Desktop, picture 1 of 1' })).toBeDefined()
    expect(view.getByRole('img', { name: 'C, Trend line, Phone, picture 1 of 1' })).toBeDefined()
    expect(view.getAllByText(/^Default A \(Daily bars\) at .+$/)).toHaveLength(2)
    expect(send).not.toHaveBeenCalled()
  })

  it('confirms the chosen option with the version shown, then shows the receipt on the group', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm C/ }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('q-chart', { option_id: 'c' }, { version: 2, idempotency_key: expect.any(String) }))
    await waitFor(() => expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} }))
    expect(await screen.findByText('Answer sent to the session')).toBeDefined()
  })

  it('retries a failed answer under the same key, and shows the server\'s words', async () => {
    const send = answer().mockRejectedValueOnce(new Error('session is not running')).mockResolvedValue({ state: 'answered' })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('Could not send your answer')).toBeDefined()
    expect(view.getByText('session is not running')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    expect(send.mock.calls[1][2]!.idempotency_key).toBe(send.mock.calls[0][2]!.idempotency_key)
  })

  it('asks for a fresh choice when the decision changed, and says when it was answered elsewhere', async () => {
    const send = answer()
      .mockRejectedValueOnce(new ApiError(200, 'question q-chart is at version 3', -32003, { reason: 'version_changed' }))
      .mockRejectedValueOnce(new ApiError(200, 'question q-chart is already answered', -32003, { reason: 'already_answered' }))
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('This decision changed. Review it again.')).toBeDefined()
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('false')
    expect(view.getByRole('button', { name: 'Choose an option or answer in words.' })).toHaveProperty('disabled', true)

    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm A/ }))
    expect(await view.findByText('This decision was answered elsewhere.')).toBeDefined()
    expect(view.queryByRole('button', { name: /Confirm/ })).toBeNull()
    expect(send).toHaveBeenCalledTimes(2)
    fireEvent.click(view.getByRole('button', { name: 'View answer' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { tab: 'history' } })
  })

  it('clears the choice when the asker replaces the decision while it is open, and names new pictures only when they are new', async () => {
    const view = await openChart()
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('true')
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', { ...chart, version: 3, text: chart.text }) : item)))
    expect(await view.findByText('This decision changed. Review it again.')).toBeDefined()
    expect(view.queryByText('New pictures are ready. Review them before confirming.')).toBeNull()
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('false')

    fireEvent.click(view.getByRole('radio', { name: 'B, Hourly map' }))
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', repictured(4)) : item)))
    expect(await view.findByText('New pictures are ready. Review them before confirming.')).toBeDefined()
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('false')
  })

  it('keeps words a person started while they look at another decision, and sends them with the version', async () => {
    const send = answer().mockResolvedValue({ state: 'answered' })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B\'s layout with A\'s headline.' } })
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(await screen.findByRole('button', { name: `Review ${chart.text}` }))
    const again = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(again.getByRole('button', { name: 'Answer in words' }))
    expect(again.getByRole('textbox', { name: 'Answer to session run_a' })).toHaveProperty('value', 'Use B\'s layout with A\'s headline.')
    fireEvent.click(again.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('q-chart', { text: 'Use B\'s layout with A\'s headline.' }, { version: 2, idempotency_key: expect.any(String) }))
  })

  it('keeps Send answer off with an empty box and says why beside it when sent, never under the box', async () => {
    const send = answer()
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    const sendButton = view.getByRole('button', { name: 'Send answer' })
    const field = view.getByRole('textbox', { name: 'Answer to session run_a' })
    expect(sendButton.getAttribute('aria-disabled')).toBe('true')
    expect(document.getElementById(sendButton.getAttribute('aria-describedby')!)!.textContent).toBe('Enter an answer before sending.')
    expect(view.queryByRole('alert')).toBeNull()
    fireEvent.change(field, { target: { value: '   ' } })
    fireEvent.keyDown(field, { key: 'Enter', ctrlKey: true })
    expect(send).not.toHaveBeenCalled()
    expect(view.getByRole('alert').textContent).toBe('Enter an answer before sending.')
    expect(view.getByRole('alert').parentElement).toBe(sendButton.parentElement)
    fireEvent.change(field, { target: { value: '' } })
    expect(view.queryByRole('alert')).toBeNull()
    fireEvent.click(sendButton)
    expect(send).not.toHaveBeenCalled()
    expect(view.getByRole('alert').textContent).toBe('Enter an answer before sending.')
    fireEvent.change(field, { target: { value: 'Use B.' } })
    expect(view.queryByRole('alert')).toBeNull()
    expect(view.getByRole('button', { name: 'Send answer' }).getAttribute('aria-disabled')).toBeNull()
    expect(view.getByRole('button', { name: 'Send answer' }).getAttribute('aria-describedby')).toBeNull()
  })

  it('shows any other refusal in the server\'s words, keeps the answers, and moves focus to it', async () => {
    const send = answer().mockRejectedValueOnce(new ApiError(200, 'question q-chart: the session withdrew it', -32003))
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    const alert = await view.findByRole('alert')
    expect(within(alert).getByText('Could not send your answer')).toBeDefined()
    expect(within(alert).getByText('question q-chart: the session withdrew it')).toBeDefined()
    expect(document.activeElement).toBe(alert)
    expect(view.queryByText('This decision was answered elsewhere.')).toBeNull()
    expect(view.getByRole('button', { name: /Confirm B/ })).toBeDefined()
    expect(send).toHaveBeenCalledTimes(1)
  })

  it('falls back from Compare when the chosen option has one size, and captions the two shown pictures once', async () => {
    const second = { ...picture('a', 'desktop'), artifact_id: 'art-a-desktop-2', caption: 'a second desktop', revision: '0c1d2e3f' }
    const mixed: AttentionQuestion = {
      ...chart,
      options: [
        { id: 'a', label: 'Daily bars', pictures: [picture('a', 'desktop'), second, { ...picture('a', 'phone'), revision: '99887766' }] },
        { id: 'b', label: 'Hourly map', pictures: [picture('b', 'desktop'), picture('b', 'phone')] },
        { id: 'c', label: 'Trend line', pictures: [picture('c', 'desktop')] },
      ],
    }
    await showNeedsYou([ask('run_a', mixed)], 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    fireEvent.click(view.getByRole('radio', { name: 'Compare desktop and phone' }))
    fireEvent.click(view.getByRole('button', { name: 'Next picture' }))
    expect(view.getAllByText('A, Daily bars')).toHaveLength(1)
    expect(view.getByText('Desktop: a second desktop. Phone: a at phone size')).toBeDefined()
    expect(view.getByText('0c1d2e3').closest('span')?.parentElement?.textContent).toMatch(/^Desktop/)
    expect(view.getByText('9988776').closest('span')?.parentElement?.textContent).toMatch(/^Phone/)

    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    expect(await view.findByRole('img', { name: 'C, Trend line, Desktop, picture 1 of 1' })).toBeDefined()
    expect(view.getByRole('radio', { name: 'Desktop' }).getAttribute('aria-checked')).toBe('true')
    expect(view.getByRole('radio', { name: 'Compare desktop and phone' })).toHaveProperty('disabled', true)
  })

  it('fits each frame to its picture\'s shape and centres it', async () => {
    const sized = (id: string): QuestionOption => ({
      id, label: id, pictures: [{ ...picture(id, 'desktop'), width: 1440, height: 900 }, { ...picture(id, 'phone'), width: 390, height: 844 }],
    })
    await showNeedsYou([ask('run_a', { ...chart, options: [sized('a'), sized('b')] })], 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    const frame = (await view.findByRole('img', { name: /Desktop, picture 1 of 1/ })).closest<HTMLElement>('.rounded-panel')!
    expect(frame.style.aspectRatio).toBe('1440 / 900')
    expect(frame.style.width).toBe('min(100%, 1.6 * min(24rem, 55dvh))')
    expect(frame.className).toContain('mx-auto')
    fireEvent.click(view.getByRole('radio', { name: 'Phone' }))
    const phone = (await view.findByRole('img', { name: /Phone, picture 1 of 1/ })).closest<HTMLElement>('.rounded-panel')!
    expect(phone.style.width).toMatch(/^min\(100%, 0\.46\d* \* min\(28rem, 38dvh\)\)$/)
  })

  it('sends without crypto.randomUUID, as on a phone over plain http', async () => {
    vi.stubGlobal('crypto', { getRandomValues: crypto.getRandomValues.bind(crypto) })
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm C/ }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('q-chart', { option_id: 'c' }, { version: 2, idempotency_key: expect.stringMatching(/^answer-/) }))
  })

  it('sends a different answer to a decision that took its default through Focus, as a late answer', async () => {
    const send = answer().mockResolvedValue({ state: 'answered_late', version: 2 })
    const late = { ...ask('run_a', { ...chart, state: 'defaulted', answers: true }), since: '2026-12-04T16:00:00Z' }
    await showNeedsYou([])
    vi.mocked(api.attentionList).mockResolvedValue({ items: [], defaulted: [late] })
    await act(() => refreshAttention())
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Optional' }), { button: 0 })
    const card = within(await screen.findByRole('group', { name: `session run_a: ${chart.text}` }))
    fireEvent.click(card.getByRole('button', { name: 'Send a different answer' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { question: 'q-chart' } })
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    expect(view.getByText('A (Daily bars)')).toBeDefined()
    expect(view.queryByText(/^Default at/)).toBeNull()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }))
  })

  it('offers a follow-up or Dismiss when the session ended with nothing to read the answer', async () => {
    const send = answer()
    const dismiss = vi.spyOn(api, 'questionDismiss').mockResolvedValue({ state: 'dismissed' })
    onTestFinished(() => dismiss.mockRestore())
    const launch = vi.fn()
    await showNeedsYou([ask('run_a', { ...chart, ended: true })], 'q-chart')
    useStore.setState({ openLaunchWithTask: launch })
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    expect(view.getByText('The session ended: nothing reads an answer now. Launch a follow-up session with your answer, or dismiss the question.')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: /Follow up: B/ }))
    expect(launch).toHaveBeenCalledWith(expect.stringContaining('My answer: option b, "Hourly map"'), undefined, { question: 'q-chart', workspace: workspace.id })
    fireEvent.click(view.getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(dismiss).toHaveBeenCalledWith('q-chart'))
    expect(send).not.toHaveBeenCalled()
  })

  it('says an answer to an ended child session goes to its parent', async () => {
    answer().mockResolvedValue({ state: 'answered', version: 2 })
    await showNeedsYou([ask('run_a', { ...chart, ended: true, to_parent: true })], 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    expect(view.getByText('The session ended: your answer goes to its parent session.')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await screen.findByText('Answer sent to the parent session')).toBeDefined()
  })

  it('keeps a refusal on the page after its decision leaves the list', async () => {
    answer().mockRejectedValue(new ApiError(200, 'run_a is controlled by another member', -32003, { reason: 'control_held' }))
    const view = await openChart()
    listAfterAnswer({ items: all.filter((item) => item.question?.id !== 'q-chart') })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    const refusal = (await screen.findByText('Your answer to session run_a')).closest('[role=alert]') as HTMLElement
    expect(within(refusal).getByText('run_a is controlled by another member')).toBeDefined()
  })

  it('retries under the same key after the person looked at another decision', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered' })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('connection reset')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: '1 blocking' }))
    act(() => useStore.getState().navigate('needs-you', { question: 'q-chart' }))
    const again = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(again.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    expect(send.mock.calls[1][2]!.idempotency_key).toBe(send.mock.calls[0][2]!.idempotency_key)
  })

  it('stays on the decision the person moved to when an earlier answer lands', async () => {
    let land = (_: { state: string }) => {}
    answer().mockReturnValue(new Promise((resolve) => (land = resolve)))
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    fireEvent.click(view.getByRole('button', { name: '1 blocking' }))
    await act(async () => land({ state: 'answered' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { question: 'q-week' } })
    fireEvent.click(screen.getByRole('button', { name: 'Back to session run_a' }))
    expect(await screen.findByText('Answer sent to the session')).toBeDefined()
  })

  it('keeps words typed on a plain question while a decision is open', async () => {
    await showNeedsYou(all)
    const plainCard = within(await screen.findByRole('group', { name: 'session run_b: Merge #12 now?' }))
    fireEvent.change(plainCard.getByRole('textbox', { name: 'Answer to session run_b' }), { target: { value: 'After the release.' } })
    fireEvent.click(screen.getByRole('button', { name: `Review ${chart.text}` }))
    fireEvent.click(await screen.findByRole('button', { name: 'Back to session run_a' }))
    expect(within(await screen.findByRole('group', { name: 'session run_b: Merge #12 now?' })).getByRole('textbox', { name: 'Answer to session run_b' })).toHaveProperty('value', 'After the release.')
  })

  it('ignores only the selected question in a group and keeps its sibling waiting', async () => {
    await showNeedsYou([ask('run_a', chart), ask('run_a', weekStart)])
    fireEvent.click(await screen.findByRole('button', { name: `Ignore: ${weekStart.text}` }))
    expect(screen.getByRole('tab', { name: 'Waiting 1' })).toBeDefined()
    expect(screen.getByText(chart.text)).toBeDefined()
    expect(screen.queryByRole('button', { name: `Ignore: ${weekStart.text}` })).toBeNull()
    fireEvent.mouseDown(screen.getByRole('tab', { name: /^Ignored/ }), { button: 0 })
    fireEvent.click(await screen.findByRole('button', { name: `Restore: ${weekStart.text}` }))
    expect(screen.getByRole('tab', { name: 'Waiting 2' })).toBeDefined()
  })

  it('counts Needs you as seen only once its list shows', async () => {
    await showNeedsYou(all, 'q-chart')
    vi.mocked(api.attentionList).mockResolvedValue({ items: all, read_at: '2026-12-04T15:00:00Z' })
    await act(() => refreshAttention())
    await screen.findByRole('region', { name: `Review ${chart.text}` })
    const seen = () => Object.keys(localStorage).some((key) => key.startsWith('cloudfield.needs-you.looked.') && localStorage.getItem(key) === '2026-12-04T15:00:00Z')
    expect(seen()).toBe(false)
    act(() => useStore.getState().navigate('needs-you', {}))
    await waitFor(() => expect(seen()).toBe(true))
  })

  it('moves among options with Home and End', async () => {
    const view = await openChart()
    const options = within(view.getByRole('radiogroup', { name: `Options for ${chart.text}` }))
    fireEvent.keyDown(options.getByRole('radio', { name: 'B, Hourly map' }), { key: 'End' })
    expect(options.getByRole('radio', { name: 'C, Trend line' }).getAttribute('aria-checked')).toBe('true')
    fireEvent.keyDown(options.getByRole('radio', { name: 'C, Trend line' }), { key: 'Home' })
    expect(options.getByRole('radio', { name: 'A, Daily bars' }).getAttribute('aria-checked')).toBe('true')
  })

  it('shows a failed read of the list above an open decision', async () => {
    await openChart()
    act(() => useAttention.setState({ error: 'attention.list: no answer in 15s' }))
    const alert = within(screen.getByRole('region', { name: `Review ${chart.text}` }).parentElement!).getByText('Could not read what needs you').closest('[role=alert]') as HTMLElement
    expect(within(alert).getByRole('button', { name: 'Retry' })).toBeDefined()
    expect(screen.getByRole('region', { name: `Review ${chart.text}` })).toBeDefined()
  })

  it('flags words written against pictures that were replaced while the person looked elsewhere', async () => {
    await openChart()
    fireEvent.click(screen.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B.' } })
    fireEvent.click(screen.getByRole('button', { name: 'Back to session run_a' }))
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', repictured(3)) : item)) })
    await act(() => refreshAttention())
    fireEvent.click(await screen.findByRole('button', { name: `Review ${chart.text}` }))
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    expect(view.getByText('New pictures are ready. Review them before confirming.')).toBeDefined()
  })
})

describe('Focus names, sizes and links', () => {
  it('opens at a size the pick has, names an option without pictures, and says why Compare is off', async () => {
    const sizes: AttentionQuestion = {
      ...chart,
      options: [
        { id: 'a', label: 'Daily bars', pictures: [picture('a', 'desktop')] },
        { id: 'b', label: 'Hourly map', pictures: [picture('b', 'phone')] },
        { id: 'c', label: 'Trend line' },
      ],
    }
    await showNeedsYou([ask('run_a', sizes)], 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    expect(await view.findByRole('img', { name: 'B, Hourly map, Phone, picture 1 of 1' })).toBeDefined()
    expect(view.queryByText('No desktop picture.')).toBeNull()
    expect(view.getByText('Compare needs both a desktop and a phone picture.')).toBeDefined()
    expect(view.getByText('Selected B, Hourly map.')).toBeDefined()
    expect(view.getByText('Showing Phone, picture 1 of 1.')).toBeDefined()
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    expect(view.getByText('No picture for this option.')).toBeDefined()
    expect(view.getByText('Selected C, Trend line.')).toBeDefined()
  })

  it('reads a picture with its description and caption, and says when access to it was refused', async () => {
    const guarded: AttentionQuestion = {
      ...chart,
      options: chart.options!.map((option) => (option.id === 'c' ? { ...option, pictures: [picture('c', 'desktop'), { ...picture('c', 'phone'), artifact_id: 'art-c-guarded' }] } : option)),
    }
    await showNeedsYou([ask('run_a', guarded)], 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    const shown = await view.findByRole('img', { name: 'B, Hourly map, Desktop, picture 1 of 1' })
    expect(document.getElementById(shown.getAttribute('aria-describedby')!)!.textContent).toBe('b chart, desktop. b at desktop size')
    vi.mocked(api.devArtifactDownload).mockRejectedValue(new ApiError(200, 'run_a: you may not read its captures', -32001))
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    fireEvent.click(view.getByRole('radio', { name: 'Phone' }))
    expect(await view.findByText('You can’t view this picture.')).toBeDefined()
    expect(view.getByText('run_a: you may not read its captures')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('names the back and blocker buttons by what they show', async () => {
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: '1 blocking' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { question: 'q-week' } })
    fireEvent.click(await screen.findByRole('button', { name: 'Back to session run_a' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} })
  })

  it('shows the receipt only to the group it was sent from, not a later group under the same id', async () => {
    answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await screen.findByText('Answer sent to the session')).toBeDefined()
    const later = ask('run_a', { ...paused, id: 'q-later', text: 'Show weekends?' })
    relist([later])
    expect(await screen.findByRole('button', { name: 'Review Show weekends?' })).toBeDefined()
    expect(screen.queryByText('Answer sent to the session')).toBeNull()
  })

  it('says while a linked decision loads, when it could not be read, and when it no longer waits', async () => {
    await showNeedsYou(all, 'q-gone')
    expect(await screen.findByText('This decision is no longer waiting for an answer.')).toBeDefined()

    act(() => useAttention.setState({ items: null, error: undefined }))
    expect(await screen.findByText('Loading decisions…')).toBeDefined()
    act(() => useAttention.setState({ items: null, error: 'attention.list: no answer in 15s' }))
    const failed = (await screen.findByText('Could not load this decision')).closest('[role=alert]') as HTMLElement
    expect(within(failed).getByText('attention.list: no answer in 15s')).toBeDefined()
    expect(within(failed).getByRole('button', { name: 'Retry' })).toBeDefined()
  })

  it('does not call a question answered on its own card closed, but does one that closed elsewhere while listed', async () => {
    answer().mockResolvedValue({ state: 'answered' })
    const { list } = await showNeedsYou(all, 'q-plain')
    const card = within(await screen.findByRole('group', { name: 'session run_b: Merge #12 now?' }))
    list.mockResolvedValue({ items: all.filter((item) => item.question?.id !== 'q-plain') })
    fireEvent.click(card.getByRole('button', { name: 'Answer: Merge now' }))
    await waitFor(() => expect(screen.queryByRole('group', { name: 'session run_b: Merge #12 now?' })).toBeNull())
    expect(screen.queryByText('This decision is no longer waiting for an answer.')).toBeNull()

    act(() => useStore.getState().navigate('needs-you', { question: 'q-paused' }))
    await screen.findByRole('region', { name: `Review ${paused.text}` })
    relist(all.filter((item) => item.question?.id !== 'q-paused'))
    expect(await screen.findByText('This decision is no longer waiting for an answer.')).toBeDefined()
  })
})

describe('Focus round 2 scenarios', () => {
  it('wrong version on Retry: a reset answer to v2 cannot be resent once v3 replaced the pictures', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 3 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', repictured(3)) : item)))
    expect(await view.findByText('New pictures are ready. Review them before confirming.')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(view.getByRole('button', { name: 'Choose an option or answer in words.' })).toHaveProperty('disabled', true)
    fireEvent.click(view.getByRole('radio', { name: 'B, Hourly map' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    const first = send.mock.calls[0][2]!.idempotency_key
    expect(send.mock.calls[0]).toEqual(['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: first }])
    expect(send.mock.calls[1]).toEqual(['q-chart', { option_id: 'b' }, { version: 3, idempotency_key: expect.not.stringMatching(new RegExp(`^${first}$`)) }])
  })

  it('retry after Dismiss can answer: Retry after a failed dismissal dismisses again and never answers', async () => {
    const send = answer().mockRejectedValue(new Error('connection reset'))
    const dismiss = vi.spyOn(api, 'questionDismiss').mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'dismissed' })
    onTestFinished(() => dismiss.mockRestore())
    await showNeedsYou([ask('run_a', { ...chart, ended: true, to_parent: true })], 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(dismiss).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(view.getByRole('button', { name: 'Retry dismissal' }).getAttribute('aria-disabled')).toBeNull())
    fireEvent.click(view.getByRole('button', { name: 'Retry dismissal' }))
    await waitFor(() => expect(dismiss).toHaveBeenCalledTimes(2))
    expect(dismiss.mock.calls).toEqual([['q-chart'], ['q-chart']])
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('a draft can lose its warning unseen: words written against v2 stay flagged after v3 arrives while the person is away', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 3 })
    await openChart()
    fireEvent.click(screen.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B.' } })
    act(() => useStore.getState().navigate('board', {}))
    const replaced = all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', repictured(3)) : item))
    relist(replaced)
    await act(async () => {})
    act(() => useStore.getState().navigate('needs-you', { question: 'q-chart' }))
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    const form = within(view.getByRole('textbox', { name: 'Answer to session run_a' }).closest('form')!)
    expect(form.getByText('New pictures are ready. Review them before confirming.')).toBeDefined()
    fireEvent.click(form.getByRole('button', { name: 'Send answer' }))
    fireEvent.change(form.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B, as now shown.' } })
    expect(form.getByText('New pictures are ready. Review them before confirming.')).toBeDefined()
    fireEvent.click(form.getByRole('button', { name: 'Send answer' }))
    expect(send).not.toHaveBeenCalled()
    fireEvent.click(form.getByRole('button', { name: 'View new pictures' }))
    expect(await view.findByRole('img', { name: 'B, Hourly map, Desktop, picture 1 of 1' })).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls[0]).toEqual(['q-chart', { text: 'Use B, as now shown.' }, { version: 3, idempotency_key: expect.any(String) }])
  })

  it('a default can consume the only late answer: the default stays viewable but cannot be confirmed late', async () => {
    const send = answer()
    const late = { ...ask('run_a', { ...chart, pick: 'a', state: 'defaulted', answers: true }), since: '2026-12-04T16:00:00Z' }
    await showNeedsYou([])
    vi.mocked(api.attentionList).mockResolvedValue({ items: [], defaulted: [late] })
    await act(() => refreshAttention())
    act(() => useStore.getState().navigate('needs-you', { question: 'q-chart' }))
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    expect(view.getByRole('button', { name: 'Choose an option or answer in words.' })).toHaveProperty('disabled', true)
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    expect(await view.findByRole('img', { name: 'A, Daily bars, Desktop, picture 1 of 1' })).toBeDefined()
    expect(view.getByRole('button', { name: 'Choose an option or answer in words.' })).toHaveProperty('disabled', true)
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    expect(view.getByRole('button', { name: /Confirm C/ })).toHaveProperty('disabled', false)
    expect(send).not.toHaveBeenCalled()
  })

  it('a default can consume the only late answer: a decision that defaults while open stops confirming the default', async () => {
    const view = await openChart()
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    expect(view.getByRole('button', { name: /Confirm A/ })).toHaveProperty('disabled', false)
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', { ...chart, state: 'defaulted', answers: true }) : item)))
    expect(await view.findByRole('button', { name: 'Choose an option or answer in words.' })).toHaveProperty('disabled', true)
  })

  it('hidden Waiting list still counts as read: Past questions does not mark Needs you seen', async () => {
    vi.spyOn(api, 'questionHistory').mockResolvedValue({ items: [] })
    await showNeedsYou(all, 'q-chart')
    vi.mocked(api.attentionList).mockResolvedValue({ items: all, read_at: '2026-12-04T15:00:00Z' })
    await act(() => refreshAttention())
    const seen = () => Object.keys(localStorage).some((key) => key.startsWith('cloudfield.needs-you.looked.') && localStorage.getItem(key) === '2026-12-04T15:00:00Z')
    act(() => useStore.getState().navigate('needs-you', { tab: 'history' }))
    await screen.findByRole('tabpanel', { name: 'Past questions' })
    expect(seen()).toBe(false)
    act(() => useStore.getState().navigate('needs-you', {}))
    await waitFor(() => expect(seen()).toBe(true))
  })

  it('keeps one send per question in flight: a reopened decision stays Sending and sends nothing more until it lands', async () => {
    let land = (_: { state: 'answered'; version: number }) => {}
    const send = answer().mockReturnValueOnce(new Promise((resolve) => (land = resolve)))
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(await screen.findByRole('button', { name: `Review ${chart.text}` }))
    const again = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(again.getByRole('button', { name: 'Sending…' }))
    fireEvent.click(again.getByRole('button', { name: 'Answer in words' }))
    expect(again.queryByRole('textbox')).toBeNull()
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.filter((item) => item.question?.id !== 'q-chart') })
    await act(async () => land({ state: 'answered', version: 2 }))
    expect(await screen.findByText('Answer sent to the session')).toBeDefined()
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('keeps View answer on the refusal that outlives an answered-elsewhere decision', async () => {
    answer().mockRejectedValue(new ApiError(200, 'question q-chart is already answered', -32003, { reason: 'already_answered' }))
    const view = await openChart()
    listAfterAnswer({ items: all.filter((item) => item.question?.id !== 'q-chart') })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    const alert = (await screen.findByText('Your answer to session run_a')).closest('[role=alert]') as HTMLElement
    expect(within(alert).getByText('This decision was answered elsewhere.')).toBeDefined()
    fireEvent.click(within(alert).getByRole('button', { name: 'View answer' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { tab: 'history' } })
  })

  it('offers no Retry after the server refused an answer outright', async () => {
    answer().mockRejectedValue(new ApiError(200, 'text is longer than 4000 bytes', -32602))
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('text is longer than 4000 bytes')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('hides Retry once the person edits the words that failed, and sends the edit under its own key', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B.' } })
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use C.' } })
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    const first = send.mock.calls[0][2]!.idempotency_key
    expect(send.mock.calls[0]).toEqual(['q-chart', { text: 'Use B.' }, { version: 2, idempotency_key: first }])
    expect(send.mock.calls[1]).toEqual(['q-chart', { text: 'Use C.' }, { version: 2, idempotency_key: expect.not.stringMatching(new RegExp(`^${first}$`)) }])
  })

  it('shows a late answer sent from Focus on its went-ahead card, which then offers no second one', async () => {
    answer().mockResolvedValue({ state: 'answered_late', version: 2 })
    const late = { ...ask('run_a', { ...chart, state: 'defaulted', answers: true }), since: '2026-12-04T16:00:00Z' }
    await showNeedsYou([])
    vi.mocked(api.attentionList).mockResolvedValue({ items: [], defaulted: [late] })
    await act(() => refreshAttention())
    act(() => useStore.getState().navigate('needs-you', { question: 'q-chart' }))
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    vi.mocked(api.attentionList).mockRejectedValue(new Error('connection reset'))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    const card = within(await screen.findByRole('group', { name: `session run_a: ${chart.text}` }))
    expect(card.getByText('Sent: the session reads it after its default')).toBeDefined()
    expect(card.queryByRole('button', { name: 'Send a different answer' })).toBeNull()
  })
})

describe('No payload chosen under one version or operation is sent under another', () => {
  const replace = (q: AttentionQuestion) => relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', q) : item)))
  const reopen = async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(await screen.findByRole('button', { name: `Review ${chart.text}` }))
    return within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
  }
  const writeWords = (view: ReturnType<typeof within>, text: string) => {
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: text } })
  }

  it('Confirm: an option chosen under v2 is cleared when v3 arrives while open', async () => {
    const send = answer()
    const view = await openChart()
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    replace({ ...chart, version: 3 })
    expect(await view.findByRole('button', { name: 'Choose an option or answer in words.' })).toHaveProperty('disabled', true)
    expect(view.getByRole('radio', { name: 'C, Trend line' }).getAttribute('aria-checked')).toBe('false')
    expect(send).not.toHaveBeenCalled()
  })

  it('Confirm: an option chosen under v2 is not restored when the person returns to v3', async () => {
    const view = await openChart()
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    replace(repictured(3))
    const again = await reopen()
    expect(again.getByRole('radio', { name: 'C, Trend line' }).getAttribute('aria-checked')).toBe('false')
  })

  it('Retry: an option that failed under v2 cannot be resent after the person returns to v3', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 3 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', repictured(3)) : item)) })
    replace(repictured(3))
    const again = await reopen()
    fireEvent.click(again.getByRole('radio', { name: 'B, Hourly map' }))
    expect(again.queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(again.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    const first = send.mock.calls[0][2]!.idempotency_key
    expect(send.mock.calls[0]).toEqual(['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: first }])
    expect(send.mock.calls[1]).toEqual(['q-chart', { option_id: 'b' }, { version: 3, idempotency_key: expect.not.stringMatching(new RegExp(`^${first}$`)) }])
  })

  it('Retry: there is none after the server says the version changed', async () => {
    answer().mockRejectedValue(new ApiError(200, 'question q-chart is at version 3', -32003, { reason: 'version_changed', version: 3 }))
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('This decision changed. Review it again.')).toBeDefined()
    fireEvent.click(view.getByRole('radio', { name: 'B, Hourly map' }))
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('Retry and Send answer: words that failed under v2 are held when v3 arrives while the words are open', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset'))
    const view = await openChart()
    writeWords(view, 'Use B.')
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    replace(repictured(3))
    const form = within(view.getByRole('textbox', { name: 'Answer to session run_a' }).closest('form')!)
    expect(await form.findByText('New pictures are ready. Review them before confirming.')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(form.getByRole('button', { name: 'Send answer' }))
    fireEvent.keyDown(form.getByRole('textbox', { name: 'Answer to session run_a' }), { key: 'Enter', ctrlKey: true })
    expect(send).toHaveBeenCalledTimes(1)
  })

  it('Send answer: words written under v2 and sent by keyboard after v3 arrives are held', async () => {
    const send = answer()
    const view = await openChart()
    writeWords(view, 'Use B.')
    replace({ ...chart, version: 3 })
    const form = within(view.getByRole('textbox', { name: 'Answer to session run_a' }).closest('form')!)
    expect(await form.findByText('This decision changed. Review it again.')).toBeDefined()
    fireEvent.keyDown(form.getByRole('textbox', { name: 'Answer to session run_a' }), { key: 'Enter', metaKey: true })
    expect(send).not.toHaveBeenCalled()
  })

  it('Send answer: after the notice shows the new pictures, the same words go with v3', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 3 })
    const view = await openChart()
    writeWords(view, 'Use B.')
    replace(repictured(3))
    fireEvent.click(await view.findByRole('button', { name: 'View new pictures' }))
    expect(view.queryByRole('textbox', { name: 'Answer to session run_a' })).toBeNull()
    expect(await view.findByRole('img', { name: 'B, Hourly map, Desktop, picture 1 of 1' })).toBeDefined()
    expect(send).not.toHaveBeenCalled()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls[0]).toEqual(['q-chart', { text: 'Use B.' }, { version: 3, idempotency_key: expect.any(String) }])
  })

  it('Retry: after an option and then words fail, Retry resends the words, as they failed', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    writeWords(view, 'Use C.')
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    fireEvent.click(await view.findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(3))
    expect(send.mock.calls[2][1]).toEqual({ text: 'Use C.' })
    expect(send.mock.calls[2][2]).toEqual(send.mock.calls[1][2])
  })

  it('Retry: after words and then an option fail, Retry resends the option, as it failed', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    writeWords(view, 'Use C.')
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    fireEvent.click(await view.findByRole('button', { name: 'Cancel' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    fireEvent.click(await view.findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(3))
    expect(send.mock.calls[2][1]).toEqual({ option_id: 'b' })
    expect(send.mock.calls[2][2]).toEqual(send.mock.calls[1][2])
  })

  it('Retry: an option that failed is not resent once the person chose another', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(view.getByRole('button', { name: /Confirm C/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    const first = send.mock.calls[0][2]!.idempotency_key
    expect(send.mock.calls[0]).toEqual(['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: first }])
    expect(send.mock.calls[1]).toEqual(['q-chart', { option_id: 'c' }, { version: 2, idempotency_key: expect.not.stringMatching(new RegExp(`^${first}$`)) }])
  })

  it('Retry: an answer that failed is not sent once the session ended with nothing to read it, even after leaving', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset'))
    const launch = vi.fn()
    const view = await openChart()
    useStore.setState({ openLaunchWithTask: launch })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', { ...chart, ended: true }) : item)) })
    replace({ ...chart, ended: true })
    const again = await reopen()
    expect(await again.findByRole('button', { name: /Follow up: B/ })).toBeDefined()
    expect(again.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(launch).not.toHaveBeenCalled()
    fireEvent.click(again.getByRole('button', { name: /Follow up: B/ }))
    expect(launch).toHaveBeenCalledTimes(1)
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('Retry: an uncertain answer for the default cannot be resent in late mode, even while the default is selected', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset'))
    const view = await openChart()
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm A/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    replace({ ...chart, state: 'defaulted', answers: true })
    await waitFor(() => expect(view.queryByRole('button', { name: 'Retry' })).toBeNull())
    expect(screen.getByRole('region', { name: `Review ${chart.text}` })).toBeDefined()
    expect(view.getByRole('radio', { name: 'A, Daily bars' }).getAttribute('aria-checked')).toBe('true')
    expect(view.getByRole('button', { name: 'Choose an option or answer in words.' })).toHaveProperty('disabled', true)
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'a' }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('Retry: a dismissal that failed is not resent once Dismiss is no longer offered', async () => {
    const dismiss = vi.spyOn(api, 'questionDismiss').mockRejectedValue(new Error('connection reset'))
    onTestFinished(() => dismiss.mockRestore())
    await showNeedsYou([ask('run_a', { ...chart, ended: true })], 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('button', { name: 'Dismiss' }))
    expect(await view.findByRole('button', { name: 'Retry dismissal' })).toBeDefined()
    relist([ask('run_a', { ...chart, ended: true, state: 'defaulted', answers: false })])
    await waitFor(() => expect(view.queryByRole('button', { name: 'Retry dismissal' })).toBeNull())
    expect(screen.getByRole('region', { name: `Review ${chart.text}` })).toBeDefined()
    expect(dismiss).toHaveBeenCalledTimes(1)
  })
})

describe('Focus round 3 scenarios', () => {
  it('the same answer keeps its key while its fate is unknown, whatever was sent in between', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    fireEvent.click(await view.findByRole('radio', { name: 'C, Trend line' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm C/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    fireEvent.click(await view.findByRole('radio', { name: 'B, Hourly map' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(3))
    const [b, c] = [send.mock.calls[0][2]!.idempotency_key, send.mock.calls[1][2]!.idempotency_key]
    expect(c).not.toBe(b)
    expect(send.mock.calls).toEqual([
      ['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: b }],
      ['q-chart', { option_id: 'c' }, { version: 2, idempotency_key: c }],
      ['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: b }],
    ])
  })

  it('a gateway failure without an RPC code leaves the answer uncertain: Retry and Confirm reuse its key', async () => {
    const send = answer()
      .mockRejectedValueOnce(new ApiError(504, 'Gateway Timeout'))
      .mockRejectedValueOnce(new ApiError(504, 'Gateway Timeout'))
      .mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    fireEvent.click(await view.findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(view.getByRole('button', { name: /Confirm B/ }).getAttribute('aria-disabled')).toBeNull())
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(3))
    const key = send.mock.calls[0][2]!.idempotency_key
    expect(send.mock.calls).toEqual([0, 1, 2].map(() => ['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: key }]))
  })

  it('a refusal the server gave settles the key: the same answer sent again gets a new one', async () => {
    const send = answer().mockRejectedValueOnce(new ApiError(200, 'session run_a is busy', -32004)).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('session run_a is busy')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    expect(send.mock.calls[1][2]!.idempotency_key).not.toBe(send.mock.calls[0][2]!.idempotency_key)
  })

  it('words written under v2, edited by one character after v3 arrives, are not sent with v3', async () => {
    atViewport(390)
    const send = answer()
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B.' } })
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', repictured(3)) : item)))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B. ' } })
    fireEvent.keyDown(view.getByRole('textbox', { name: 'Answer to session run_a' }), { key: 'Enter', ctrlKey: true })
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    const form = within(view.getByRole('textbox', { name: 'Answer to session run_a' }).closest('form')!)
    expect(form.getByText('New pictures are ready. Review them before confirming.')).toBeDefined()
    expect(send).not.toHaveBeenCalled()
  })

  it('View new pictures shows a new picture at phone width before the kept words can go with v3', async () => {
    atViewport(390)
    const send = answer().mockResolvedValue({ state: 'answered', version: 3 })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B.' } })
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', repictured(3)) : item)))
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('false')
    fireEvent.click(await view.findByRole('button', { name: 'View new pictures' }))
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('true')
    expect(await view.findByRole('img', { name: 'B, Hourly map, Desktop, picture 1 of 1' })).toBeDefined()
    expect(send).not.toHaveBeenCalled()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls[0]).toEqual(['q-chart', { text: 'Use B.' }, { version: 3, idempotency_key: expect.any(String) }])
  })
})

describe('Focus zoom and receipts', () => {
  it('zooms a picture by steps, fits it, pans by keyboard and switches size, sends nothing, and Escape returns focus', async () => {
    const send = answer()
    const pan = vi.fn()
    Element.prototype.scrollBy = pan
    zoomArea(440, 300)
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', sizedChart) : item)), 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    const opener = await view.findByRole('button', { name: 'Zoom Hourly map' })
    opener.focus()
    fireEvent.click(opener)
    const dialog = within(await screen.findByRole('dialog', { name: 'B, Hourly map' }))
    expect(dialog.getByText('50%')).toBeDefined()
    expect(dialog.getByRole('button', { name: 'Fit' })).toHaveProperty('disabled', true)
    fireEvent.click(dialog.getByRole('button', { name: 'Zoom in' }))
    expect(dialog.getByText('100%')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Zoom in' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Zoom in' }))
    expect(dialog.getByText('200%')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Zoom out' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Zoom out' }))
    expect(dialog.getByText('100%')).toBeDefined()
    expect(dialog.getByRole('button', { name: 'Zoom out' })).toHaveProperty('disabled', true)
    fireEvent.click(dialog.getByRole('button', { name: 'Fit' }))
    expect(dialog.getByText('50%')).toBeDefined()
    fireEvent.keyDown(dialog.getByLabelText('B, Hourly map, Desktop picture, zoomed'), { key: 'ArrowRight' })
    expect(pan).toHaveBeenCalledWith({ left: 48, top: 0 })
    fireEvent.click(dialog.getByRole('button', { name: 'Phone' }))
    expect(await dialog.findByRole('img', { name: 'b chart, phone' })).toBeDefined()
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.activeElement).toBe(opener)
    expect(send).not.toHaveBeenCalled()

    fireEvent.click(opener)
    expect(within(await screen.findByRole('dialog', { name: 'B, Hourly map' })).getByText('50%')).toBeDefined()
  })

  it('keeps a receipt for each decision answered here once it leaves the list, with the proof it was shown', async () => {
    answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    listAfterAnswer({ items: all.filter((item) => item.question?.id !== 'q-chart') })
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm C/ }))
    const group = within(await screen.findByRole('group', { name: 'Decisions for session run_a' }))
    expect(await group.findByText('Confirmed C, Trend line')).toBeDefined()
    expect(group.getByText('Desktop and phone at 7bd31ae')).toBeDefined()
    expect(group.getByText(/1 of 3 answered/)).toBeDefined()
    expect(group.getByText('Answer sent to the session')).toBeDefined()
    expect(group.getByRole('button', { name: 'Review blocker' })).toBeDefined()
  })

  it('shows the exact words of a written answer, and says when every decision of the group is answered', async () => {
    answer().mockResolvedValue({ state: 'answered', version: 1 })
    const only = ask('run_c', { ...paused, group: { id: 'solo', name: 'Paused sessions' } })
    await showNeedsYou([only], 'q-paused')
    const view = within(await screen.findByRole('region', { name: `Review ${paused.text}` }))
    vi.mocked(api.attentionList).mockResolvedValue({ items: [] })
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_c' }), { target: { value: 'Only the last week.' } })
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    expect(await screen.findByText('All decisions answered.')).toBeDefined()
    const group = within(screen.getByRole('group', { name: 'Decisions for session run_c' }))
    expect(group.getByText('Answered in words')).toBeDefined()
    expect(group.getByText('Only the last week.')).toBeDefined()
    expect(screen.queryByText('Nothing needs you')).toBeNull()
  })
})

describe('Focus pictures out of date or expired', () => {
  const openWith = async (q: AttentionQuestion) => {
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', q) : item)), 'q-chart')
    return within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
  }
  const expiredChart: AttentionQuestion = { ...chart, options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map((p) => ({ ...p, expired: true })) })) }

  it('leads the actions with Confirm at full width on a phone while pictures are out of date, and only then', async () => {
    const stale = await openWith({ ...chart, current_revision: '9c42f06aa' })
    expect(stale.getByRole('button', { name: /Confirm B/ }).className).toEqual(expect.stringContaining('@max-3xl:order-first @max-3xl:basis-full'))
    cleanup()
    const fresh = await openWith(chart)
    expect(fresh.getByRole('button', { name: /Confirm B/ }).className).not.toContain('@max-3xl:order-first')
  })

  it.each([1440, 390])('warns of the code move and still confirms, with Ask for new pictures beside Confirm that asks for them alone, at %i', async (width) => {
    picturesRequest().mockResolvedValue({ state: 'requested' })
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    atViewport(width)
    expect(view.getByText('Pictures out of date')).toBeDefined()
    expect(view.getByText('The code moved from 7bd31ae to 9c42f06. These pictures were taken before the code moved.')).toBeDefined()
    const confirm = view.getByRole('button', { name: /Confirm B/ })
    const request = view.getByRole('button', { name: 'Ask for new pictures' })
    expect(confirm).not.toBe(request)
    expect(confirm.getAttribute('aria-disabled')).toBeNull()
    expect(request.getAttribute('aria-disabled')).toBeNull()
    expect(view.queryByText(/Answer in words\./)).toBeNull()
    // Every call but the list's own refresh and the picture reads, which run on their own.
    const methods = api as unknown as Record<string, (...args: unknown[]) => unknown>
    const calls = Object.keys(methods).filter((name) => typeof methods[name] === 'function' && name !== 'attentionList' && name !== 'devArtifactDownload').map((name) => vi.spyOn(methods, name).mockName(name))
    onTestFinished(() => calls.forEach((spy) => spy.mockRestore()))
    fireEvent.click(request)
    expect(await view.findByText('New pictures requested. This decision is still open.')).toBeDefined()
    expect(calls.filter((spy) => spy.mock.calls.length > 0).map((spy) => spy.getMockName())).toEqual(['questionPicturesRequest'])
    expect(vi.mocked(api.questionPicturesRequest).mock.calls).toEqual([['q-chart', 2, expect.any(String)]])
    expect(view.getByRole('button', { name: /Confirm B/ }).getAttribute('aria-disabled')).toBeNull()
    expect(view.getByRole('button', { name: 'Answer in words' })).toBeDefined()
  })

  it('confirms an out-of-date option with the version shown, and its receipt says the pictures were out of date', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    listAfterAnswer({ items: all.filter((item) => item.question?.id !== 'q-chart') })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    const group = within(await screen.findByRole('group', { name: 'Decisions for session run_a' }))
    expect(await group.findByText('Confirmed B, Hourly map')).toBeDefined()
    expect(group.getByText('Pictures were out of date: 7bd31ae')).toBeDefined()
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'b', shown_checkout: { revision: '9c42f06aa' } }, { version: 2, idempotency_key: expect.any(String) }]])
  })
  it('still takes words while the pictures are out of date, with the version on screen', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Ship B anyway.' } })
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls[0]).toEqual(['q-chart', { text: 'Ship B anyway.' }, { version: 2, idempotency_key: expect.any(String) }])
  })

  it('never blocks on a revision it cannot verify, and shows Revision unknown plainly', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const unverified: AttentionQuestion = { ...chart, current_revision: '', options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map((p) => ({ ...p, verified: false })) })) }
    const view = await openWith(unverified)
    expect(view.getByText('Revision unknown')).toBeDefined()
    expect(view.queryByText('Pictures out of date')).toBeNull()
    expect(view.queryByRole('alert')).toBeNull()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
  })

  it('an unverified picture is not out of date even when the session knows its code', async () => {
    const view = await openWith({ ...chart, current_revision: '9c42f06aa', options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map((p) => ({ ...p, verified: false })) })) })
    expect(view.queryByText('Pictures out of date')).toBeNull()
    expect(view.getByRole('button', { name: /Confirm B/ })).toBeDefined()
  })

  it.each(['pictures_expired', 'pictures_out_of_date'])('takes the server refusing an option for %s as expired pictures, in the server words', async (reason) => {
    const send = answer().mockRejectedValue(new ApiError(200, 'the pictures for b expired', -32003, { reason, version: 2, state: 'open' }))
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('Pictures expired')).toBeDefined()
    expect(view.getByText('the pictures for b expired')).toBeDefined()
    expect(view.queryByRole('button', { name: /Confirm/ })).toBeNull()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(view.getByRole('button', { name: 'Ask for new pictures' }).getAttribute('aria-disabled')).toBeNull()
    expect(send).toHaveBeenCalledTimes(1)
  })
  it('shows each state of a request for new pictures for this version, across leaving and coming back', async () => {
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    act(() => useAsks.setState({ 'q-chart\n2': { state: 'asking' } }))
    expect(view.getByRole('button', { name: 'Asking for new pictures…' }).getAttribute('aria-disabled')).toBe('true')
    act(() => useAsks.setState({ 'q-chart\n2': { state: 'requested' } }))
    expect(view.getByText('New pictures requested. This decision is still open.')).toBeDefined()
    expect(view.queryByRole('button', { name: /new pictures/ })).toBeNull()
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(await screen.findByRole('button', { name: `Review ${chart.text}` }))
    const again = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    expect(again.getByText('New pictures requested. This decision is still open.')).toBeDefined()
    act(() => useAsks.setState({ 'q-chart\n2': { state: 'failed', error: 'bob controls session run_a' } }))
    expect(again.getByText('Could not ask for new pictures')).toBeDefined()
    expect(again.getByText('bob controls session run_a')).toBeDefined()
    expect(again.getByRole('button', { name: 'Retry' }).getAttribute('aria-disabled')).toBeNull()
  })

  it('asks again under the same key while a request\'s fate is unknown, and under a new one after the server refused it', async () => {
    const refused = new ApiError(200, 'question.pictures.request: bob controls session run_a', -32003, { reason: 'control_held', version: 2, state: 'open' })
    const request = picturesRequest()
      .mockRejectedValueOnce(new Error('connection reset'))
      .mockRejectedValueOnce(refused)
      .mockResolvedValue({ state: 'requested' })
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    expect(await view.findByText('connection reset')).toBeDefined()
    expect(view.getByText('Could not ask for new pictures')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Retry' }))
    expect(await view.findByText('question.pictures.request: bob controls session run_a')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Retry' }))
    expect(await view.findByText('New pictures requested. This decision is still open.')).toBeDefined()
    const [first, second, third] = request.mock.calls
    expect(first).toEqual(['q-chart', 2, expect.any(String)])
    expect(second).toEqual(['q-chart', 2, first[2]])
    expect(third).toEqual(['q-chart', 2, expect.any(String)])
    expect(third[2]).not.toBe(first[2])
  })

  it('shows an answer_first refusal in the server\'s words inside the out-of-date banner, with Retry', async () => {
    const words = 'question.pictures.request: session run_a waits on a needs-input question; answer that first, then ask for new pictures for question q-chart'
    picturesRequest().mockRejectedValue(new ApiError(200, words, -32003, { reason: 'answer_first', version: 2, state: 'open' }))
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    const banner = (await view.findByText(words)).closest('[data-slot=callout]')!
    expect(within(banner as HTMLElement).getByText('Pictures out of date')).toBeDefined()
    expect(within(banner as HTMLElement).getByRole('button', { name: 'Retry' })).toBeDefined()
  })

  it('says only that the session ended once the list shows it, after a session_ended refusal', async () => {
    const words = 'question.pictures.request: session run_a ended'
    picturesRequest().mockRejectedValue(new ApiError(200, words, -32003, { reason: 'session_ended', version: 2, state: 'open' }))
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    await act(() => new Promise((resolve) => setTimeout(resolve, 300)))
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', { ...chart, current_revision: '9c42f06aa', ended: true }) : item)) })
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    expect(await view.findByText('This session has ended. New pictures are unavailable.')).toBeDefined()
    expect(view.queryByText(words)).toBeNull()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('drops a failed request once the list records a request for the version', async () => {
    picturesRequest().mockRejectedValue(new ApiError(0, 'question.pictures.request: server did not answer'))
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    await act(() => new Promise((resolve) => setTimeout(resolve, 300)))
    const asked = { ...chart, current_revision: '9c42f06aa', pictures_requested: { at: '2026-12-04T13:05:00Z', by_name: 'Bob' } }
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', asked) : item)) })
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    expect(await view.findByText(`Bob asked for new pictures at ${clockTime('2026-12-04T13:05:00Z')}. This decision is still open.`)).toBeDefined()
    expect(view.queryByText('Could not ask for new pictures')).toBeNull()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('offers no request on a question that went ahead on its default, which the server takes as closed', async () => {
    const view = await openWith({ ...chart, current_revision: '9c42f06aa', state: 'defaulted', answers: true })
    expect(view.getByText('Pictures out of date')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Ask for new pictures' })).toBeNull()
  })

  it('sends one request at a time for a version', async () => {
    let land = (_: { state: 'requested' }) => {}
    picturesRequest().mockReturnValueOnce(new Promise((resolve) => (land = resolve)))
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    fireEvent.click(view.getByRole('button', { name: 'Asking for new pictures…' }))
    await act(async () => land({ state: 'requested' }))
    expect(view.getByText('New pictures requested. This decision is still open.')).toBeDefined()
    expect(api.questionPicturesRequest).toHaveBeenCalledTimes(1)
  })

  it('names who asked for new pictures of this version and when, and offers no second request', async () => {
    const view = await openWith({ ...chart, current_revision: '9c42f06aa', pictures_requested: { at: '2026-12-04T13:05:00Z', by_name: 'Bob' } })
    expect(view.getByText(`Bob asked for new pictures at ${clockTime('2026-12-04T13:05:00Z')}. This decision is still open.`).getAttribute('role')).toBe('status')
    expect(view.queryByRole('button', { name: 'Ask for new pictures' })).toBeNull()
    expect(view.getByRole('button', { name: /Confirm B/ })).toBeDefined()
  })

  it('takes already_requested as requested and reads the list again for who asked', async () => {
    picturesRequest().mockResolvedValue({ state: 'already_requested' })
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    const asked = { ...chart, current_revision: '9c42f06aa', pictures_requested: { at: '2026-12-04T13:05:00Z', by_name: 'Bob' } }
    // The shell's feed reads once shortly after the page opens; let it pass so only this request's read counts.
    await act(() => new Promise((resolve) => setTimeout(resolve, 300)))
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', asked) : item)) })
    const reads = vi.mocked(api.attentionList).mock.calls.length
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    expect(await view.findByText(`Bob asked for new pictures at ${clockTime('2026-12-04T13:05:00Z')}. This decision is still open.`)).toBeDefined()
    expect(vi.mocked(api.attentionList).mock.calls.length).toBe(reads + 1)
  })

  it('adds nothing when a request for new pictures returns after its workspace is no longer visible', async () => {
    let land = (_: { state: 'requested' }) => {}
    picturesRequest().mockReturnValueOnce(new Promise((resolve) => (land = resolve))).mockResolvedValue({ state: 'requested' })
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    act(() => useStore.setState({ workspaces: {} }))
    await act(async () => land({ state: 'requested' }))
    expect(useAsks.getState()).toEqual({})
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace } }))
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    await waitFor(() => expect(api.questionPicturesRequest).toHaveBeenCalledTimes(2))
    const [first, second] = vi.mocked(api.questionPicturesRequest).mock.calls
    expect(second).toEqual(['q-chart', 2, expect.any(String)])
    expect(second[2]).not.toBe(first[2])
  })

  it('offers no request and names nobody while the workspace is out of reach, and offers it again once back', async () => {
    const request = picturesRequest().mockResolvedValue({ state: 'requested' })
    const view = await openWith(expiredChart)
    act(() => useStore.setState({ workspaces: {} }))
    expect(view.queryByRole('button', { name: /new pictures/ })).toBeNull()
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace } }))
    expect(view.getByRole('button', { name: 'Ask for new pictures' }).getAttribute('aria-disabled')).toBeNull()
    expect(request).not.toHaveBeenCalled()
    cleanup()
    const asked = await openWith({ ...expiredChart, pictures_requested: { at: '2026-12-04T13:05:00Z', by_name: 'Bob' } })
    expect(asked.getByText(/^Bob asked for new pictures/)).toBeDefined()
    act(() => useStore.setState({ workspaces: {} }))
    expect(asked.queryByText(/asked for new pictures/)).toBeNull()
  })

  it('keeps the outcome of the request sent last when an earlier one returns after the workspace came back', async () => {
    let refuse = (_: unknown) => {}
    let land = (_: { state: 'requested' }) => {}
    const request = picturesRequest()
      .mockReturnValueOnce(new Promise((_, reject) => (refuse = reject)))
      .mockReturnValueOnce(new Promise((resolve) => (land = resolve)))
    const view = await openWith(expiredChart)
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    act(() => useStore.setState({ workspaces: {} }))
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace } }))
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    await waitFor(() => expect(request).toHaveBeenCalledTimes(2))
    await act(async () => refuse(new ApiError(200, 'question.pictures.request: bob controls session run_a', -32003, { reason: 'control_held', version: 2, state: 'open' })))
    expect(view.queryByText('Could not ask for new pictures')).toBeNull()
    expect(view.getByRole('button', { name: 'Asking for new pictures…' })).toBeDefined()
    await act(async () => land({ state: 'requested' }))
    expect(view.getByText('New pictures requested. This decision is still open.')).toBeDefined()
  })

  it('leaves a session nobody controls to its owner, and offers its owner the request', async () => {
    const view = await openWith(expiredChart)
    act(() => useStore.setState({ runs: runRecords(run({ id: 'run_a', member_id: bob.id, controller_member_id: '' })) }))
    expect(view.getByText(/owns this session and nobody controls it, so the question is theirs to answer\.$/)).toBeDefined()
    expect(view.queryByRole('button', { name: 'Ask for new pictures' })).toBeNull()
    expect(view.queryByRole('button', { name: 'Answer in words' })).toBeNull()
    act(() => useStore.setState({ runs: runRecords(run({ id: 'run_a', member_id: alice.id, controller_member_id: '' })) }))
    expect(view.getByRole('button', { name: 'Ask for new pictures' })).toBeDefined()
  })

  it.each(['version_changed', 'question_closed', 'session_ended', 'no_pictures'])('offers to read the decision again, not to resend, after a %s refusal', async (reason) => {
    const request = picturesRequest().mockRejectedValue(new ApiError(200, `question.pictures.request: ${reason}`, -32003, { reason, version: 2, state: 'open' }))
    const view = await openWith(expiredChart)
    await act(() => new Promise((resolve) => setTimeout(resolve, 300)))
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    expect(await view.findByText(`question.pictures.request: ${reason}`)).toBeDefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    await waitFor(() => expect(useAttention.getState().items).not.toBeNull())
    const reads = vi.mocked(api.attentionList).mock.calls.length
    fireEvent.click(view.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(vi.mocked(api.attentionList).mock.calls.length).toBe(reads + 1))
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('does not call a question that went ahead on its default still open', async () => {
    const at = '2026-12-04T13:05:00Z'
    const view = await openWith({ ...chart, current_revision: '9c42f06aa', state: 'defaulted', answers: true, pictures_requested: { at, by_name: 'Bob' } })
    expect(view.getByText(`Bob asked for new pictures at ${clockTime(at)}.`)).toBeDefined()
    cleanup()
    const own = await openWith({ ...chart, current_revision: '9c42f06aa', state: 'defaulted', answers: true })
    act(() => useAsks.setState({ 'q-chart\n2': { state: 'requested' } }))
    expect(own.getByText('New pictures requested.')).toBeDefined()
    expect(own.queryByText(/still open/)).toBeNull()
  })

  it.each([['b', 'the option chosen'], [undefined, 'no option']])('names who asked for new pictures when %s has current pictures (%s)', async (pick, _) => {
    const at = '2026-12-04T13:05:00Z'
    const mixed: AttentionQuestion = {
      ...chart, pick, pictures_requested: { at, by_name: 'Bob' },
      options: chart.options!.map((option) => (option.id === 'a' ? { ...option, pictures: option.pictures!.map((p) => ({ ...p, expired: true })) } : option)),
    }
    const view = await openWith(mixed)
    expect(view.queryByText('Pictures expired')).toBeNull()
    expect(view.getAllByText(`Bob asked for new pictures at ${clockTime(at)}. This decision is still open.`)).toHaveLength(1)
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    expect(view.getByText('Pictures expired')).toBeDefined()
    expect(view.getAllByText(`Bob asked for new pictures at ${clockTime(at)}. This decision is still open.`)).toHaveLength(1)
  })

  it('leaves focus where the person moved it when a request fails, and lets only the asking place announce it', async () => {
    let refuse = (_: unknown) => {}
    picturesRequest().mockReturnValueOnce(new Promise((_, reject) => (refuse = reject)))
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    const request = view.getByRole('button', { name: 'Ask for new pictures' })
    request.focus()
    fireEvent.click(request)
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    const words = view.getByRole('textbox', { name: 'Answer to session run_a' })
    words.focus()
    await act(async () => refuse(new Error('connection reset')))
    expect(view.getByText('connection reset')).toBeDefined()
    expect(document.activeElement).toBe(words)
    act(() => useAsks.setState({ 'q-chart\n2': { state: 'failed', error: 'connection reset', by: 'assistant' } }))
    expect(view.queryByRole('alert')).toBeNull()
  })

  it('moves focus to a failed request when focus is still on the request control', async () => {
    picturesRequest().mockRejectedValue(new Error('connection reset'))
    const view = await openWith({ ...chart, current_revision: '9c42f06aa' })
    const request = view.getByRole('button', { name: 'Ask for new pictures' })
    request.focus()
    fireEvent.click(request)
    expect(await view.findByText('connection reset')).toBeDefined()
    expect(document.activeElement).toBe(view.getByRole('alert'))
  })

  describe('a failed request takes focus once, when it fails', () => {
    const expiredOnly = (ids: string[]): AttentionQuestion => ({
      ...chart, options: chart.options!.map((option) => (ids.includes(option.id) ? { ...option, pictures: option.pictures!.map((p) => ({ ...p, expired: true })) } : option)),
    })
    const failOnA = async () => {
      picturesRequest().mockRejectedValue(new Error('connection reset'))
      const view = await openWith(expiredOnly(['a']))
      await act(() => new Promise((resolve) => setTimeout(resolve, 300)))
      fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
      const request = view.getByRole('button', { name: 'Ask for new pictures' })
      request.focus()
      fireEvent.click(request)
      expect(await view.findByText('connection reset')).toBeDefined()
      expect(document.activeElement).toBe(view.getByRole('alert'))
      return view
    }

    it('keeps focus in the options when the person goes back to the option whose request failed', async () => {
      const view = await failOnA()
      const b = view.getByRole('radio', { name: 'B, Hourly map' })
      b.focus()
      fireEvent.click(b)
      expect(view.queryByText('connection reset')).toBeNull()
      fireEvent.keyDown(b, { key: 'Home' })
      expect(view.getByText('connection reset')).toBeDefined()
      expect(document.activeElement).toBe(view.getByRole('radio', { name: 'A, Daily bars' }))
    })

    it('keeps focus in the words when the option being answered expires on a later read', async () => {
      const view = await failOnA()
      fireEvent.click(view.getByRole('radio', { name: 'B, Hourly map' }))
      fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
      const words = view.getByRole('textbox', { name: 'Answer to session run_a' })
      words.focus()
      vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', expiredOnly(['a', 'b'])) : item)) })
      await act(() => refreshAttention())
      expect(view.getByText('connection reset')).toBeDefined()
      expect(document.activeElement).toBe(words)
    })
  })

  it('drops Refresh once the list shows the question went ahead on its default, and keeps the server\'s words', async () => {
    const words = 'question.pictures.request: question q-chart is already defaulted, so it takes no new pictures'
    picturesRequest().mockRejectedValue(new ApiError(200, words, -32003, { reason: 'question_closed', version: 2, state: 'defaulted' }))
    const view = await openWith(expiredChart)
    await act(() => new Promise((resolve) => setTimeout(resolve, 300)))
    fireEvent.click(view.getByRole('button', { name: 'Ask for new pictures' }))
    expect(await view.findByText(words)).toBeDefined()
    expect(view.getByRole('button', { name: 'Refresh' })).toBeDefined()
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', { ...expiredChart, state: 'defaulted', answers: true }) : item)) })
    await act(() => refreshAttention())
    expect(view.getByText('Went ahead with:')).toBeDefined()
    expect(view.getByText(words)).toBeDefined()
    expect(view.queryByRole('button', { name: 'Refresh' })).toBeNull()
    expect(view.getByRole('button', { name: 'Answer in words' })).toBeDefined()
  })
  it('shows expired pictures without reading them, refuses every option and offers new pictures', async () => {
    const send = answer()
    const view = await openWith(expiredChart)
    expect(view.getByText('Pictures expired')).toBeDefined()
    expect(view.getByText('The session no longer has these pictures.')).toBeDefined()
    expect(view.getByText('B, Hourly map, Desktop, picture 1 of 1: This picture has expired.')).toBeDefined()
    expect(view.queryByRole('radiogroup', { name: 'Picture size' })).toBeNull()
    expect(view.queryByRole('button', { name: /^Zoom/ })).toBeNull()
    expect(view.queryByRole('button', { name: /Confirm/ })).toBeNull()
    expect(view.getByRole('button', { name: 'Ask for new pictures' })).toBeDefined()
    expect(api.devArtifactDownload).not.toHaveBeenCalled()
    expect(send).not.toHaveBeenCalled()
  })

  it('says new pictures are unavailable once the session ended', async () => {
    const view = await openWith({ ...expiredChart, ended: true, to_parent: true })
    expect(view.getByText('This session has ended. New pictures are unavailable.')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Ask for new pictures' })).toBeNull()
  })
})

describe('Focus round 1 of the picture states', () => {
  let fresh = 0
  // Each test reads captures no earlier test cached.
  const shaped = (by: Record<string, Partial<QuestionPicture>>, over: Partial<AttentionQuestion> = {}): AttentionQuestion => {
    fresh++
    return {
      ...chart,
      ...over,
      options: chart.options!.map((option) => ({
        ...option,
        pictures: option.pictures!.map((p) => ({ ...p, artifact_id: `${p.artifact_id}-${fresh}`, ...by[option.id] })),
      })),
    }
  }
  const openWith = async (q: AttentionQuestion, extra: AttentionItem[] = []) => {
    await showNeedsYou([...all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', q) : item)), ...extra], 'q-chart')
    return within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
  }
  const outOfDate = new ApiError(200, 'the pictures for this option expired', -32003, { reason: 'pictures_expired', version: 2, state: 'open' })

  it('judges each option by its own pictures: an option whose pictures all expired is refused while a current one is confirmed', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith(shaped({ a: { expired: true } }))
    expect(view.getByRole('radio', { name: 'A, Daily bars' }).querySelector('[data-expired]')?.textContent).toBe('Expired')
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).querySelector('[data-expired]')).toBeNull()
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    expect(view.getByText('Pictures expired')).toBeDefined()
    expect(view.queryByRole('button', { name: /Confirm A/ })).toBeNull()
    fireEvent.click(view.getByRole('radio', { name: 'B, Hourly map' }))
    expect(view.queryByText('Pictures expired')).toBeNull()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('refuses an option whose pictures all expired, and confirms an out-of-date one', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith(shaped({ a: { expired: true } }, { current_revision: '9c42f06aa' }))
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    expect(view.getByText('Pictures expired')).toBeDefined()
    expect(view.queryByRole('button', { name: /Confirm A/ })).toBeNull()
    fireEvent.click(view.getByRole('radio', { name: 'B, Hourly map' }))
    expect(view.getByText('The code moved from 7bd31ae to 9c42f06. These pictures were taken before the code moved.')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'b', shown_checkout: { revision: '9c42f06aa' } }, { version: 2, idempotency_key: expect.any(String) }]])
  })
  it('a refusal for expired pictures marks only the option it refused', async () => {
    const send = answer().mockRejectedValueOnce(outOfDate).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith(shaped({}))
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm A/ }))
    expect(await view.findByText('the pictures for this option expired')).toBeDefined()
    fireEvent.click(view.getByRole('radio', { name: 'B, Hourly map' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    expect(send.mock.calls).toEqual([
      ['q-chart', { option_id: 'a' }, { version: 2, idempotency_key: expect.any(String) }],
      ['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }],
    ])
  })

  it('keeps an option refused for expired pictures blocked after a failed send in words', async () => {
    const send = answer().mockRejectedValueOnce(outOfDate).mockRejectedValueOnce(new Error('connection reset'))
    const view = await openWith(shaped({}))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('Pictures expired')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B.' } })
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    expect(await view.findByText('connection reset')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Cancel' }))
    expect(view.getByText('Pictures expired')).toBeDefined()
    expect(view.queryByRole('button', { name: /Confirm B/ })).toBeNull()
    expect(send.mock.calls).toEqual([
      ['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }],
      ['q-chart', { text: 'Use B.' }, { version: 2, idempotency_key: expect.any(String) }],
    ])
  })

  it('never lets a press on Ask for new pictures land on Confirm when the pictures become current', async () => {
    const view = await openWith(shaped({}, { current_revision: '9c42f06aa' }))
    const request = view.getByRole('button', { name: 'Ask for new pictures' })
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', shaped({}, { current_revision: '7bd31ae0' })) : item)))
    const confirm = view.getByRole('button', { name: /Confirm B/ })
    expect(confirm).not.toBe(request)
    expect(request.isConnected).toBe(false)
  })

  it('reads no expired capture: not an expired pick, not for its closed zoom, and offers no expired size to switch to', async () => {
    const read = () => vi.mocked(api.devArtifactDownload).mock.calls.map(([params]) => params.artifact_id)
    const gone = shaped({ b: { expired: true } })
    const view = await openWith(gone)
    expect(await view.findByText('Pictures expired')).toBeDefined()
    await act(async () => {})
    expect(read().filter((id) => id.startsWith('art-b'))).toEqual([])
    cleanup()
    const phoneGone = shaped({})
    phoneGone.options = phoneGone.options!.map((option) => (option.id === 'b' ? { ...option, pictures: option.pictures!.map((p) => (p.viewport === 'phone' ? { ...p, expired: true } : p)) } : option))
    const again = await openWith(phoneGone)
    fireEvent.click(await again.findByRole('button', { name: 'Zoom Hourly map' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'B, Hourly map' }))
    expect(dialog.queryByRole('button', { name: 'Phone' })).toBeNull()
    expect(read().filter((id) => id.startsWith('art-b-phone'))).toEqual([])
  })

  it('offers no Retry for a failed request once the session ended', async () => {
    const view = await openWith(shaped({}, { current_revision: '9c42f06aa' }))
    act(() => useAsks.setState({ 'q-chart\n2': { state: 'failed', error: 'connection reset' } }))
    expect(view.getByText('Could not ask for new pictures')).toBeDefined()
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', shaped({}, { current_revision: '9c42f06aa', ended: true, to_parent: true })) : item)))
    expect(view.getByText('This session has ended. New pictures are unavailable.')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
  })
  it('says you can no longer answer a decision that went ahead without a late answer', async () => {
    const view = await openWith(shaped({}, { state: 'defaulted', answers: false }))
    expect(view.getByText('You can no longer answer this decision.')).toBeDefined()
  })

  it('shows a zoomed capture the viewer may not see, and one that failed with Retry, in the server words', async () => {
    const view = await openWith(shaped({}))
    const denied = new ApiError(200, 'bob owns this capture', -32001)
    vi.mocked(api.devArtifactDownload).mockImplementation(async ({ artifact_id }) => {
      if (artifact_id.startsWith('art-b-phone')) throw denied
      return new Blob(['png'])
    })
    fireEvent.click(await view.findByRole('button', { name: 'Zoom Hourly map' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'B, Hourly map' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Phone' }))
    expect(await dialog.findByText('You can’t view this picture.')).toBeDefined()
    expect(dialog.getByText('bob owns this capture')).toBeDefined()
    expect(dialog.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(dialog.getByLabelText('B, Hourly map, Phone picture, zoomed')).toBeDefined()
    fireEvent.keyDown(dialog.getByLabelText('B, Hourly map, Phone picture, zoomed'), { key: 'Escape' })
    let broken = true
    vi.mocked(api.devArtifactDownload).mockImplementation(async ({ artifact_id }) => {
      if (broken && artifact_id.startsWith('art-c-phone')) throw new Error('connection reset')
      return new Blob(['png'])
    })
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    fireEvent.click(await view.findByRole('button', { name: 'Zoom Trend line' }))
    const failed = within(await screen.findByRole('dialog', { name: 'C, Trend line' }))
    fireEvent.click(failed.getByRole('button', { name: 'Phone' }))
    expect(await failed.findByText('Could not load this picture')).toBeDefined()
    expect(failed.getByText('connection reset')).toBeDefined()
    broken = false
    fireEvent.click(failed.getByRole('button', { name: 'Retry' }))
    expect(await failed.findByRole('img', { name: 'c chart, phone' })).toBeDefined()
  })

  it('offers no Retry for an uncertain answer once its option\'s pictures all expired', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset'))
    const q = shaped({})
    const view = await openWith(q)
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    const gone = { ...q, options: q.options!.map((option) => (option.id === 'b' ? { ...option, pictures: option.pictures!.map((p) => ({ ...p, expired: true })) } : option)) }
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', gone) : item)))
    expect(view.getByText('Pictures expired')).toBeDefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('does not warn about an option whose expired picture was taken at other code while its kept one is current, as the record does not', async () => {
    const q = shaped({}, { current_revision: '9c42f06aa' })
    q.options = q.options!.map((option) => (option.id === 'b'
      ? { ...option, pictures: option.pictures!.map((p) => (p.viewport === 'desktop' ? { ...p, expired: true } : { ...p, revision: '9c42f06aa' })) }
      : option))
    const view = await openWith(q)
    fireEvent.click(view.getByRole('radio', { name: 'B, Hourly map' }))
    expect(view.queryByText('Pictures out of date')).toBeNull()
    expect(view.getByRole('button', { name: /Confirm B/ })).toBeDefined()
  })

  it('records a refusal for expired pictures that lands after the person left and came back', async () => {
    let refuse = (_: Error) => {}
    const send = answer().mockReturnValueOnce(new Promise((_, reject) => (refuse = reject)))
    const view = await openWith(shaped({}))
    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm A/ }))
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(await screen.findByRole('button', { name: `Review ${chart.text}` }))
    const again = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    await act(async () => refuse(outOfDate))
    fireEvent.click(again.getByRole('radio', { name: 'A, Daily bars' }))
    expect(again.getByText('Pictures expired')).toBeDefined()
    expect(again.getByText('the pictures for this option expired')).toBeDefined()
    expect(again.queryByRole('button', { name: /Confirm A/ })).toBeNull()
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'a' }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('says a zoomed picture expired when the size switched to lost its only picture', async () => {
    const q = shaped({})
    const view = await openWith(q)
    fireEvent.click(await view.findByRole('button', { name: 'Zoom Hourly map' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'B, Hourly map' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Phone' }))
    const gone = { ...q, options: q.options!.map((option) => (option.id === 'b' ? { ...option, pictures: option.pictures!.map((p) => (p.viewport === 'phone' ? { ...p, expired: true } : p)) } : option)) }
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', gone) : item)))
    expect(dialog.getByText('This picture has expired.')).toBeDefined()
    expect(dialog.queryByText('Loading picture…')).toBeNull()
  })

  it('says a zoomed picture expired when the picture it opened on expires', async () => {
    const q = shaped({})
    const view = await openWith(q)
    fireEvent.click(await view.findByRole('button', { name: 'Zoom Hourly map' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'B, Hourly map' }))
    const gone = { ...q, options: q.options!.map((option) => (option.id === 'b' ? { ...option, pictures: option.pictures!.map((p) => (p.viewport === 'desktop' ? { ...p, expired: true } : p)) } : option)) }
    relist(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', gone) : item)))
    expect(dialog.getByText('This picture has expired.')).toBeDefined()
    expect(dialog.queryByText('Loading picture…')).toBeNull()
  })

  it.each([
    ['an access change', () => useStore.getState().noteReachChange()],
    ['a snapshot without one of their workspaces', () => useStore.getState().setWorkspaces([workspace])],
  ])('reads a shown picture again after %s', async (_, change) => {
    const view = await openWith(shaped({}))
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace, 'ws-other': { ...workspace, id: 'ws-other', name: 'other' } } }))
    const reads = () => vi.mocked(api.devArtifactDownload).mock.calls.filter(([params]) => params.artifact_id.startsWith('art-b-desktop')).length
    expect(await view.findByRole('img', { name: 'B, Hourly map, Desktop, picture 1 of 1' })).toBeDefined()
    expect(reads()).toBe(1)
    act(change)
    expect(view.queryByRole('img', { name: 'B, Hourly map, Desktop, picture 1 of 1' })).toBeNull()
    expect(await view.findByRole('img', { name: 'B, Hourly map, Desktop, picture 1 of 1' })).toBeDefined()
    expect(reads()).toBe(2)
  })

  it('names each Compare zoom by its size', async () => {
    const current = await openWith(shaped({}))
    fireEvent.click(current.getByRole('radio', { name: 'Compare desktop and phone' }))
    expect(current.getByRole('button', { name: 'Zoom Hourly map, Desktop' })).toBeDefined()
    expect(current.getByRole('button', { name: 'Zoom Hourly map, Phone' })).toBeDefined()
  })
})

describe('Focus round 1 of the receipts', () => {
  it('does not declare a mixed group answered while its optional decision is open', async () => {
    answer().mockResolvedValue({ state: 'answered', version: 2 })
    const items = [ask('run_a', chart)]
    const optional = [ask('run_a', { ...paused, default: 'no' })]
    await showNeedsYou(items, 'q-chart')
    vi.mocked(api.attentionList).mockResolvedValue({ items, optional })
    await act(() => refreshAttention())
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    vi.mocked(api.attentionList).mockImplementation(async () => ({ items: vi.mocked(api.questionAnswer).mock.calls.length ? [] : items, optional }))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(1))
    await act(() => refreshAttention())
    expect(screen.queryByText('All decisions answered.')).toBeNull()
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Optional' }), { button: 0 })
    const group = within(await screen.findByRole('group', { name: 'Decisions for session run_a' }))
    expect(group.getByText(/1 of 2 answered/)).toBeDefined()
    expect(group.getByText(paused.text)).toBeDefined()
  })

  it('never counts a decision that defaulted as answered here', async () => {
    answer().mockResolvedValue({ state: 'answered', version: 2 })
    const two = [ask('run_a', chart), ask('run_a', paused)]
    await showNeedsYou(two, 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    listAfterAnswer({ items: [] })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(1))
    await act(() => refreshAttention())
    const group = within(await screen.findByRole('group', { name: 'Decisions for session run_a' }))
    expect(await group.findByText('Confirmed B, Hourly map')).toBeDefined()
    expect(group.getByText(/1 of 2 answered/)).toBeDefined()
    expect(group.queryByText('All decisions answered.')).toBeNull()
  })

  it('keeps the group as first shown when one decision defaults before the other is answered, and answers both', async () => {
    const send = answer()
      .mockResolvedValueOnce({ state: 'answered', version: 2 })
      .mockResolvedValueOnce({ state: 'answered_late', version: 1 })
    const late = { ...ask('run_a', { ...paused, state: 'defaulted', answers: true }), since: '2026-12-04T16:00:00Z' }
    await showNeedsYou([ask('run_a', chart), ask('run_a', paused)], 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    vi.mocked(api.attentionList).mockResolvedValue({ items: [ask('run_a', chart)], defaulted: [late] })
    await act(() => refreshAttention())
    listAfterAnswer({ items: [], defaulted: [late] })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    await act(() => refreshAttention())
    const group = within(await screen.findByRole('group', { name: 'Decisions for session run_a' }))
    expect(await group.findByText('Confirmed B, Hourly map')).toBeDefined()
    expect(group.getByText(/1 of 2 answered/)).toBeDefined()
    expect(group.queryByText('All decisions answered.')).toBeNull()
    act(() => useStore.getState().navigate('needs-you', { question: 'q-paused' }))
    const second = within(await screen.findByRole('region', { name: `Review ${paused.text}` }))
    vi.mocked(api.attentionList).mockResolvedValue({ items: [], defaulted: [] })
    fireEvent.click(second.getByRole('radio', { name: 'B, No' }))
    fireEvent.click(second.getByRole('button', { name: /Confirm B/ }))
    expect(await screen.findByText('All decisions answered.')).toBeDefined()
    const done = within(screen.getByRole('group', { name: 'Decisions for session run_a' }))
    expect(done.getByText('Confirmed B, Hourly map')).toBeDefined()
    expect(done.getByText('Confirmed B, No')).toBeDefined()
    expect(done.getByText(/2 of 2 answered/)).toBeDefined()
    expect(send.mock.calls).toEqual([
      ['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }],
      ['q-paused', { option_id: 'no' }, { version: 1, idempotency_key: expect.any(String) }],
    ])
  })
})

describe('One list read before Confirm sends an option of a decision with pictures', () => {
  // Holds every list read until released; the test's end releases it so no read outlives the test.
  const holdReads = () => {
    let release = () => {}
    const gate = new Promise<void>((resolve) => (release = resolve))
    const read = vi.mocked(api.attentionList).getMockImplementation()!
    vi.mocked(api.attentionList).mockImplementation(async (...args) => {
      await gate
      return read(...args)
    })
    onTestFinished(() => release())
    return release
  }
  const settled = () => act(() => new Promise((resolve) => setTimeout(resolve, 300)))

  it('reads nothing first for words or for a decision without pictures', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    holdReads()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Ship B.' } })
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    cleanup()
    await showNeedsYou(all, 'q-week')
    const week = within(await screen.findByRole('region', { name: `Review ${weekStart.text}` }))
    await settled()
    holdReads()
    fireEvent.click(week.getByRole('radio', { name: 'A, Monday' }))
    fireEvent.click(week.getByRole('button', { name: /Confirm A/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
  })

  it('sends with the version on screen when the read is slow or fails', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    const release = holdReads()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1), { timeout: confirmReadMs + 1000 })
    release()
    cleanup()
    const again = await openChart()
    await settled()
    vi.mocked(api.attentionList).mockRejectedValue(new Error('connection reset'))
    fireEvent.click(again.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    expect(send.mock.calls.map((call) => call[2]!.version)).toEqual([2, 2])
  })

  it('does not send when the read changes the chosen option, shows the change, and sends on the next press', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    vi.mocked(api.attentionList).mockResolvedValue({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', { ...chart, current_revision: '9c42f06aa' }) : item)) })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('Pictures out of date')).toBeDefined()
    expect(await view.findByText('This decision changed. Review it again.')).toBeDefined()
    expect(send).not.toHaveBeenCalled()
    expect(useAttempts.getState()['q-chart']).toBeUndefined()
    expect(view.queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls[0]).toEqual(['q-chart', { option_id: 'b', shown_checkout: { revision: '9c42f06aa' } }, { version: 2, idempotency_key: expect.any(String) }])
  })

  it('sends one answer when Confirm is pressed again during its read', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    const release = holdReads()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    fireEvent.click(view.getByRole('button', { name: 'Sending…' }))
    release()
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    await settled()
    expect(send).toHaveBeenCalledTimes(1)
  })

  it('sends nothing when the person changes during the read', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    const release = holdReads()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    act(() => useStore.setState({ identityKey: 'someone-else' }))
    await act(async () => release())
    await settled()
    expect(send).not.toHaveBeenCalled()
    expect(useAttempts.getState()).toEqual({})
  })

  it('shows Confirm busy during the read and nothing else when the read comes back the same', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    const release = holdReads()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(view.getByRole('button', { name: 'Sending…' }).getAttribute('aria-disabled')).toBe('true')
    expect(send).not.toHaveBeenCalled()
    release()
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(screen.queryByText('This decision changed. Review it again.')).toBeNull()
  })
  const listing = (q: AttentionQuestion) => all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', q) : item))
  const readDone = async (view: ReturnType<typeof within>) => {
    await waitFor(() => expect(view.queryByRole('button', { name: 'Sending…' })).toBeNull(), { timeout: confirmReadMs + 1000 })
    await settled()
  }
  const chosen = (change: (picture: QuestionPicture, index: number) => QuestionPicture): AttentionQuestion => ({
    ...chart, options: chart.options!.map((option) => (option.id === 'b' ? { ...option, pictures: option.pictures!.map(change) } : option)),
  })

  it.each([
    ['the code moved', { ...chart, current_revision: '9c42f06aa' }],
    ['a new version', { ...chart, version: 3 }],
    ['another state', { ...chart, state: 'defaulted' as const }],
    ['a replaced picture of the chosen option', chosen((p, i) => (i === 0 ? { ...p, digest: 'sha-new' } : p))],
    ['an expired picture of the chosen option', chosen((p, i) => (i === 0 ? { ...p, expired: true } : p))],
    ['a request for new pictures', { ...chart, pictures_requested: { at: '2026-12-04T13:05:00Z', by_name: 'Bob' } }],
  ])('sends nothing when the read shows %s', async (_, changed) => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    vi.mocked(api.attentionList).mockResolvedValue({ items: listing(changed) })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await readDone(view)
    expect(send).not.toHaveBeenCalled()
  })

  it('stops again on the next press while the list keeps changing', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    let reads = 0
    vi.mocked(api.attentionList).mockImplementation(async () => ({ items: listing({ ...chart, current_revision: `9c42f0${reads++}` }) }))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await readDone(view)
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await readDone(view)
    expect(send).not.toHaveBeenCalled()
  })

  it('reads exactly once before Confirm sends, and not before Dismiss', async () => {
    const log: string[] = []
    const send = answer().mockImplementation(async () => {
      log.push('answer')
      return { state: 'answered', version: 2 }
    })
    const view = await openChart()
    await settled()
    const read = vi.mocked(api.attentionList).getMockImplementation()!
    vi.mocked(api.attentionList).mockImplementation(async (...args) => {
      log.push('read')
      return read(...args)
    })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(log.slice(0, log.indexOf('answer') + 1)).toEqual(['read', 'answer'])
    cleanup()
    log.length = 0
    const dismiss = vi.spyOn(api, 'questionDismiss').mockImplementation(async () => {
      log.push('dismiss')
      return { state: 'dismissed' }
    })
    onTestFinished(() => dismiss.mockRestore())
    await showNeedsYou([ask('run_a', { ...chart, ended: true, to_parent: true })], 'q-chart')
    const ended = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    await settled()
    const again = vi.mocked(api.attentionList).getMockImplementation()!
    vi.mocked(api.attentionList).mockImplementation(async (...args) => {
      log.push('read')
      return again(...args)
    })
    fireEvent.click(ended.getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(dismiss).toHaveBeenCalledTimes(1))
    expect(log[0]).toBe('dismiss')
  })

  it('still stops for a change the read returns at 1.2 s, inside the limit', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    vi.mocked(api.attentionList).mockImplementation(() => new Promise((resolve) => setTimeout(() => resolve({ items: listing({ ...chart, current_revision: '9c42f06aa' }) }), 1200)))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await readDone(view)
    expect(send).not.toHaveBeenCalled()
  })

  it('writes nothing from a read that lands past the limit, and the read after the answer shows its receipt', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    let land = (_: { items: AttentionItem[] }) => {}
    vi.mocked(api.attentionList)
      .mockImplementationOnce(() => new Promise((resolve) => (land = resolve)))
      .mockResolvedValue({ items: all.filter((item) => item.question?.id !== 'q-chart') })
    const stale: unknown[] = []
    onTestFinished(useAttention.subscribe((state) => {
      if (state.items?.some((item) => item.question?.current_revision === '9c42f06aa')) stale.push(state.items)
    }))
    const reads = vi.mocked(api.attentionList).mock.calls.length
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1), { timeout: confirmReadMs + 1000 })
    await waitFor(() => expect(vi.mocked(api.attentionList).mock.calls.length).toBeGreaterThanOrEqual(reads + 2))
    expect(await screen.findByText('Answer sent to the session')).toBeDefined()
    await act(async () => land({ items: listing({ ...chart, current_revision: '9c42f06aa' }) }))
    await settled()
    expect(stale).toEqual([])
    expect(useAttention.getState().items!.some((item) => item.question?.id === 'q-chart')).toBe(false)
  })

  it('does not write its read over a newer one that started during it', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    let land = (_: { items: AttentionItem[] }) => {}
    vi.mocked(api.attentionList)
      .mockImplementationOnce(() => new Promise((resolve) => (land = resolve)))
      .mockResolvedValue({ items: listing({ ...chart, current_revision: '1111111aa' }) })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await act(() => refreshAttention())
    await act(async () => land({ items: listing({ ...chart, current_revision: '9c42f06aa' }) }))
    await readDone(view)
    expect(useAttention.getState().items!.find((item) => item.question?.id === 'q-chart')!.question!.current_revision).toBe('1111111aa')
    expect(send).not.toHaveBeenCalled()
  })

  it('sends nothing when the workspace leaves and returns during the read', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    const release = holdReads()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    act(() => useStore.setState({ workspaces: {} }))
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace } }))
    await act(async () => release())
    await settled()
    expect(send).not.toHaveBeenCalled()
    expect(view.getByRole('button', { name: /Confirm B/ })).toBeDefined()
  })

  it('leaves Confirm ready when it was pressed with the workspace out of reach', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    act(() => useStore.setState({ workspaces: {} }))
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await settled()
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace } }))
    await settled()
    expect(view.getByRole('button', { name: /Confirm B/ }).getAttribute('aria-disabled')).toBeNull()
    expect(send).not.toHaveBeenCalled()
  })

  it('sends nothing when control of the session moves to a teammate during the read', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    act(() => useStore.setState({ runs: runRecords(run({ id: 'run_a', member_id: alice.id, controller_member_id: alice.id })) }))
    await settled()
    const release = holdReads()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    act(() => useStore.setState({ runs: runRecords(run({ id: 'run_a', member_id: alice.id, controller_member_id: bob.id })) }))
    await act(async () => release())
    await settled()
    expect(send).not.toHaveBeenCalled()
  })

  it('reads a picture that failed again only when asked, not when the list is read again', async () => {
    const view = await openChart()
    await settled()
    vi.mocked(api.devArtifactDownload).mockRejectedValue(new Error('capture gone'))
    act(() => useStore.setState((s) => ({ reachChanges: s.reachChanges + 1 })))
    expect((await view.findAllByText('Could not load this picture')).length).toBeGreaterThan(0)
    const downloads = vi.mocked(api.devArtifactDownload).mock.calls.length
    vi.mocked(api.attentionList).mockResolvedValue({ items: structuredClone(all) })
    await act(() => refreshAttention())
    await settled()
    expect(vi.mocked(api.devArtifactDownload).mock.calls.length).toBe(downloads)
    expect(view.getAllByText('Could not load this picture').length).toBeGreaterThan(0)
  })
})

describe('Confirm\'s read only compares', () => {
  const settled = () => act(() => new Promise((resolve) => setTimeout(resolve, 300)))
  const listing = (q: AttentionQuestion, items = all) => items.map((item) => (item.question?.id === q.id ? ask(item.run_id, q) : item))
  const moved = { ...chart, current_revision: '9c42f06aa' }
  const other: AttentionQuestion = { ...chart, id: 'q-colour', group: { id: 'colour', name: 'chart colour' }, text: 'Which colour should the chart use?' }
  const marker = ask('run_c', { ...plain, id: 'q-marker', text: 'Only Confirm\'s read lists this.' })
  const writes = () => {
    const seen: string[][] = []
    onTestFinished(useAttention.subscribe((state) => seen.push((state.items ?? []).map((item) => item.question?.id ?? item.kind))))
    return seen
  }

  it('sends nothing when a newer read showed a change before Confirm\'s older read came back unchanged', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    let land = (_: { items: AttentionItem[] }) => {}
    vi.mocked(api.attentionList)
      .mockImplementationOnce(() => new Promise((resolve) => (land = resolve)))
      .mockResolvedValue({ items: listing(moved) })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await act(() => refreshAttention())
    await act(async () => land({ items: all }))
    await settled()
    expect(send).not.toHaveBeenCalled()
    expect(view.getByText('This decision changed. Review it again.')).toBeDefined()
  })

  it.each(['first', 'second'])('decides each of two presses on its own read, and writes neither read, when the %s lands first', async (lead) => {
    const lands = lead === 'first' ? ['first', 'second'] : ['second', 'first']
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const base = [...all, ask('run_b', other)]
    await showNeedsYou(base, 'q-chart')
    vi.mocked(api.attentionList).mockResolvedValue({ items: base })
    const first = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    await settled()
    const seen = writes()
    const land: Record<string, (value: { items: AttentionItem[] }) => void> = {}
    vi.mocked(api.attentionList).mockImplementationOnce(() => new Promise((resolve) => (land.first = resolve))).mockResolvedValue({ items: base })
    fireEvent.click(first.getByRole('button', { name: /Confirm B/ }))
    act(() => useStore.getState().navigate('needs-you', { question: 'q-colour' }))
    const second = within(await screen.findByRole('region', { name: `Review ${other.text}` }))
    await settled()
    vi.mocked(api.attentionList).mockImplementationOnce(() => new Promise((resolve) => (land.second = resolve))).mockResolvedValue({ items: base })
    fireEvent.click(second.getByRole('button', { name: /Confirm B/ }))
    const results = { first: [...base, marker], second: [...listing({ ...other, current_revision: '9c42f06aa' }, base), marker] }
    for (const press of lands) await act(async () => land[press]({ items: results[press as 'first' | 'second'] }))
    await settled()
    expect(send.mock.calls.map((call) => call[0])).toEqual(['q-chart'])
    expect(seen.some((ids) => ids.includes('q-marker'))).toBe(false)
  })

  it('never lists a question of a workspace that left before Confirm\'s read came back', async () => {
    answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    act(() => useStore.setState((s) => ({ workspaces: { ...s.workspaces, [otherWorkspace.id]: otherWorkspace } })))
    await settled()
    let land = (_: { items: AttentionItem[] }) => {}
    vi.mocked(api.attentionList).mockImplementationOnce(() => new Promise((resolve) => (land = resolve))).mockResolvedValue({ items: all })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    act(() => useStore.setState((s) => ({ workspaces: Object.fromEntries(Object.entries(s.workspaces).filter(([id]) => id !== otherWorkspace.id)) })))
    const seen: AttentionItem[][] = []
    onTestFinished(useAttention.subscribe((state) => seen.push(state.items ?? [])))
    await act(async () => land({ items: [...listing(moved), { ...marker, workspace_id: otherWorkspace.id }] }))
    await settled()
    expect(seen.flat().some((item) => item.workspace_id === otherWorkspace.id)).toBe(false)
  })

  it('sends nothing when the person loses the right to steer during the read, with control unchanged', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    act(() => useStore.setState({ runs: runRecords(run({ id: 'run_a', member_id: bob.id, controller_member_id: alice.id })), workspaces: { [workspace.id]: { ...workspace, role: 'collaborator' } } }))
    await settled()
    expect(view.getByRole('button', { name: /Confirm B/ })).toBeDefined()
    let land = (_: { items: AttentionItem[] }) => {}
    vi.mocked(api.attentionList).mockImplementationOnce(() => new Promise((resolve) => (land = resolve))).mockResolvedValue({ items: all })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    act(() => useStore.setState({ workspaces: { [workspace.id]: { ...workspace, role: 'viewer' } } }))
    await act(async () => land({ items: all }))
    await settled()
    expect(send).not.toHaveBeenCalled()
  })

  it.each([
    ['who asked', { at: '2026-12-04T13:05:00Z', by_name: 'Robin' }],
    ['when they asked', { at: '2026-12-04T13:09:00Z', by_name: 'Bob' }],
  ])('sends nothing when the read shows a request for new pictures changed in %s alone', async (_, request) => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const asked = { ...chart, pictures_requested: { at: '2026-12-04T13:05:00Z', by_name: 'Bob' } }
    await showNeedsYou(listing(asked), 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    await settled()
    vi.mocked(api.attentionList).mockResolvedValue({ items: listing({ ...asked, pictures_requested: request }) })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(view.queryByRole('button', { name: 'Sending…' })).toBeNull(), { timeout: confirmReadMs + 1000 })
    await settled()
    expect(send).not.toHaveBeenCalled()
  })

  it('keeps a failed read out of the list\'s error, and sends', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    const errors: string[] = []
    onTestFinished(useAttention.subscribe((state) => state.error && errors.push(state.error)))
    vi.mocked(api.attentionList).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ items: all })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    await settled()
    expect(errors).toEqual([])
  })

  it('makes no list call before words or before a decision without pictures', async () => {
    const log: string[] = []
    answer().mockImplementation(async () => {
      log.push('answer')
      return { state: 'answered', version: 2 }
    })
    const logReads = () => {
      const read = vi.mocked(api.attentionList).getMockImplementation()!
      vi.mocked(api.attentionList).mockImplementation(async (...args) => {
        log.push('read')
        return read(...args)
      })
    }
    const view = await openChart()
    await settled()
    logReads()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Ship B.' } })
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(log).toContain('answer'))
    expect(log[0]).toBe('answer')
    cleanup()
    log.length = 0
    await showNeedsYou(all, 'q-week')
    const week = within(await screen.findByRole('region', { name: `Review ${weekStart.text}` }))
    await settled()
    logReads()
    fireEvent.click(week.getByRole('radio', { name: 'A, Monday' }))
    fireEvent.click(week.getByRole('button', { name: /Confirm A/ }))
    await waitFor(() => expect(log).toContain('answer'))
    expect(log[0]).toBe('answer')
  })

  it('leaves a later press busy when an earlier answer settles after access came back', async () => {
    let settle = (_: { state: 'answered'; version: number }) => {}
    const send = answer().mockReturnValueOnce(new Promise((resolve) => (settle = resolve))).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    await settled()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    act(() => useStore.setState({ workspaces: {} }))
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace } }))
    let land = (_: { items: AttentionItem[] }) => {}
    vi.mocked(api.attentionList).mockImplementationOnce(() => new Promise((resolve) => (land = resolve))).mockResolvedValue({ items: all })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await act(async () => settle({ state: 'answered', version: 2 }))
    expect(useBusy.getState()['q-chart']).toBe(true)
    await act(async () => land({ items: all }))
  })
})

describe('Pictures against uncommitted changes', () => {
  const settled = () => act(() => new Promise((resolve) => setTimeout(resolve, 300)))
  const openWith = async (q: AttentionQuestion) => {
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', q) : item)), 'q-chart')
    return within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
  }
  const listing = (q: AttentionQuestion) => all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', q) : item))
  const moved = 'The code moved from 7bd31ae to 9c42f06. These pictures were taken before the code moved.'
  const both = 'The code moved from 7bd31ae to 9c42f06 and has uncommitted changes. These pictures do not show the current code.'

  // The pictures were taken at 7bd31ae0 on a clean checkout; the server's walk uses the same five names.
  it.each([
    ['clean', { current_revision: '7bd31ae0' }, undefined, { revision: '7bd31ae0' }],
    ['moved', { current_revision: '9c42f06aa' }, moved, { revision: '9c42f06aa' }],
    ['uncommitted', { current_revision: '7bd31ae0', current_dirty: true }, 'The session has uncommitted changes since 7bd31ae. These pictures were taken before them.', { revision: '7bd31ae0', dirty: true }],
    ['moved plus uncommitted', { current_revision: '9c42f06aa', current_dirty: true }, both, { revision: '9c42f06aa', dirty: true }],
    ['no reading', {}, undefined, undefined],
  ])('shows, sends and records the same checkout, %s', async (_, checkout, notice, shown) => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith({ ...chart, ...checkout })
    if (notice) expect(view.getByText(notice)).toBeDefined()
    expect(view.queryByText('Pictures out of date') !== null).toBe(notice !== undefined)
    await settled()
    listAfterAnswer({ items: all.filter((item) => item.question?.id !== 'q-chart') })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    const group = within(await screen.findByRole('group', { name: 'Decisions for session run_a' }))
    expect(await group.findByText('Confirmed B, Hourly map')).toBeDefined()
    expect(group.queryByText('Pictures were out of date: 7bd31ae') !== null).toBe(notice !== undefined)
    expect(send.mock.calls).toEqual([['q-chart', { option_id: 'b', ...(shown && { shown_checkout: shown }) }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('sends no checkout with words', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith({ ...chart, current_revision: '7bd31ae0', current_dirty: true })
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B.' } })
    fireEvent.click(view.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls[0][1]).toEqual({ text: 'Use B.' })
  })

  it('resends the checkout of the attempt it retries', async () => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith({ ...chart, current_revision: '7bd31ae0', current_dirty: true })
    await settled()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    fireEvent.click(await view.findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    expect(send.mock.calls[1]).toEqual(send.mock.calls[0])
    expect(send.mock.calls[0][1]).toEqual({ option_id: 'b', shown_checkout: { revision: '7bd31ae0', dirty: true } })
  })

  // The list changes between the failed send and Retry; the receipt follows the checkout the attempt sent, as the record does.
  it.each([
    ['clean, then uncommitted', { current_revision: '7bd31ae0' }, { current_revision: '7bd31ae0', current_dirty: true }, false],
    ['uncommitted, then clean', { current_revision: '7bd31ae0', current_dirty: true }, { current_revision: '7bd31ae0' }, true],
  ])('marks the receipt of a retried answer by the checkout it sent, %s', async (_, sent, later, marked) => {
    const send = answer().mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith({ ...chart, ...sent })
    await settled()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    relist(listing({ ...chart, ...later }))
    expect(view.queryByText('Pictures out of date') !== null).toBe(!marked)
    await settled()
    listAfterAnswer({ items: all.filter((item) => item.question?.id !== 'q-chart') })
    fireEvent.click(view.getByRole('button', { name: 'Retry' }))
    const group = within(await screen.findByRole('group', { name: 'Decisions for session run_a' }))
    expect(await group.findByText('Confirmed B, Hourly map')).toBeDefined()
    expect(send.mock.calls[1]).toEqual(send.mock.calls[0])
    expect(group.queryByText('Pictures were out of date: 7bd31ae') !== null).toBe(marked)
  })

  it('sends no checkout the screen did not show, though Confirm\'s read has one', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith(chart)
    await settled()
    vi.mocked(api.attentionList).mockResolvedValue({ items: listing({ ...chart, current_revision: '7bd31ae0' }) })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    expect(send.mock.calls[0][1]).toEqual({ option_id: 'b' })
  })

  // A clean checkout that moved, with one kept picture at the current commit and one at the old: only some predate it.
  it.each([['desktop first', ['desktop', 'phone']], ['phone first', ['phone', 'desktop']]])('says only some pictures predate a move when one was taken at the current commit, %s', async (_, order) => {
    const at = (p: QuestionPicture) => ({ ...p, revision: p.viewport === 'desktop' ? '9c42f06aa' : '7bd31ae0' })
    const sorted = (pictures: QuestionPicture[]) => order.map((viewport) => pictures.find((p) => p.viewport === viewport)!)
    const view = await openWith({ ...chart, current_revision: '9c42f06aa', options: chart.options!.map((option) => ({ ...option, pictures: sorted(option.pictures!.map(at)) })) })
    expect(view.getByText('The code moved from 7bd31ae to 9c42f06. Some of these pictures were taken before the code moved.')).toBeDefined()
    expect(view.queryByText(moved)).toBeNull()
  })

  // A kept picture at the current commit beside one at an older commit: the notice names the move, in either order.
  it.each([['desktop first', ['desktop', 'phone']], ['phone first', ['phone', 'desktop']]])('names the move beside uncommitted changes whichever picture is listed first, %s', async (_, order) => {
    const at = (p: QuestionPicture) => ({ ...p, revision: p.viewport === 'desktop' ? '9c42f06aa' : '7bd31ae0' })
    const sorted = (pictures: QuestionPicture[]) => order.map((viewport) => pictures.find((p) => p.viewport === viewport)!)
    const view = await openWith({ ...chart, current_revision: '9c42f06aa', current_dirty: true, options: chart.options!.map((option) => ({ ...option, pictures: sorted(option.pictures!.map(at)) })) })
    expect(view.getByText(both)).toBeDefined()
  })

  it('counts no expired picture as out of date, as the record does not', async () => {
    const kept = (p: QuestionPicture) => (p.viewport === 'desktop' ? { ...p, revision: '0a0b0c0d', expired: true } : p)
    const view = await openWith({ ...chart, current_revision: '7bd31ae0', current_dirty: false, options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map(kept) })) })
    expect(view.queryByText('Pictures out of date')).toBeNull()
  })

  it('stops Confirm when its read finds uncommitted changes, and shows them', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openWith({ ...chart, current_revision: '7bd31ae0' })
    await settled()
    vi.mocked(api.attentionList).mockResolvedValue({ items: listing({ ...chart, current_revision: '7bd31ae0', current_dirty: true }) })
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('The session has uncommitted changes since 7bd31ae. These pictures were taken before them.')).toBeDefined()
    expect(view.getByText('This decision changed. Review it again.')).toBeDefined()
    await settled()
    expect(send).not.toHaveBeenCalled()
  })
})

describe('Focus actions and pictures in reach', () => {
  it.each([1440, 390])('pins the actions on a solid ground at %i and keeps what scrolls into view above them', async (width) => {
    const height = vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.hasAttribute('data-actions') ? 132 : 0
    })
    onTestFinished(() => height.mockRestore())
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', { ...chart, current_revision: '9c42f06aa' }) : item)), 'q-chart')
    atViewport(width)
    const view = await screen.findByRole('region', { name: `Review ${chart.text}` })
    const scroller = view.querySelector('[data-actions]')!.closest<HTMLElement>('[data-pinned-actions]')!
    expect(scroller.className).toContain('overflow-y-auto')
    expect(scroller.className).toContain('[&_[data-actions]]:sticky')
    expect(scroller.className).toContain('[&_[data-actions]]:bg-canvas')
    // The row's ground reaches past the scroller's bottom padding, so nothing shows below it.
    expect(scroller.className).toContain('[&_[data-actions]]:-bottom-6 [&_[data-actions]]:pb-9')
    expect(scroller.className).not.toContain('[&_[data-actions]]:bottom-0')
    expect(scroller.className).toContain('scroll-pb-[calc(var(--actions-height,6rem)+0.75rem)]')
    expect(scroller.style.getPropertyValue('--actions-height')).toBe('132px')
  })

  it('opens Zoom at Fit and says how large Fit shows the picture', async () => {
    const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return (this.getAttribute('aria-label')?.endsWith('picture, zoomed') ? { width: 440, height: 300 } : { width: 0, height: 0 }) as DOMRect
    })
    onTestFinished(() => rect.mockRestore())
    const sized = (p: QuestionPicture) => ({ ...p, width: 880, height: 480 })
    const shaped = { ...chart, options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map(sized) })) }
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', shaped) : item)), 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('button', { name: 'Zoom Hourly map' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'B, Hourly map' }))
    expect(dialog.getByText('50%')).toBeDefined()
    expect(dialog.getByRole('button', { name: 'Fit' })).toHaveProperty('disabled', true)
    expect(dialog.getByRole('button', { name: 'Zoom out' })).toHaveProperty('disabled', true)
    fireEvent.click(dialog.getByRole('button', { name: 'Zoom in' }))
    expect(dialog.getByText('100%')).toBeDefined()
    expect(dialog.getByRole('button', { name: 'Fit' })).toHaveProperty('disabled', false)
  })

  it.each([['in', '150%'], ['out', '100%']])('zooms %s from a Fit larger than full size to the next step that way', async (way, next) => {
    const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return (this.getAttribute('aria-label')?.endsWith('picture, zoomed') ? { width: 1250, height: 700 } : { width: 0, height: 0 }) as DOMRect
    })
    onTestFinished(() => rect.mockRestore())
    const sized = (p: QuestionPicture) => ({ ...p, width: 880, height: 480 })
    const shaped = { ...chart, options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map(sized) })) }
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', shaped) : item)), 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('button', { name: 'Zoom Hourly map' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'B, Hourly map' }))
    expect(dialog.getByText('142%')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: `Zoom ${way}` }))
    expect(dialog.getByText(next)).toBeDefined()
  })

  it('scrolls a control focused behind the pinned actions clear of them, and nothing for a control in them', async () => {
    const view = within(await openChart().then(() => screen.getByRole('region', { name: `Review ${chart.text}` })))
    const row = screen.getByRole('region', { name: `Review ${chart.text}` }).querySelector<HTMLElement>('[data-actions]')!
    const scroller = row.closest<HTMLElement>('[data-pinned-actions]')!
    const scrolled = vi.fn()
    scroller.scrollBy = scrolled
    const at = (el: HTMLElement, top: number, bottom: number) => vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({ top, bottom } as DOMRect)
    at(row, 700, 790)
    const zoom = view.getByRole('button', { name: 'Zoom Hourly map' })
    at(zoom, 706, 750)
    act(() => zoom.focus())
    expect(scrolled.mock.calls).toEqual([[{ top: 62 }]])
    const words = view.getByRole('button', { name: 'Answer in words' })
    at(words, 720, 764)
    act(() => words.focus())
    expect(scrolled).toHaveBeenCalledTimes(1)
  })

  it('shows the top of the phone picture at the desktop picture\'s height in Compare', async () => {
    const sized = (p: QuestionPicture) => ({ ...p, ...(p.viewport === 'phone' ? { width: 390, height: 1600 } : { width: 1440, height: 900 }) })
    const shaped = { ...chart, options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map(sized) })) }
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', shaped) : item)), 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('radio', { name: 'Compare desktop and phone' }))
    const phone = await view.findByRole('img', { name: 'B, Hourly map, Phone, picture 1 of 1' })
    // As wide as its column from the top, whatever its height: only what falls below the shared height is cut.
    expect(phone.className).toContain('absolute inset-x-0 top-0 h-auto w-full')
    expect(phone.className).not.toContain('object-cover')
    expect(phone.parentElement!.style.aspectRatio).toBe('')
    expect(phone.parentElement!.className).toContain('overflow-hidden')
    const figure = phone.closest('figure')!
    expect(figure.className).toContain('row-span-full grid grid-cols-[minmax(0,1fr)] grid-rows-subgrid')
    expect(figure.parentElement!.className).toContain('grid-cols-[minmax(0,2fr)_minmax(0,1fr)]')
    expect(figure.parentElement!.className).toContain('grid-rows-[auto_auto]')
  })

  it('gives a paged picture in Compare a row of its own below the shared picture height', async () => {
    const more = { ...chart, options: chart.options!.map((option) => ({ ...option, pictures: [...option.pictures!, { ...option.pictures!.find((p) => p.viewport === 'desktop')!, artifact_id: `${option.id}-desktop-2` }] })) }
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', more) : item)), 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('radio', { name: 'Compare desktop and phone' }))
    const next = await view.findByRole('button', { name: 'Next picture' })
    const figure = next.closest('figure')!
    expect(figure.className).toContain('grid-rows-subgrid')
    // One column no wider than its share, and a pager of icons that wraps, so a narrow column keeps its picture inside it.
    expect(figure.className).toContain('grid-cols-[minmax(0,1fr)]')
    expect(next.textContent).toBe('')
    expect(next.parentElement!.className).toContain('flex-wrap')
    expect(figure.parentElement!.className).toContain('grid-rows-[auto_auto_auto]')
  })

  it('keeps a phone picture that failed to load, and its Retry, in the flow of Compare, not cropped', async () => {
    // Its own artifact, as reads are kept per artifact.
    const broken = { ...chart, options: chart.options!.map((option) => ({ ...option, pictures: option.pictures!.map((p) => (p.viewport === 'phone' ? { ...p, artifact_id: `${p.artifact_id}-broken` } : p)) })) }
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', broken) : item)), 'q-chart')
    vi.mocked(api.devArtifactDownload).mockImplementation(async (params) => {
      if (JSON.stringify(params).includes('-broken')) throw new Error('artifact store unavailable')
      return new Blob(['png'])
    })
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('radio', { name: 'Compare desktop and phone' }))
    const failed = (await view.findByText('Could not load this picture')).parentElement!
    expect(failed.className).not.toContain('absolute')
    expect(within(failed).getByRole('button', { name: 'Retry' })).toBeDefined()
    // An error names a path without spaces; it breaks anywhere rather than run past a narrow column.
    expect(within(failed).getByText(/artifact store unavailable/).className).toContain('wrap-anywhere')
    // Outside Compare's cropped column the panel wraps as before.
    fireEvent.click(view.getByRole('radio', { name: 'Phone' }))
    const alone = await view.findByText(/artifact store unavailable/)
    expect(alone.className).toContain('break-words')
    expect(alone.className).not.toContain('wrap-anywhere')
  })

  it('scrolls the focused control clear of the actions when a layout change moves it under them, and not one below them', async () => {
    const resized = resizes()
    await openChart()
    const section = screen.getByRole('region', { name: `Review ${chart.text}` })
    const row = section.querySelector<HTMLElement>('[data-actions]')!
    const scroller = row.closest<HTMLElement>('[data-pinned-actions]')!
    const scrolled = vi.fn()
    scroller.scrollBy = scrolled
    const at = (el: HTMLElement, top: number, bottom: number) => vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({ top, bottom } as DOMRect)
    at(row, 700, 790)
    const a = within(section).getByRole('radio', { name: 'A, Daily bars' })
    at(a, 600, 650)
    act(() => a.focus())
    expect(scrolled).not.toHaveBeenCalled()
    at(a, 720, 770)
    resized(section)
    expect(scrolled.mock.calls).toEqual([[{ top: 82 }]])
    at(a, 800, 850)
    resized(row)
    expect(scrolled).toHaveBeenCalledTimes(1)
  })

  it('leaves a control where the person scrolled it behind the actions, and corrects only what a layout change adds', async () => {
    const resized = resizes()
    await openChart()
    const section = screen.getByRole('region', { name: `Review ${chart.text}` })
    const row = section.querySelector<HTMLElement>('[data-actions]')!
    const scroller = row.closest<HTMLElement>('[data-pinned-actions]')!
    const scrolled = vi.fn()
    scroller.scrollBy = scrolled
    const at = (el: HTMLElement, top: number, bottom: number) => vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({ top, bottom } as DOMRect)
    at(row, 700, 790)
    const compare = within(section).getByRole('radio', { name: 'Compare desktop and phone' })
    at(compare, 600, 650)
    act(() => compare.focus())
    at(compare, 720, 770)
    fireEvent.scroll(scroller)
    resized(section)
    expect(scrolled).not.toHaveBeenCalled()
    at(compare, 740, 790)
    resized(section)
    expect(scrolled.mock.calls).toEqual([[{ top: 20 }]])
  })

  it('measures the pinned actions again each time they change size', async () => {
    const resized = resizes()
    let tall = 132
    const height = vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.hasAttribute('data-actions') ? tall : 0
    })
    onTestFinished(() => height.mockRestore())
    await openChart()
    const row = screen.getByRole('region', { name: `Review ${chart.text}` }).querySelector<HTMLElement>('[data-actions]')!
    const scroller = row.closest<HTMLElement>('[data-pinned-actions]')!
    expect(scroller.style.getPropertyValue('--actions-height')).toBe('132px')
    tall = 184
    resized(row)
    expect(scroller.style.getPropertyValue('--actions-height')).toBe('184px')
  })

  it('reads a phone picture without a size as Fit, not at the last picture\'s scale, and steps once it loads', async () => {
    zoomArea(1250, 700)
    const phoneUnsized = { ...sizedChart, options: sizedChart.options!.map((option) => ({ ...option, pictures: option.pictures!.map((p) => (p.viewport === 'phone' ? { ...p, width: undefined, height: undefined } : p)) })) }
    await showNeedsYou(all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', phoneUnsized) : item)), 'q-chart')
    const view = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(view.getByRole('button', { name: 'Zoom Hourly map' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'B, Hourly map' }))
    const loaded = (img: HTMLElement, width: number, height: number) => {
      Object.defineProperties(img, { naturalWidth: { value: width }, naturalHeight: { value: height } })
      fireEvent.load(img)
    }
    loaded(await dialog.findByRole('img', { name: 'b chart, desktop' }), 880, 480)
    expect(dialog.getByText('142%')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Phone' }))
    const phone = await dialog.findByRole('img', { name: 'b chart, phone' })
    expect(dialog.getAllByText('Fit')).toHaveLength(2)
    expect(dialog.getByRole('button', { name: 'Zoom in' })).toHaveProperty('disabled', true)
    expect(dialog.getByRole('button', { name: 'Zoom out' })).toHaveProperty('disabled', true)
    // Its height limits Fit: 700 / 844 of full size.
    loaded(phone, 390, 844)
    expect(dialog.getByText('83%')).toBeDefined()
    expect(dialog.getByRole('button', { name: 'Zoom out' })).toHaveProperty('disabled', true)
    fireEvent.click(dialog.getByRole('button', { name: 'Zoom in' }))
    expect(dialog.getByText('100%')).toBeDefined()
  })
})
