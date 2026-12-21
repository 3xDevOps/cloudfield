import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { PlanEntries } from '@/components/ui/session-blocks'
import type { SessionItem, SessionState } from '@/lib/session-types'
import { PlanBar } from '@/routes/run/plan-bar'
import { SessionTray } from '@/routes/run/session-tray'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { item, resetItems, state } from '@/test/acp-stream'
import { run } from '@/test/fixtures'

type Plan = NonNullable<SessionState['plan']>

const plan: Plan = [
  { content: 'Read the billing module', status: 'completed' },
  { content: 'Run the tests', status: 'in_progress' },
  { content: 'Round totals to cents', status: 'pending' },
]

function seed(entries: Plan | undefined, status: 'running' | 'completed' = 'running') {
  resetItems()
  const record = toRecord(run({ id: 'run_1', mode: 'acp', acp: true, status }))
  useStore.setState({ runs: { [record.id]: record }, acpSessions: {}, expandedRows: {} })
  useStore.getState().acpAck('run_1', { ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: state({ turn_in_flight: true, plan: entries }) })
}

const bar = () => screen.queryByRole('region', { name: 'To-dos' })
const send = (it: SessionItem) => act(() => useStore.getState().acpFrames('run_1', [{ seq: it.seq, item: it }]))

