import { render, screen } from '@testing-library/react'
import { RunRetention } from '@/components/run-retention'
import { useStore } from '@/store'
import { run, serverInfo } from '@/test/fixtures'

const reopen = /Resume continues in this sandbox until .*Then the sandbox is deleted, but the branch and chat history stay(, and Resume starts a new sandbox on the branch)?\. Resuming and closing it again sets a new date\./
const until = '2026-10-18T23:34:23Z'

describe('run retention', () => {
  beforeEach(() => useStore.setState({ info: { ...serverInfo, features: ['sandbox'] } }))
  afterEach(() => useStore.setState({ info: null, capabilities: null }))

  it('mentions Resume only for a run that can be resumed', () => {
    const closed = render(
      <RunRetention run={run({ status: 'merged', reason: 'closed; retained container', container_retained_until: until })} />,
    )
    expect(screen.getByText(reopen)).toBeDefined()
    closed.unmount()

    render(
      <RunRetention run={run({ status: 'completed', mode: 'headless', reason: 'agent reported success; retained container', container_retained_until: until })} />,
    )
    expect(screen.getByText(/Runtime grace ends/)).toBeDefined()
    expect(screen.queryByText(reopen)).toBeNull()
  })

  it('promises a new sandbox after the kept one is deleted only on a server that reports the sandbox', () => {
    const kept = render(<RunRetention run={run({ status: 'merged', container_retained_until: until, sandbox: { state: 'asleep' } })} />)
    expect(screen.getByText(/the branch and chat history stay, and Resume starts a new sandbox on the branch\./)).toBeDefined()
    kept.unmount()

    useStore.setState({ info: { ...serverInfo, features: [] }, capabilities: { methods: ['*'] } as never })
    render(<RunRetention run={run({ status: 'merged', container_retained_until: until })} />)
    expect(screen.getByText(reopen)).toBeDefined()
    expect(screen.queryByText(/Resume starts a new sandbox/)).toBeNull()
  })

  it('says a stopped sandbox keeps its disks and a paused one holds memory', () => {
    const closed = { status: 'merged', reason: 'closed; retained container', container_retained_until: until } as const
    const stopped = render(<RunRetention run={run({ ...closed, asleep_since: until })} />)
    expect(screen.getByText(/The stopped sandbox keeps only its disks; running processes do not come back\./)).toBeDefined()
    stopped.unmount()

    render(<RunRetention run={run(closed)} />)
    expect(screen.getByText(/The paused sandbox keeps holding memory meanwhile\./)).toBeDefined()
  })
})
