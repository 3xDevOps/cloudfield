import { cleanup, render, screen, within } from '@testing-library/react'
import { describeEvent } from '@/components/event-words'
import { FeedEntry } from '@/components/feed-entry'
import { isReread, typeLabel } from '@/lib/events'
import type { Event } from '@/lib/types'
import { EventRow } from '@/routes/activity/event-row'
import { useStore } from '@/store'
import { alice, bob, run } from '@/test/fixtures'

function event(type: string, payload: unknown, actor = alice.id): Event {
  return { id: 'e1', seq: 1, time: '2026-08-14T11:00:00Z', workspace_id: 'wsp_1', run_id: 'run_1', actor_id: actor, type, payload }
}

function words(type: string, payload: unknown, actor?: string): string {
  const { container } = render(<>{describeEvent(event(type, payload, actor))}</>)
  const text = container.textContent ?? ''
  cleanup()
  return text
}

beforeEach(() => {
  useStore.setState({ members: { [alice.id]: alice, [bob.id]: bob }, info: { member: bob } as never })
  useStore.getState().upsertRun(run({ id: 'run_planner', title: 'Planner' }))
  useStore.getState().upsertRun(run({ id: 'run_backend', title: 'Backend' }))
})

describe('event words', () => {
  it('says a diff is not current, with the error, instead of counting no files', () => {
    const line = words('run.diff', { files: null, not_current: { since: '2026-08-14T10:06:00Z', error: 'git diff: exit status 128' } })
    expect(line).toMatch(/^Diff not current since .*: git diff: exit status 128$/)
    expect(words('run.diff', { files: [{ path: 'a.ts', additions: 1, deletions: 0 }] })).toBe('1 file changed')
  })

  it('keeps an unknown reason exactly as the server wrote it', () => {
    expect(words('run.status', { to: 'failed', reason: 'disk quota exceeded' })).toContain('disk quota exceeded')
  })

  it("words a sleep row by what the event records, not the session's mode now", () => {
    const exited = 'the agent exited with code 0'
    const lost = 'restore conversation sess-1: Session not found'
    useStore.getState().upsertRun(run({ id: 'run_1', mode: 'acp', acp: true }))
    expect(words('run.sleep', { conversation_error: exited, agent: 'stopped' })).toBe(`Agent not running: ${exited}`)
    expect(words('run.sleep', { agent: 'running' })).toBe('Agent running')
    expect(words('run.status', { to: 'needs-attention', state: 'waiting', reason: `agent not running: ${exited}` })).toBe(`Agent not running: ${exited}`)
    useStore.getState().upsertRun(run({ id: 'run_1', mode: 'tui' }))
    expect(words('run.sleep', { conversation_error: lost })).toBe(`Conversation not restored: ${lost}`)
    expect(words('run.sleep', {})).toBe('Awake')
  })

  it('words a sleep row by its sandbox while an end removes it, after it is gone, and while one starts', () => {
    expect(words('run.sleep', { sandbox: { state: 'ending', step: 'Saving work' } })).toBe('Closing: saving work')
    expect(words('run.sleep', { asleep_since: '2026-08-14T10:00:00Z', sandbox: { state: 'ending', step: 'Removing the sandbox' } })).toBe('Closing: removing the sandbox')
    expect(words('run.sleep', { asleep_since: '2026-08-14T10:00:00Z', sandbox: { state: 'releasing', step: 'Saving work' } })).toBe('Freeing the sandbox: saving work')
    expect(words('run.sleep', { conversation_error: 'the agent exited with code 0', sandbox: { state: 'none' } })).toBe('Sandbox removed')
    expect(words('run.sleep', { sandbox: { state: 'none', error: 'setup script exited with code 1' } })).toBe('Sandbox did not start: setup script exited with code 1')
    expect(words('run.sleep', { sandbox: { state: 'none', error: 'too little disk', waits_for_room: true } })).toBe('Sandbox waits for room: too little disk')
    expect(words('run.sleep', { sandbox: { state: 'none', error: 'the sandbox reached 33.0 GiB, past its disk limit of 32.0 GiB', released_for: 'disk' } }), 'an older server\'s event')
      .toBe('Sandbox removed at its disk limit: the sandbox reached 33.0 GiB, past its disk limit of 32.0 GiB')
    expect(words('run.sleep', { sandbox: { state: 'starting', step: 'Running setup' } })).toBe('Starting sandbox: running setup')
    expect(words('run.sleep', { sandbox: { state: 'awake' } })).toBe('Awake')
  })

  it('does not read a new measure of the sandbox as waking or falling asleep', () => {
    const measured = { reread: true, asleep_since: '2026-08-14T10:00:00Z', sandbox: { state: 'asleep', disk: { bytes: 27.6 * 2 ** 30, limit_bytes: 32 * 2 ** 30 } } }
    expect(isReread(event('run.sleep', measured))).toBe(true)
    expect(isReread(event('run.sleep', { ...measured, reread: undefined }))).toBe(false)
    expect(words('run.sleep', measured)).toBe('Sandbox measured: 27.6 GB of its 32.0 GB limit')
    expect(words('run.sleep', { reread: true, sandbox: { state: 'awake', disk: { bytes: 2 ** 30 } } })).toBe('Sandbox measured: 1.0 GB')
  })

  it('reads the steps of a launch asked for by type, and claims no size at its end', () => {
    expect(words('run.sleep', { reread: true, sandbox: { state: 'starting', step: 'Starting the agent' } })).toBe('Starting sandbox: starting the agent')
    expect(words('run.sleep', { reread: true, sandbox: { state: 'awake' } })).toBe('Sandbox up')
  })

  it('does not claim an answer when the set of open questions is empty', () => {
    expect(words('run.input', { pending_inputs: [] })).toBe('The agent is not waiting on an answer')
  })

  it('names who completed or deleted a note, not its author', () => {
    const note = { kind: 'comment', actor_id: bob.id }
    expect(words('workspace.room_message', note, bob.id)).toBe("You added a note")
    expect(words('workspace.room_message', { ...note, resolution: 'done' }, alice.id)).toBe(`${alice.display_name} completed a note`)
    expect(words('workspace.room_message', { ...note, resolution: 'deleted' }, alice.id)).toBe(`${alice.display_name} deleted a note`)
  })

  it('marks what an assistant sent, and calls your own assistant yours', () => {
    const viaAssistant = { via: 'the Assistant' }
    expect(words('workspace.room_message', { kind: 'comment', actor_id: bob.id, ...viaAssistant }, bob.id)).toBe('Your Assistant added a note')
    expect(words('workspace.room_message', { kind: 'steer_request', actor_id: bob.id, ...viaAssistant }, bob.id)).toBe('Your Assistant messaged the agent')
    expect(words('workspace.room_message', { kind: 'steer_request', actor_id: bob.id, state: 'sent', ...viaAssistant }, bob.id)).toBe('A message from your Assistant reached the agent')
    expect(words('workspace.room_message', { kind: 'question', actor_id: alice.id, ...viaAssistant })).toBe(`${alice.display_name}'s Assistant Assistant asked a question`)
    expect(words('workspace.room_message', { kind: 'steer_request', actor_id: alice.id, state: 'sent', ...viaAssistant })).toBe(`A message from ${alice.display_name}'s Assistant Assistant reached the agent`)
    expect(words('workspace.room_message', { kind: 'comment', actor_id: bob.id, resolution: 'done', ...viaAssistant }, alice.id)).toBe(`${alice.display_name} completed a note`)
    expect(words('workspace.timeline', { kind: 'steer', message: 'rebase', ...viaAssistant })).toBe(`${alice.display_name}'s Assistant Assistant messaged the agent: “rebase”`)
    expect(words('workspace.timeline', { kind: 'steer', message: 'rebase', ...viaAssistant }, bob.id)).toBe('Your Assistant messaged the agent: “rebase”')
    expect(words('workspace.timeline', { kind: 'steer', message: 'rebase' })).toBe(`${alice.display_name} messaged the agent: “rebase”`)
    render(<>{describeEvent(event('workspace.room_message', { kind: 'question', actor_id: alice.id, ...viaAssistant }))}</>)
    expect(screen.getByText('Assistant', { selector: '[data-slot=badge]' })).toBeDefined()
    cleanup()
    render(<>{describeEvent(event('workspace.room_message', { kind: 'comment', actor_id: bob.id, ...viaAssistant }, bob.id))}</>)
    expect(screen.getByText('Assistant', { selector: '[data-slot=badge]' })).toBeDefined()
  })

  it('names a connector as a connector, even one named like the Assistant', () => {
    for (const via of ['ChatGPT', 'The Assistant', `the ${String.fromCharCode(0x410)}ssistant`]) {
      const text = words('workspace.room_message', { kind: 'question', actor_id: alice.id, via }).replace(/\s/g, ' ')
      expect(text).toBe(`${alice.display_name} (${via} connector) asked a question`)
      expect(words('workspace.room_message', { kind: 'question', actor_id: bob.id, via }, bob.id).replace(/\s/g, ' ')).toBe(`You (${via} connector) asked a question`)
      render(<>{describeEvent(event('workspace.room_message', { kind: 'question', actor_id: alice.id, via }))}</>)
      expect(screen.queryByText('Assistant', { selector: '[data-slot=badge]' })).toBeNull()
      cleanup()
    }
  })

  it('does not name or picture the owner a held mail wake is written as', () => {
    const wake = { kind: 'steer_request', actor_id: alice.id, via: 'agent mail' }
    expect(words('workspace.room_message', { ...wake, state: 'queued' })).toBe('A line telling the agent to read its inbox is waiting for the member in control')
    expect(words('workspace.room_message', { ...wake, state: 'denied' })).toBe('A line telling the agent to read its inbox was dismissed')
    expect(words('workspace.room_message', { ...wake, via: undefined, state: 'denied' })).toBe(`A message from ${alice.display_name} was declined`)

    const row = (payload: unknown) => render(<EventRow event={{ ...event('workspace.room_message', payload), run_id: 'run_planner' }} raw={false} />).container
    const mail = row({ ...wake, state: 'queued' })
    expect(mail.querySelector('[data-slot=agent-glyph]')).not.toBeNull()
    expect(mail.querySelector('[data-slot=avatar]')).toBeNull()
    expect(row({ ...wake, via: undefined, state: 'queued' }).querySelector('[data-slot=avatar]')).not.toBeNull()
  })

  it('names both logins when a session moves between logins, and nothing new between default logins', () => {
    expect(words('run.account', { account_member_id: alice.id, previous_account_member_id: bob.id }))
      .toBe(`Moved from your account to ${alice.display_name}'s account`)
    expect(words('run.account', { account_member_id: alice.id, previous_account_member_id: bob.id, login: 'default', previous_login: 'default' }))
      .toBe(`Moved from your account to ${alice.display_name}'s account`)
    expect(words('run.account', { account_member_id: bob.id, previous_account_member_id: bob.id, login: 'lgn-console0001', previous_login: '', login_name: 'console', previous_login_name: '', per_use: true }))
      .toBe('Moved from login default to login consolePer use / yoursBilled per use to your account, login console')
    expect(words('run.account', { account_member_id: alice.id, previous_account_member_id: alice.id, login: 'lgn-console0001', previous_login: '', login_name: 'console', previous_login_name: '', per_use: true }))
      .toBe(`Moved from login default to login consolePer use / ${alice.display_name}'sBilled per use to ${alice.display_name}'s account, login console`)
    expect(words('run.account', { account_member_id: alice.id, previous_account_member_id: bob.id, login: 'lgn-work0000001', previous_login: '', login_name: 'work', previous_login_name: '' }))
      .toBe(`Moved from your account, login default to ${alice.display_name}'s account, login work`)
  })
})