describe('PlanBar', () => {
  it('stays out without a list, once every entry is done, or once the run ends', () => {
    for (const [entries, status] of [
      [undefined, 'running'],
      [plan.map((entry) => ({ ...entry, status: 'completed' })), 'running'],
      [plan, 'completed'],
    ] as const) {
      seed(entries, status)
      const { unmount } = render(<PlanBar runID="run_1" />)
      expect(bar()).toBeNull()
      unmount()
    }
  })

  it('names the count and the entry in progress, or the next one, on one toggle', () => {
    seed(plan)
    render(<PlanBar runID="run_1" />)
    const toggle = within(bar()!).getByRole('button', { name: 'To-dos, 1 of 3 done, now: Run the tests' })
    expect(toggle.textContent).toContain('To-dos 1 of 3')
    expect(within(toggle).getByText('Run the tests'), 'the entry shows beside the count').toBeDefined()
    expect(toggle.getAttribute('aria-expanded')).toBe('false')

    send(item('plan', 1, { plan: plan.map((entry) => ({ ...entry, status: entry.status === 'in_progress' ? 'completed' : entry.status })) }))
    expect(within(bar()!).getByRole('button', { name: 'To-dos, 2 of 3 done, next: Round totals to cents' })).toBeDefined()
  })

  it('opens the whole list above the toggle, names only the count while open, and remembers it', () => {
    seed(plan)
    render(<PlanBar runID="run_1" />)
    const toggle = within(bar()!).getByRole('button', { name: /^To-dos/ })
    expect(within(bar()!).queryByRole('list')).toBeNull()

    fireEvent.click(toggle)
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    expect(within(bar()!).getByRole('button', { name: 'To-dos, 1 of 3 done' })).toBe(toggle)
    expect(toggle.textContent).not.toContain('Run the tests')
    const list = within(bar()!).getByRole('list', { name: 'To-dos' })
    expect(within(list).getAllByRole('listitem').map((row) => row.textContent)).toEqual(plan.map((entry) => entry.content))
    expect(within(list).getAllByRole('listitem').map((row) => row.getAttribute('aria-current'))).toEqual([null, 'step', null])
    expect(toggle.compareDocumentPosition(list) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy()
    // The open list takes the tray's first row, above every item, so no item moves when another's list opens.
    expect(bar()!.className).toBe('contents')
    expect(document.getElementById(toggle.getAttribute('aria-controls')!)!.className).toContain('row-start-1')
    expect(useStore.getState().expandedRows.run_1).toEqual({ 'plan-bar': true })
  })

  it('closes the other open lists as it opens, and shows no work once the turn ends', () => {
    seed(plan)
    useStore.setState({ expandedRows: { run_1: { 'agents-bar': true } }, changesOpen: { run_1: true } })
    render(<PlanBar runID="run_1" />)
    fireEvent.click(screen.getByRole('button', { name: /^To-dos, 1 of 3 done, now:/ }))
    expect(useStore.getState().expandedRows.run_1).toEqual({ 'agents-bar': false, 'plan-bar': true })
    expect(useStore.getState().changesOpen.run_1).toBeUndefined()
    fireEvent.click(screen.getByRole('button', { name: 'To-dos, 1 of 3 done' }))
    act(() => useStore.getState().acpAck('run_1', { ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: state({ turn_in_flight: false, plan }) }))
    expect(screen.getByRole('button', { name: /^To-dos, 1 of 3 done, next:/ })).toBeTruthy()
  })

  it('opens a long list whole, centred on the entry in progress', () => {
    const long: Plan = Array.from({ length: 30 }, (_, index) => ({
      content: `Step ${index + 1}`,
      status: index < 24 ? 'completed' : index === 24 ? 'in_progress' : 'pending',
    }))
    seed(long)
    render(<PlanBar runID="run_1" />)
    // Rows 24px tall from the top of a 192px box.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const at = this.tagName === 'LI' ? [...this.parentElement!.children].indexOf(this) : -1
      return at < 0 ? new DOMRect(0, 0, 400, 192) : new DOMRect(0, at * 24, 400, 24)
    })
    const toggle = within(bar()!).getByRole('button', { name: /^To-dos, 24 of 30 done/ })
    fireEvent.click(toggle)
    expect(within(bar()!).getAllByRole('listitem')).toHaveLength(30)
    expect(within(bar()!).queryByRole('button', { name: /^Show \d+ more$/ })).toBeNull()
    expect(document.getElementById(toggle.getAttribute('aria-controls')!)!.scrollTop).toBe(24 * 24 - (192 - 24) / 2)
  })

  it('stays out of a Standard session\'s tray, even with a list left from Enhanced', () => {
    seed(plan)
    render(<SessionTray run={toRecord(run({ id: 'run_1', mode: 'tui', acp: false }))} go={() => {}} changes={false} active openDetails={() => {}} repo={{ checkout: '', base: '' }} onBranch={() => {}} />)
    expect(bar()).toBeNull()
  })

  it('keeps the tray\'s last column, Changes and Review, at its whole width beside a long branch and to-do', () => {
    seed(plan)
    for (const branch of ['cloudfield/add-rate-limiting-to-the-public-api-so-e', '']) {
      const { container, unmount } = render(<SessionTray run={toRecord(run({ id: 'run_1', mode: 'acp', acp: true, branch }))} go={() => {}} changes active openDetails={() => {}} repo={{ checkout: branch, base: '' }} onBranch={() => {}} />)
      // jsdom lays nothing out: an `auto` last column shares space with the truncating ones and Review spills past the box.
      const columns = container.querySelector('[data-slot=composer-tray]')!.className.match(/grid-cols-\[[^\]]*\]/g)!
      expect(columns.map((track) => track.split('_').at(-1))).toEqual(columns.map(() => 'max-content]'))
      unmount()
    }
  })

  it('follows the main agent, not a subagent, and leaves once the list is emptied', () => {
    seed(plan)
    render(<PlanBar runID="run_1" />)
    send(item('plan', 1, { plan: [{ content: 'Grep the callers', status: 'in_progress' }], plan_parent_id: 'task_1' }))
    expect(within(bar()!).getByRole('button', { name: /now: Run the tests$/ })).toBeDefined()

    send(item('plan', 1))
    expect(bar()).toBeNull()
  })
})

describe('PlanEntries', () => {
  it('folds a transcript list after 20 entries', () => {
    const long: Plan = Array.from({ length: 25 }, (_, index) => ({ content: `Step ${index + 1}`, status: 'pending' }))
    render(<PlanEntries entries={long} live={false} />)
    expect(screen.getAllByRole('listitem')).toHaveLength(20)
    fireEvent.click(screen.getByRole('button', { name: 'Show 5 more' }))
    expect(screen.getAllByRole('listitem')).toHaveLength(25)
  })
})
