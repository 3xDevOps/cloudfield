import { render, screen } from '@testing-library/react'
import type { SessionRequest } from '@/lib/session-types'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { RequestDock } from '@/routes/run/request-dock'
import { useStore } from '@/store'
import { run } from '@/test/fixtures'
import type { RunRecord } from '@/store/runs'

const session: RunRecord = { ...run(), stateChangedAt: '2026-08-14T10:02:00Z', stateChangedAtEstimated: false }

vi.mock('@/routes/run/session-requests', () => ({
  SessionRequestCard: ({ request, meta }: { request: SessionRequest; meta?: React.ReactNode }) => (
    <div role="group" aria-label={request.title}>{meta}</div>
  ),
}))

const request = (id: string, title: string): SessionRequest => ({ id, kind: 'permission', title, status: 'pending' })
const first = request('req_a', 'go vet ./...')
const named = request('req_b', 'go test ./...')
const agent = {} as AgentTerminal

beforeEach(() => {
  useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'session', request: named.id } } })
})

afterEach(() => {
  useStore.setState(useStore.getInitialState(), true)
})

describe('the request dock opened from a Needs you card', () => {
  it('waits for the caught-up list before choosing, so a cached list without the named request does not win', () => {
    const { rerender } = render(<RequestDock run={session} requests={[first]} caughtUp={false} seen={false} agent={agent} />)
    rerender(<RequestDock run={session} requests={[first, named]} caughtUp seen agent={agent} />)
    expect(screen.getByRole('group', { name: named.title })).toBeDefined()
    expect(screen.getByText('2 of 2')).toBeDefined()
  })

  it('says the named request ended once the caught-up list does not hold it', () => {
    const { rerender } = render(<RequestDock run={session} requests={[]} caughtUp={false} seen={false} agent={agent} />)
    expect(screen.queryByText('The request you opened from Needs you is no longer waiting.')).toBeNull()
    rerender(<RequestDock run={session} requests={[first]} caughtUp seen agent={agent} />)
    expect(screen.getByText('The request you opened from Needs you is no longer waiting.')).toBeDefined()
    expect(screen.getByRole('group', { name: first.title })).toBeDefined()
  })
})

describe('the request dock on a return visit', () => {
  it('shows the requests read last time at once while the stream catches up', () => {
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'session' } } })
    render(<RequestDock run={session} requests={[first]} caughtUp={false} seen agent={agent} />)
    expect(screen.getByRole('group', { name: first.title })).toBeDefined()
  })
})
