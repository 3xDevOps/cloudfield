import { act, cleanup, render, screen, within } from '@testing-library/react'
import type * as apiModule from '@/lib/api'
import { lookupRoute } from '@/routes/registry'
import '@/routes/run'
import { useStore } from '@/store'
import { item, resetItems, ScriptedSession, say, tool } from '@/test/acp-stream'
import { alice, run, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

function Harness() {
  const View = lookupRoute('run')!
  const params = useStore((s) => s.route.params)
  return <View params={params} />
}

class SizedObserver {
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    const height = (target as HTMLElement).style.overflowY ? 4000 : 24
    const box = [{ blockSize: height, inlineSize: 736 }]
    this.callback([{ target, contentRect: { height, width: 736 }, borderBoxSize: box, contentBoxSize: box } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
  }
  unobserve() {}
  disconnect() {}
}

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  resetItems()
  useStore.setState({
    runs: {},
    info: serverInfo,
    members: { [alice.id]: alice },
    workspaces: { [workspace.id]: workspace },
    acpSessions: {},
    expandedRows: {},
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
  })
})

afterEach(async () => {
  cleanup()
  await Promise.resolve()
  useStore.setState(useStore.getInitialState(), true)
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

// internal/acphost/conn.go writes this notice when it dismisses Codex's
// async questions; the questions are Codex's own text.
it('shows a dismissed Codex question on its own row, its text never a link', async () => {
  useStore.getState().upsertRun(run({ mode: 'acp', acp: true }))
  useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'session' } } })
  render(<Harness />)
  const socket = new ScriptedSession(StubSocket.opened.filter((s) => s.url.includes('/ws/acp/run_1')).at(-1)!)
  act(() => socket.open({}, [
    item('turn_start', 1),
    say(1, 'user', 'ship it'),
    item('notice', 1, { notice: { severity: 'warning', title: 'Codex question dismissed', description: 'Why.\nCodex asked:\n"Keep the [cache](?run=other)?"' } }),
    tool(1, 'r1', 'read', 'Read a.go', 'completed', { locations: [{ path: 'a.go' }] }),
    say(1, 'assistant', 'Done.'),
    item('turn_end', 1, { stop_reason: 'end_turn' }),
  ]))
  const log = await screen.findByRole('log', { name: 'Chat' })
  const detail = await within(log).findByText(/Keep the \[cache\]\(\?run=other\)\?/)
  expect(within(detail).queryByRole('link')).toBeNull()
  const row = within(log).getByText('Codex question dismissed').closest('[data-slot="event-row"]')!
  // A warning, not something that waits on the person: the warning triangle, never the moving Needs you mark.
  expect(row.querySelector('svg.text-state-warning')).not.toBeNull()
  expect(row.querySelector('[data-slot="status-mark"]')).toBeNull()
})
