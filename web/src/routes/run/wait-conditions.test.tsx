import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Api } from '@/lib/api'
import { clockTime } from '@/lib/format'
import type { Run, WaitCondition } from '@/lib/types'
import { WaitConditions } from '@/routes/run/wait-conditions'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

const minute = 60_000

function ago(ms: number): string {
  return new Date(Date.now() - ms).toISOString()
}

function wait(over: Partial<WaitCondition>): WaitCondition {
  return {
    id: 'wait_1', revision: 2, spec: 'pr:acme/api#582:checks', kind: 'pr_checks', repo: 'acme/api', number: 582,
    state: 'pending', observed: { pr_state: 'open', head_sha: '0123456789abcdef', checks: { passed: 4, failed: 0, pending: 1, cancelled: 0, required_only: true } },
    summary: '', consecutive_failures: 0, delivery_attempts: 0, expires_at: ago(-7 * 24 * 60 * minute),
    created_at: ago(20 * minute), last_checked_at: ago(minute), source_checked_at: ago(minute), next_check_at: ago(-minute), ...over,
  }
}

function setUp(target: Run, methods = ['*']) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: serverInfo,
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    runs: { [target.id]: toRecord(target), run_2: toRecord(run({ id: 'run_2', title: 'Migrate the store' })) },
    capabilities: { gateway: 'remote', methods, ws: [] },
  }, true)
}