describe('feed rows', () => {
  function renderRow(type: string, payload: unknown): HTMLElement {
    render(
      <ol>
        <FeedEntry event={event(type, payload)} />
      </ol>,
    )
    return screen.getByRole('listitem')
  }

  it('names the actor behind the colour', () => {
    const row = within(renderRow('run.status', { to: 'merged' }))
    expect(row.getByRole('img', { name: alice.display_name }).getAttribute('data-slot')).toBe('avatar')
  })

  it('renders the retention deadline and cleanup diagnostic in a feed row', () => {
    const deadline = '2026-08-21T10:04:00Z'
    const cause = 'Execution cleanup failed; cleanup will retry'
    const row = renderRow('run.retention', {
      container_retained_until: deadline, cleanup_pending: true, cleanup_error: cause,
    })
    expect(row.querySelector(`time[datetime="${deadline}"]`)).not.toBeNull()
    expect(row.textContent).toContain(cause)
  })

  it('opens the sender of an agent message', () => {
    const row = renderRow('coord.message', { from_run_id: 'run_planner', to_run_id: 'run_backend', kind: 'question' })
    expect(row.textContent).toContain('Agent message sent')
    within(row).getByRole('button', { name: 'Planner' }).click()
    expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run_planner' } })
  })

  it('hides the wire name of a type this dashboard has never heard of', () => {
    expect(typeLabel('run.telepathy')).toBe('Other')
    expect(renderRow('run.telepathy', {}).textContent).not.toContain('run.telepathy')
  })
})