describe('waiting until', () => {
  it('lists each condition with what the server saw, its errors and delivery, and cancels a pending one', async () => {
    const user = userEvent.setup()
    const waiting = run({
      wait_conditions: [
        wait({ id: 'wait_old', revision: 1, spec: 'run:run_2:finished', kind: 'run_finished', repo: undefined, number: undefined, run_id: 'run_2',
          state: 'resolved', outcome: 'completed', observed: {}, resolved_at: ago(30 * minute), delivered_at: ago(29 * minute), next_check_at: undefined }),
        wait({ summary: 'deploy-preview has not reported', consecutive_failures: 3, last_error: 'GitHub: 502 Bad Gateway', last_error_at: ago(minute), next_check_at: ago(5 * minute) }),
        wait({ id: 'wait_merge', spec: 'pr:acme/api#582:merged', kind: 'pr_merged', state: 'error', outcome: 'unreadable', observed: { checks: { passed: 0, failed: 0, pending: 0, cancelled: 0, required_only: false } },
          resolved_at: ago(2 * minute), delivery_attempts: 2, last_delivery_error: 'run inbox: run is paused', next_check_at: undefined }),
      ],
    })
    setUp(waiting)
    const runGet = vi.fn<Api['runGet']>()
    const client = fakeApi({ runGet, runWaitCancel: vi.fn<Api['runWaitCancel']>(async () => ({ wait: wait({ state: 'cancelled', ended_cause: 'cancelled', ended_by_member_id: alice.id }) })) })
    render(<WaitConditions run={toRecord(waiting)} inset={false} client={client} />)
    const section = screen.getByRole('region', { name: 'Waiting until' })
    const [checks, merge, old] = within(section).getAllByRole('listitem')
    expect(within(checks).getByRole('link', { name: 'acme/api#582' }).getAttribute('href')).toBe('https://github.com/acme/api/pull/582')
    expect(within(checks).getByText('checks finish')).toBeDefined()
    expect(checks.textContent).toContain('Required checks4 passed, 1 running')
    expect(checks.textContent).toContain('deploy-preview has not reported')
    expect(checks.textContent).toContain('3 in a row: GitHub: 502 Bad Gateway')
    // A next check already past is a copy the server has not republished, not a missed check.
    expect(checks.textContent).not.toContain('Next check')
    expect(within(merge).getByText('Unreadable', { exact: true })).toBeDefined()
    expect(merge.textContent).toContain('None reported yet')
    expect(merge.textContent).toContain('Not delivered after 2 attempts: run inbox: run is paused')
    expect(within(merge).queryByRole('button', { name: 'Cancel' })).toBeNull()
    expect(within(merge).getByRole('button', { name: 'Details for api#582' }).getAttribute('aria-expanded')).toBe('true')
    expect(within(old).getByRole('button', { name: 'Migrate the store' })).toBeDefined()
    expect(within(old).getByText('Completed', { exact: true })).toBeDefined()
    expect(old.textContent).not.toContain('finishes')
    expect(old.textContent).not.toContain('Delivered to the agent')
    await user.click(within(old).getByRole('button', { name: 'Details for Migrate the store' }))
    expect(old.textContent).toContain('Delivered to the agent')
    expect(old.textContent).not.toContain('Ended')

    await user.click(within(checks).getByRole('button', { name: 'Cancel' }))
    expect(client.runWaitCancel).toHaveBeenCalledWith('run_1', 'wait_1')
    await waitFor(() => expect(useStore.getState().runs.run_1?.wait_conditions?.find((w) => w.id === 'wait_1')?.state).toBe('cancelled'))
    expect(runGet).not.toHaveBeenCalled()
  })

  it('keeps what arrived while a cancel was pending, and drops a cancel answered after the server changed', async () => {
    const user = userEvent.setup()
    const waiting = run({ wait_conditions: [wait({})] })
    setUp(waiting)
    let answer!: (r: { wait: WaitCondition }) => void
    const client = fakeApi({ runWaitCancel: vi.fn<Api['runWaitCancel']>(() => new Promise((resolve) => { answer = resolve })) })
    render(<WaitConditions run={toRecord(waiting)} inset={false} client={client} />)
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    const newer = [wait({ id: 'wait_9', revision: 3, spec: 'pr:acme/api#582:merged', kind: 'pr_merged' })]
    useStore.getState().upsertRun(run({ wait_conditions: newer }))
    answer({ wait: wait({ state: 'cancelled', ended_cause: 'cancelled' }) })
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Cancelling…' })).toBeNull())
    expect(useStore.getState().runs.run_1?.wait_conditions).toEqual(newer)

    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    useStore.setState({ identityKey: 'another-server' })
    answer({ wait: wait({ state: 'cancelled', ended_cause: 'cancelled' }) })
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Cancelling…' })).toBeNull())
    expect(useStore.getState().runs.run_1?.wait_conditions).toEqual(newer)
  })

  it('folds a delivered good result to one line that names it once, and keeps a failed one open', async () => {
    const user = userEvent.setup()
    const resolved = { state: 'resolved', resolved_at: ago(10 * minute), delivered_at: ago(10 * minute), delivery_attempts: 1, next_check_at: undefined } as const
    const done = run({
      wait_conditions: [
        wait({ id: 'wait_merged', spec: 'pr:acme/api#582:merged', kind: 'pr_merged', ...resolved, outcome: 'merged', summary: 'acme/api#582 merged',
          observed: { pr_state: 'merged', head_sha: '0123456789abcdef', checks: { passed: 31, failed: 1, pending: 0, cancelled: 0, required_only: false } } }),
        wait({ id: 'wait_passed', revision: 1, spec: 'pr:acme/api#583:checks', number: 583, ...resolved, outcome: 'passed', summary: 'checks 5 passed on head commit 0123456 (required checks)',
          observed: { pr_state: 'merged', head_sha: '0123456789abcdef', checks: { passed: 5, failed: 0, pending: 0, cancelled: 0, required_only: true } } }),
        wait({ id: 'wait_failed', revision: 0, spec: 'pr:acme/api#584:checks', number: 584, ...resolved, outcome: 'failed', summary: 'checks 3 passed, 1 failed on head commit 0123456 (all checks)', detail: 'failing checks: "lint"',
          observed: { pr_state: 'open', head_sha: '0123456789abcdef', checks: { passed: 3, failed: 1, pending: 0, cancelled: 0, required_only: false } } }),
      ],
    })
    setUp(done)
    render(<WaitConditions run={toRecord(done)} inset={false} client={fakeApi()} />)
    expect(screen.getByText('Nothing is pending. The agent last waited on:')).toBeDefined()
    const [merged, passed, failed] = screen.getAllByRole('listitem')
    const link = within(merged).getByRole('link', { name: 'acme/api#582' })
    expect(link.textContent).toBe('api#582')
    expect(within(link).getByText('#582').classList.contains('whitespace-nowrap')).toBe(true)
    expect(merged.textContent?.match(/merge/gi)).toEqual(['Merge'])
    const details = within(merged).getByRole('button', { name: 'Details for api#582' })
    expect(details.getAttribute('aria-expanded')).toBe('false')
    expect(merged.textContent).not.toContain('Head commit')
    await user.click(details)
    expect(details.getAttribute('aria-expanded')).toBe('true')
    expect(merged.textContent).toContain('Checks31 passed, 1 failed')
    expect(merged.textContent).toContain('Delivered to the agent')
    expect(merged.textContent?.match(/merge/gi)).toEqual(['Merge'])
    expect(merged.textContent).not.toContain('Last verified')

    await user.click(within(passed).getByRole('button', { name: 'Details for api#583' }))
    expect(passed.textContent).toContain('Pull requestmerged')
    expect(passed.textContent).not.toContain('on head commit')

    expect(within(failed).getByRole('button', { name: 'Details for api#584' }).getAttribute('aria-expanded')).toBe('true')
    expect(failed.textContent).toContain('checks 3 passed, 1 failed on head commit 0123456 (all checks)')
    expect(failed.textContent).toContain('failing checks: "lint"')
    expect(failed.textContent).not.toContain('Pull request')
  })

  it('says a resolved condition was only written to the inbox while the session is still asleep', () => {
    const delivered = wait({ state: 'resolved', outcome: 'passed', resolved_at: ago(10 * minute), delivered_at: ago(10 * minute), delivery_attempts: 1, next_check_at: undefined })
    const refused = run({ wait_conditions: [delivered], asleep_since: ago(60 * minute), wake_error: 'wake the session: scheduler: insufficient host memory headroom', wake_error_since: ago(9 * minute) })
    setUp(refused)
    const { rerender } = render(<WaitConditions run={toRecord(refused)} inset={false} client={fakeApi()} />)
    const row = screen.getByRole('listitem', { name: delivered.spec })
    expect(row.textContent).toContain('the session has not started yet: wake the session: scheduler: insufficient host memory headroom')
    expect(row.textContent).toContain('Written to the inbox')
    const failure = within(row).getByText('wake the session: scheduler: insufficient host memory headroom')
    expect(failure.classList.contains('text-state-failed')).toBe(true)
    expect(failure.classList.contains('block')).toBe(true)
    const since = within(row).getByText(/^failing since/)
    expect(since.textContent).toBe('failing since 9 minutes ago')
    expect(since.classList.contains('block')).toBe(true)
    expect(row.textContent).not.toContain('Delivered')
    const asleep = run({ wait_conditions: [delivered], asleep_since: ago(60 * minute) })
    act(() => useStore.getState().upsertRun(asleep))
    rerender(<WaitConditions run={toRecord(asleep)} inset={false} client={fakeApi()} />)
    expect(row.textContent).toContain('the session has not started yet')
    expect(row.textContent).not.toContain('not started yet:')
    expect(row.textContent).not.toContain('failing since')
    expect(row.textContent).not.toContain('Delivered')
    const told = run({ wait_conditions: [delivered], asleep_since: ago(5 * minute) })
    act(() => useStore.getState().upsertRun(told))
    rerender(<WaitConditions run={toRecord(told)} inset={false} client={fakeApi()} />)
    fireEvent.click(within(row).getByRole('button', { name: 'Details for api#582' }))
    expect(row.textContent).toContain('Delivered to the agent')
    const returned = { ...delivered, delivery_attempts: 0 }
    const inReport = run({ wait_conditions: [returned], asleep_since: ago(60 * minute) })
    act(() => useStore.getState().upsertRun(inReport))
    rerender(<WaitConditions run={toRecord(inReport)} inset={false} client={fakeApi()} />)
    expect(row.textContent).toContain('Delivered to the agent')
    const awake = run({ wait_conditions: [delivered] })
    act(() => useStore.getState().upsertRun(awake))
    rerender(<WaitConditions run={toRecord(awake)} inset={false} client={fakeApi()} />)
    expect(row.textContent).toContain('Delivered to the agent')
  })

  it('folds a wait that resolves on screen unless the person toggled it, and names a session result once', async () => {
    const user = userEvent.setup()
    const merged = { spec: 'pr:acme/api#582:merged', kind: 'pr_merged' as const }
    const pending = run({ wait_conditions: [wait({ ...merged })] })
    setUp(pending)
    const { rerender } = render(<WaitConditions run={toRecord(pending)} inset={false} client={fakeApi()} />)
    const row = screen.getByRole('listitem')
    expect(row.textContent).toMatch(/Since.+Last checked1 minute ago.*Last verified1 minute ago.*Deadline/)
    const done = run({ wait_conditions: [wait({ ...merged, state: 'resolved', outcome: 'merged', observed: { pr_state: 'merged' }, resolved_at: ago(minute), delivered_at: ago(minute), next_check_at: undefined })] })
    rerender(<WaitConditions run={toRecord(done)} inset={false} client={fakeApi()} />)
    expect(within(row).getByRole('button', { name: 'Details for api#582' }).getAttribute('aria-expanded')).toBe('false')
    await user.click(within(row).getByRole('button', { name: 'Details for api#582' }))
    rerender(<WaitConditions run={toRecord(run({ wait_conditions: [{ ...done.wait_conditions![0]!, revision: 3 }] }))} inset={false} client={fakeApi()} />)
    expect(within(row).getByRole('button', { name: 'Details for api#582' }).getAttribute('aria-expanded')).toBe('true')

    const session = { spec: 'run:run_2:finished', kind: 'run_finished' as const, repo: undefined, number: undefined, run_id: 'run_2', state: 'resolved' as const, resolved_at: ago(minute), created_at: ago(20 * minute), next_check_at: undefined }
    rerender(<WaitConditions run={toRecord(run({ wait_conditions: [
      wait({ ...session, id: 'wait_ended', revision: 3, outcome: 'abandoned', observed: { run_status: 'abandoned' }, summary: 'run run_2 ended abandoned' }),
      wait({ ...session, id: 'wait_closed', outcome: 'merged', observed: { run_status: 'merged' }, summary: 'run run_2 was closed as merged by "Bob"' }),
    ] }))} inset={false} client={fakeApi()} />)
    const [ended, closed] = screen.getAllByRole('listitem')
    expect(ended!.textContent).toContain('Abandoned')
    expect(ended!.textContent).not.toContain('ended abandoned')
    expect(ended!.textContent).not.toContain('Session status')
    expect(closed!.textContent).toContain('closed as merged by "Bob"')
  })

  it('names each kind of condition, its command and who set a check-back', () => {
    const other = { repo: undefined, number: undefined, observed: {} }
    const at = ago(-2 * 60 * minute)
    const conditions = [
      wait({ id: 'w1', spec: 'checks:acme/api@release/1.2', kind: 'commit_checks', number: undefined }),
      wait({ id: 'w2', ...other, spec: 'run:run_2:reported', kind: 'run_reported', run_id: 'run_2' }),
      wait({ id: 'w3', ...other, spec: 'terminal:build:exited', kind: 'terminal_exited', observed: { command: 'make', started_at: ago(30 * minute) } }),
      wait({ id: 'w4', ...other, spec: 'time:24h', kind: 'time', expires_at: at, summary: 'check-back Cloudfield set while you wait on subsessions, due at 13:00:00Z on 2026-08-14' }),
      wait({ id: 'w5', ...other, spec: 'terminal:test:exited', kind: 'terminal_exited', state: 'resolved', outcome: 'exited', observed: { command: 'go', exit_code: 2 }, resolved_at: ago(minute), delivered_at: ago(minute) }),
    ]
    conditions.push(wait({ id: 'w6', ...other, spec: 'Only Ada can read this.', kind: 'pr_checks' }))
    const waiting = run({ wait_conditions: conditions })
    setUp(waiting)
    render(<WaitConditions run={toRecord(waiting)} inset={false} client={fakeApi()} />)
    const row = (spec: string) => screen.getByRole('listitem', { name: spec }).textContent
    expect(row('checks:acme/api@release/1.2')).toMatch(/^api@release\/1\.2checks finishPending/)
    expect(row('run:run_2:reported')).toMatch(/^Migrate the storereportsPending/)
    expect(row('terminal:build:exited')).toMatch(/^Terminal buildexitsPending.*Commandmake, running since/)
    expect(row('time:24h')).toContain(`${clockTime(at)}PendingSet by Cloudfield, so the agent looks at its subsessions again.Since`)
    expect(row('time:24h')).not.toMatch(/while you wait|Last checked/)
    expect(row('Only Ada can read this.')).toMatch(/^A pull request's checksPending/)
    expect(row('terminal:test:exited')).toMatch(/Exited.*Exit status2/)
  })

  it.each([
    ['running since', {}, {}],
    ['started', { paused: true }, {}],
    ['started', { asleep_since: ago(5 * minute) }, {}],
    ['started', {}, { consecutive_failures: 2 }],
  ])('says a pending command is %s where the session is %o and its condition %o', (words, session, condition) => {
    const command = wait({ spec: 'terminal:build:exited', kind: 'terminal_exited', repo: undefined, number: undefined, observed: { command: 'make', started_at: ago(30 * minute) }, ...condition })
    const waiting = run({ wait_conditions: [command], ...session })
    setUp(waiting)
    render(<WaitConditions run={toRecord(waiting)} inset={false} client={fakeApi()} />)
    expect(screen.getByRole('listitem').textContent).toContain(`Commandmake, ${words} `)
  })

  it('shows a target only ever read with failures as not yet verified', () => {
    const failing = run({ wait_conditions: [wait({ source_checked_at: undefined, consecutive_failures: 1, last_error: 'GitHub: 502 Bad Gateway' })] })
    setUp(failing)
    render(<WaitConditions run={toRecord(failing)} inset={false} client={fakeApi()} />)
    expect(screen.getByRole('region', { name: 'Waiting until' }).textContent).toContain('Last verifiedNot yet')
  })

  it('offers no Cancel on a server without run.wait.cancel, and nothing for a run that never waited', () => {
    const waiting = run({ wait_conditions: [wait({})] })
    setUp(waiting, ['run.get'])
    const { rerender } = render(<WaitConditions run={toRecord(waiting)} inset={false} client={fakeApi()} />)
    expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull()
    const cancelled = run({ wait_conditions: [wait({ state: 'cancelled', ended_cause: 'cancelled', ended_by_member_id: bob.id })] })
    rerender(<WaitConditions run={toRecord(cancelled)} inset={false} client={fakeApi()} />)
    expect(screen.getByText('Cancelled by Bob')).toBeDefined()
    rerender(<WaitConditions run={toRecord(run({ wait_conditions: [wait({ state: 'cancelled', ended_cause: 'cancelled', ended_by_member_id: alice.id })] }))} inset={false} client={fakeApi()} />)
    expect(screen.getByText('Cancelled by you')).toBeDefined()
    rerender(<WaitConditions run={toRecord(run())} inset={false} client={fakeApi()} />)
    expect(screen.queryByRole('region', { name: 'Waiting until' })).toBeNull()
  })
})
