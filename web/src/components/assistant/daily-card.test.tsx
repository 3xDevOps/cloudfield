import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ActionCard } from '@/components/assistant/action-card'
import { ConfirmationCard } from '@/components/assistant/cards'
import { DailyEndedCard } from '@/components/assistant/daily-card'
import { AppShell } from '@/components/shell/app-shell'
import type * as xtermHostModule from '@/components/xterm-host'
import type * as apiModule from '@/lib/api'
import { api, ApiError } from '@/lib/api'
import { assistantView, type AssistantAction } from '@/lib/assistant-actions'
import type { AssistantConfirmation } from '@/lib/assistant-types'
import type { DailyBody, DailyCard } from '@/lib/daily-card'
import { clockTime, formatBytes } from '@/lib/format'
import type { AttentionItem } from '@/lib/types'
import { asking, useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { assistantWaiting } from '@/store/assistant'
import { stepsBlock } from '@/store/session-steps'
import { applyEvent, hydrate } from '@/store/sync'
import { alice, assistantOn, fakeApi, serverInfo, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

vi.mock('@/components/xterm-host', async (importOriginal) => {
  const actual = await importOriginal<typeof xtermHostModule>()
  return { ...actual, useXterm: (options?: Parameters<typeof actual.useXterm>[0]) => actual.useXterm({ ...options, enabled: false }) }
})

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

Element.prototype.scrollIntoView = vi.fn()

afterEach(() => cleanup())

const created = '2026-12-15T10:41:00Z'
const expires = '2099-12-15T10:51:00Z'
const digest = '5f0c2e9a1b7d4c3e8f6a0b2d4e6f8a1c3e5b7d9f0a2c4e6b8d0f2a4c6e8b0d2f'

const pushCard: DailyCard = {
  title: 'Push 2 commits to cloudfield/fix-login-redirect',
  target: { kind: 'run', id: 'run_push', label: 'fix-login-redirect · atlas' },
  body: {
    kind: 'table',
    label: 'The 2 commits',
    rows: [['Commit', 'Subject', 'Author'], ['5e2b8d4', 'Limit next to same-origin paths', 'Sam Rivera'], ['7c41e0d', 'Skip the login page as a redirect target', 'Sam Rivera']],
  },
  lines: [
    { label: 'Command', value: 'git push origin 7c41e0d:refs/heads/cloudfield/fix-login-redirect' },
    { label: 'Remote', value: 'origin → github.com/atlas-example/web' },
  ],
  facts: [{ name: 'head', label: 'Head pinned', value: '7c41e0d' }],
  confirm: 'Push 2 commits',
}

function card(daily: Partial<DailyCard> = {}, extra: Partial<AssistantConfirmation> = {}): AssistantConfirmation & { daily: DailyCard } {
  return {
    id: 'card_1',
    method: 'daily.checkout.change',
    summary: `${pushCard.title}: ${pushCard.target.label}`,
    params: { action: 'push', run_id: 'run_push' },
    created_at: created,
    expires_at: expires,
    reason: 'The tests pass on 7c41e0d, and you asked to push when they pass.',
    daily: { ...pushCard, ...daily },
    daily_digest: digest,
    ...extra,
  }
}

const diffOf = (lines: number) => ['@@ -1,0 +1,' + lines + ' @@', ...Array.from({ length: lines }, (_, i) => `+line ${i + 1}`)].join('\n')

function follows(later: HTMLElement, earlier: HTMLElement): boolean {
  return (earlier.compareDocumentPosition(later) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0
}

describe('daily card', () => {
  it('title names action and target', () => {
    render(<ConfirmationCard confirmation={card()} />)
    const group = screen.getByRole('group', { name: /Push 2 commits to cloudfield\/fix-login-redirect/ })
    expect(within(group).getByText('Push 2 commits to cloudfield/fix-login-redirect')).toBeTruthy()
    expect(within(group).getByText('daily.checkout.change')).toBeTruthy()
    expect(within(group).getByText('fix-login-redirect · atlas')).toBeTruthy()
    // The daily payload replaces the param rows.
    expect(within(group).queryByText('Details')).toBeNull()
  })

  it('names the expiry under the title, and leaves out a target the title names', () => {
    render(<ConfirmationCard confirmation={card({ title: 'Launch Claude Code in atlas', target: { kind: 'workspace', id: 'ws1', label: 'atlas' } })} />)
    const group = screen.getByRole('group', { name: /^Approve this action/ })
    expect(within(group).queryByText('atlas')).toBeNull()
    const source = within(group).getByText('daily.checkout.change').parentElement!
    expect(source.textContent).toMatch(/expires /)
  })

  it('breaks a path in the title only after a slash', () => {
    render(<ConfirmationCard confirmation={card({ title: 'Edit web/src/auth/redirect.ts' })} />)
    const title = screen.getByText('Edit web/src/auth/redirect.ts')
    expect(title.querySelectorAll('wbr')).toHaveLength(3)
  })

  it('input renders before facts and reason', () => {
    render(<ConfirmationCard confirmation={card()} />)
    const input = screen.getByRole('region', { name: /The 2 commits/ })
    const line = screen.getByText('git push origin 7c41e0d:refs/heads/cloudfield/fix-login-redirect')
    const fact = screen.getByText('Head pinned')
    const reason = screen.getByText("Assistant's reason:")
    expect(follows(line, input)).toBe(true)
    expect(follows(fact, line)).toBe(true)
    expect(follows(reason, fact)).toBe(true)
  })

  it('shows a change first and what it was made on under Now, each setting once', () => {
    render(<ConfirmationCard confirmation={card({
      title: 'Turn Knowledge on in atlas',
      body: undefined,
      lines: [{ label: 'Knowledge', value: 'off → on' }],
      facts: [{ name: 'questions', label: 'Questions', value: 'on' }, { name: 'knowledge', label: 'Knowledge', value: 'off' }],
      confirm: 'Turn Knowledge on',
    })} />)
    const now = screen.getByRole('region', { name: 'Now' })
    expect(follows(now, screen.getByText('off → on'))).toBe(true)
    expect(within(now).getByText('Questions')).toBeTruthy()
    expect(screen.getAllByText('Knowledge')).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Turn Knowledge on' })).toBeTruthy()
  })

  it('names the member themself as you and dims what fingerprints the card', () => {
    useStore.setState({ info: { ...serverInfo, member: alice } })
    render(<ConfirmationCard confirmation={card({
      body: undefined,
      lines: [],
      facts: [{ name: 'member', label: 'Member', value: alice.id }, { name: 'container', label: 'Container', value: digest.slice(0, 32) }, { name: 'tabs', label: 'Terminal tabs', value: '2' }],
    })} />)
    expect(screen.queryByText(alice.id)).toBeNull()
    expect(screen.getByText('you')).toBeTruthy()
    expect(screen.getByText(digest.slice(0, 32)).className).toContain('text-muted')
    expect(screen.getByText('2').className).not.toContain('text-muted')
  })

  it('long input is whole and sized', () => {
    const text = diffOf(1000)
    render(<ConfirmationCard confirmation={card({ body: { kind: 'diff', label: 'The whole change', text } })} />)
    const input = screen.getByRole('region', { name: /The whole change/ })
    expect(within(input).getByText('line 1')).toBeTruthy()
    expect(within(input).getByText('line 1000')).toBeTruthy()
    expect(within(input).getByText(`+1000 −0 / 1001 lines / ${formatBytes(new TextEncoder().encode(text).length)}`)).toBeTruthy()
    expect(input.querySelector('.bg-diff-add-bg')).not.toBeNull()
    // The buttons sit outside the box that scrolls.
    const scroller = input.querySelector('[data-slot="daily-input"]')!
    const approve = screen.getByRole('button', { name: 'Push 2 commits' })
    expect(scroller.contains(approve)).toBe(false)
  })

  it.each([
    ['text', { kind: 'text', label: 'Commit message', text: 'Limit next to same-origin paths\n\nThe login page is no redirect target.' }],
    ['command', { kind: 'command', label: 'What runs', text: 'git push origin 7c41e0d:refs/heads/cloudfield/fix-login-redirect' }],
    ['table', pushCard.body!],
  ] as [string, DailyBody][])('draws a short %s body whole, without a size', (_kind, body) => {
    render(<ConfirmationCard confirmation={card({ body })} />)
    const input = screen.getByRole('region', { name: new RegExp(body.label) })
    expect(within(input).getByRole('heading').textContent).toBe(body.label)
    if (body.kind === 'table') {
      expect(within(input).getByRole('columnheader', { name: 'Subject' })).toBeTruthy()
      expect(within(input).getAllByRole('row')).toHaveLength(3)
    } else {
      expect(input.querySelector('[data-slot="daily-input"]')!.textContent).toBe(body.text)
    }
    if (body.kind === 'command') expect(within(input).getByRole('button', { name: 'Copy the command' })).toBeTruthy()
  })

  it('primary names action and object', () => {
    render(<ConfirmationCard confirmation={card({ confirm: 'Stop the turn', keep: 'Keep it running' })} />)
    expect(screen.getByRole('button', { name: 'Stop the turn' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Keep it running' })).toBeTruthy()
    cleanup()
    render(<ConfirmationCard confirmation={card()} />)
    expect(screen.getByRole('button', { name: 'Decline' })).toBeTruthy()
  })

  it('approval names the digest of the card drawn', async () => {
    const confirm = vi.spyOn(api, 'assistantConfirm').mockResolvedValue(undefined as never)
    onTestFinished(() => confirm.mockRestore())
    render(<ConfirmationCard confirmation={card()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Push 2 commits' }))
    await waitFor(() => expect(confirm).toHaveBeenCalledWith('card_1', true, digest))
    cleanup()
    confirm.mockClear()
    render(<ConfirmationCard confirmation={card()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Decline' }))
    await waitFor(() => expect(confirm).toHaveBeenCalledWith('card_1', false))
  })

  it.each([
    `card card_1 shows its whole input only in Cloudfield 0.9.0 or later: update this app and open the card again`,
    `card card_1 is not the card this app drew: open it again and approve what it shows`,
  ])('shows the server refusal as returned: %s', async (refusal) => {
    const confirm = vi.spyOn(api, 'assistantConfirm').mockRejectedValue(new Error(refusal))
    onTestFinished(() => confirm.mockRestore())
    render(<ConfirmationCard confirmation={card()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Push 2 commits' }))
    expect((await screen.findByRole('alert')).textContent).toBe(refusal)
  })

  it('draws a line value with its line breaks', () => {
    const message = 'Limit next to same-origin paths\n\nThe login page is no redirect target.'
    render(<ConfirmationCard confirmation={card({ lines: [{ label: 'Message', value: message }] })} />)
    const value = screen.getByText((_, node) => node?.tagName === 'DD' && node.textContent === message)
    expect(value.className).toMatch(/whitespace-pre-wrap/)
  })

  it('irreversible card warns beside a danger button and offers no rule', () => {
    const rule = { wording: 'Always approve pushes in fix-login-redirect' }
    render(<ConfirmationCard confirmation={card({ confirm: 'Delete atlas-prototype', keep: 'Keep the workspace', lost: 'the workspace and its 23 sessions.' }, { rule } as Partial<AssistantConfirmation>)} />)
    const warning = screen.getByText('Cannot be undone: the workspace and its 23 sessions.')
    const primary = screen.getByRole('button', { name: 'Delete atlas-prototype' })
    expect(follows(primary, warning)).toBe(true)
    expect(primary.className).toMatch(/\bbg-state-failed\b/)
    expect(screen.queryByText('Or save a rule:')).toBeNull()
    expect(screen.queryByText('Approve everything from now on')).toBeNull()
  })

  it('daily card offers no rule and no approve everything', () => {
    const rule = { wording: 'Always approve pushes in fix-login-redirect' }
    render(<ConfirmationCard confirmation={card({}, { rule } as Partial<AssistantConfirmation>)} />)
    expect(screen.queryByText('Or save a rule:')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Always approve pushes in fix-login-redirect' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Approve everything from now on' })).toBeNull()
  })

  it('allow warning sits above the buttons', () => {
    render(<ConfirmationCard confirmation={card({ confirm: 'Start fix-invoice-rounding', warning: 'Permission prompts: allow. The agent runs every command and edits any file in its sandbox without asking you.' })} />)
    const warning = screen.getByText(/^Permission prompts: allow\./)
    expect(follows(screen.getByRole('button', { name: 'Start fix-invoice-rounding' }), warning)).toBe(true)
  })

  it('spending card names the account', () => {
    render(<ConfirmationCard confirmation={card({ lines: [{ label: 'Account', value: 'Yours: Claude Code login work · 41% of the 5-hour limit used, unchanged' }] })} />)
    expect(screen.getByText('Account')).toBeTruthy()
    expect(screen.getByText('Yours: Claude Code login work · 41% of the 5-hour limit used, unchanged')).toBeTruthy()
  })

  it('teammate card names the owner', () => {
    render(<ConfirmationCard confirmation={card({ title: 'Wake Noor Haddad’s session search-reindex', confirm: 'Wake search-reindex' }, { other_member: true, other_owner: 'Noor Haddad' })} />)
    expect(screen.getByText('Wake Noor Haddad’s session search-reindex')).toBeTruthy()
    expect(screen.getByText('Noor Haddad owns this session, so this asks even with auto-approval on.')).toBeTruthy()
  })

  it('people lists are never cut', () => {
    const people = Array.from({ length: 40 }, (_, i) => `Member ${i + 1}`)
    const rows = [['Person', 'Role'], ...people.map((name) => [name, 'collaborator'])]
    render(<ConfirmationCard confirmation={card({ lines: [{ label: 'Members', value: people.join(', ') }], body: { kind: 'table', label: 'Who loses access', rows } })} />)
    expect(screen.getByText(people.join(', '))).toBeTruthy()
    for (const name of people) expect(screen.getByRole('cell', { name })).toBeTruthy()
    expect(screen.queryByText(/more$/)).toBeNull()
  })

  it('opens Open session from the action bar for a session card', () => {
    useStore.setState({ route: { name: 'board', params: {} } })
    render(<ConfirmationCard confirmation={card()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Open session' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_push' } })
  })

  it('draws the keep and delete capture cards as the server sends them', () => {
    // The cards daily.drive.card returns for captures_keep and captures_delete.
    const keep: DailyCard = {"title": "Keep 1 capture", "target": {"kind": "run", "id": "run-fa32506jwa", "label": "do things"}, "lines": [{"label": "Session", "value": "yours"}, {"label": "Notes", "value": "Sign-in works"}, {"label": "Kept for", "value": "Your team, as the session's evidence"}, {"label": "Kept with them", "value": "The session's checkout revision and its transcript"}], "body": {"kind": "table", "label": "Captures", "rows": [["Capture", "Taken", "Id"], ["Browser: http://localhost:3000/login", "2026-12-15T10:00:00Z", "0f1e2d3c4b5a69788796a5b4c3d2e1f0"]], "times": [1]}, "facts": [], "confirm": "Keep"}
    const drop: DailyCard = {"title": "Delete 1 capture", "target": {"kind": "run", "id": "run-fa32506jwa", "label": "do things"}, "lines": [{"label": "Session", "value": "yours"}], "body": {"kind": "table", "label": "Captures", "rows": [["Capture", "Taken", "Id"], ["Browser: http://localhost:3000/login", "2026-12-15T10:00:00Z", "0f1e2d3c4b5a69788796a5b4c3d2e1f0"]], "times": [1]}, "facts": [], "confirm": "Delete", "lost": "the captures are deleted and cannot be brought back. Copies already kept as the session's evidence stay."}
    for (const daily of [keep, drop]) {
      cleanup()
      render(<ConfirmationCard confirmation={{ ...card(), method: 'daily.drive', params: { run_id: 'run-ysxv0xfwy7' }, daily }} />)
      expect(screen.getByText(daily.title)).toBeTruthy()
      expect(screen.getAllByText(/0f1e2d3c/).length).toBeGreaterThan(0)
      expect(screen.getByText('Browser: http://localhost:3000/login')).toBeTruthy()
      expect(screen.getByText(clockTime('2026-12-15T10:00:00Z')).getAttribute('datetime')).toBe('2026-12-15T10:00:00Z')
    }
    expect(screen.getByText(/Cannot be undone: the captures are deleted/)).toBeTruthy()
  })

  it('shows the hosts of a browser card first, above its address and steps', () => {
    const steps: DailyCard = {
      title: 'Use the browser',
      target: { kind: 'run', id: 'run-1', label: 'Fix login' },
      lines: [{ label: 'Session', value: 'yours' }, { label: 'Page', value: 'http://localhost:3000/login' }, { label: 'Title', value: 'Sign in' }, { label: 'Host', value: 'sso.example.test' }],
      body: { kind: 'table', label: 'Steps', rows: [['Step', 'Exactly what is sent'], ['1', 'navigate: http://sso.example.test/']] },
      facts: [],
      confirm: 'Use the browser',
    }
    const open: DailyCard = {
      title: 'Open the browser',
      target: { kind: 'run', id: 'run-1', label: 'Fix login' },
      lines: [{ label: 'Session', value: 'yours' }, { label: 'Browser', value: 'Not started; opening starts it' }, { label: 'Host', value: 'localhost:3000' }],
      body: { kind: 'text', label: 'URL', text: 'http://localhost:3000/' },
      facts: [],
      confirm: 'Open browser',
    }
    for (const [daily, first] of [[steps, 'Page'], [open, 'Session']] as const) {
      cleanup()
      render(<ConfirmationCard confirmation={{ ...card(), method: 'daily.drive', params: { run_id: 'run-1' }, daily }} />)
      const host = screen.getByText('Host')
      expect(follows(screen.getByRole('region', { name: new RegExp(daily.body!.label) }), host)).toBe(true)
      expect(follows(screen.getByText(first), host)).toBe(true)
    }
  })

  it('keeps the buttons in a bar outside the scrolling input at 390 wide', () => {
    atViewport(390, { pointer: 'coarse' })
    render(<ConfirmationCard confirmation={card({ body: { kind: 'diff', label: 'The whole change', text: diffOf(1000) } })} />)
    const bar = screen.getByRole('button', { name: 'Push 2 commits' }).closest('[data-slot="request-footer"]')!
    expect(bar).not.toBeNull()
    expect(bar.querySelector('[data-slot="daily-input"]')).toBeNull()
    expect(screen.getByRole('button', { name: 'Push 2 commits' }).className).toMatch(/min-h-11/)
  })
})

describe('a daily card that no longer waits', () => {
  const asOf = `As of ${clockTime(created)}, out of date.`

  it('stale card: Ask again only when it can help', () => {
    const askAgain = vi.fn(async () => ({ sent: true }))
    const dismiss = vi.fn()
    const end = { state: 'stale', why: 'The branch moved after this card was made.', detail: 'fix-login-redirect committed 9d0e6aa at 10:39, after the pinned head 7c41e0d. Nothing was pushed.' } as const
    render(<DailyEndedCard card={card()} end={end} onDismiss={dismiss} onAskAgain={askAgain} />)
    expect(screen.getByText('Can no longer run.')).toBeTruthy()
    expect(screen.getByText(end.why)).toBeTruthy()
    expect(screen.getByText(asOf)).toBeTruthy()
    expect(screen.getByText('can no longer run')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Ask again' }))
    expect(askAgain).toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'Push 2 commits' })).toBeNull()
    cleanup()
    render(<DailyEndedCard card={card()} end={end} onDismiss={dismiss} />)
    expect(screen.queryByRole('button', { name: 'Ask again' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(dismiss).toHaveBeenCalled()
  })

  it('keeps the facts of a card that cannot run apart, under when it was made', () => {
    const answer = card({
      title: 'Answer Fix login\'s question',
      lines: [{ label: 'Question', value: 'Merge #12 now?' }, { label: 'Goes to', value: 'Fix login, as its next prompt' }],
      facts: [{ name: 'question_state', label: 'Question', value: 'open' }, { name: 'answer_goes', label: 'Goes to', value: 'next-prompt' }, { name: 'question_version', label: 'Version', value: '1' }],
    })
    for (const end of [{ state: 'stale', why: 'Nothing was run: the session replaced this question; it is at version 2 now.' }, { state: 'expired' }] as const) {
      render(<DailyEndedCard card={answer} end={end} onDismiss={vi.fn()} />)
      const made = screen.getByRole('region', { name: 'When it was made' })
      expect(within(made).getByText('open')).toBeTruthy()
      expect(within(made).getByText('1')).toBeTruthy()
      expect(within(made).queryByText('Merge #12 now?')).toBeNull()
      expect(screen.queryByRole('region', { name: 'Now' })).toBeNull()
      cleanup()
    }
  })

  it('base branch push refused', () => {
    const end = { state: 'stale', why: 'Pushes to main, the repository’s base branch, are refused.', detail: 'Push to the session’s branch and open a pull request instead. Nothing was pushed.' } as const
    render(<DailyEndedCard card={card({ title: 'Push 1 commit to main' })} end={end} onDismiss={vi.fn()} />)
    expect(screen.getByText(end.why)).toBeTruthy()
    expect(screen.getByText(end.detail)).toBeTruthy()
    const bar = screen.getByRole('button', { name: 'Dismiss' }).closest('[data-slot="request-footer"]')!
    expect(within(bar as HTMLElement).getAllByRole('button').map((button) => button.textContent)).toEqual(['Dismiss'])
  })

  it.each([
    ['changed file stops the edit', 'The file changed after this card was made.', 'web/src/auth/redirect.ts is now blob 5c09d1f; the card was made on e41a0c7. Nothing was written.'],
    ['version change stops the answer', 'You read version 2 · the question is now at version 3.', 'billing-export added option D at 10:40. Nothing was sent.'],
  ])('%s', (_name, why, detail) => {
    render(<DailyEndedCard card={card()} end={{ state: 'stale', why, detail }} onDismiss={vi.fn()} onAskAgain={vi.fn()} />)
    expect(screen.getByText(why)).toBeTruthy()
    expect(screen.getByText(detail)).toBeTruthy()
    expect(screen.getByText(asOf)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Ask again' })).toBeTruthy()
  })

  it('expired card offers Ask again', () => {
    const askAgain = vi.fn(async () => ({ sent: true }))
    render(<DailyEndedCard card={card()} end={{ state: 'expired' }} onDismiss={vi.fn()} onAskAgain={askAgain} />)
    expect(screen.getByText('Expired.')).toBeTruthy()
    expect(screen.getByText('No answer in 10 minutes.')).toBeTruthy()
    expect(screen.getByText('Asking again makes a new card from the current state.')).toBeTruthy()
    expect(screen.getByText(`${asOf} Nothing ran.`)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Dismiss' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Ask again' }))
    expect(askAgain).toHaveBeenCalled()
  })

  it('done card says where and when it ran', () => {
    const at = '2026-12-15T10:42:00Z'
    render(<DailyEndedCard card={card()} end={{ state: 'done', where: 'your phone', at, result: 'origin/cloudfield/fix-login-redirect is at 7c41e0d.' }} onDismiss={vi.fn()} />)
    expect(screen.getByText(`Done on your phone at ${clockTime(at)}`)).toBeTruthy()
    expect(screen.getByText('origin/cloudfield/fix-login-redirect is at 7c41e0d.')).toBeTruthy()
    expect(screen.queryByText(asOf)).toBeNull()
  })

  it('done card keeps one time, its lines as they were before it ran, and Open session', () => {
    const at = '2026-12-15T10:42:00Z'
    render(<DailyEndedCard card={card()} end={{ state: 'done', at }} onDismiss={vi.fn()} />)
    expect(screen.getAllByText(new RegExp(clockTime(at)))).toHaveLength(1)
    expect(screen.getByRole('region', { name: 'Before it ran' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Open session' })).toBeTruthy()
  })

  it('says what a waiting card does in the present, and what a card that ran did in the past', () => {
    const release = { title: 'Free the sandbox', body: undefined, lost: 'its running processes and terminals stop.', lines: [{ label: 'Frees', value: 'the sandbox' }, { label: 'Keeps', value: 'the session' }], facts: [] }
    render(<ConfirmationCard confirmation={card(release)} />)
    expect(screen.getByText('Frees')).toBeTruthy()
    expect(screen.getByText('Cannot be undone: its running processes and terminals stop.')).toBeTruthy()
    cleanup()
    render(<DailyEndedCard card={card(release)} end={{ state: 'done', at: '2026-12-15T10:42:00Z' }} onDismiss={vi.fn()} />)
    const before = screen.getByRole('region', { name: 'Before it ran' })
    expect(within(before).getByText('Freed')).toBeTruthy()
    expect(within(before).getByText('Kept')).toBeTruthy()
  })
})

describe('a daily card in the transcript', () => {
  const failed: AssistantAction = {
    id: 'a1', tool: 'aether_checkout_change', read: false, at: created, state: 'failed', input: { action: 'push', run_id: 'run_push' }, result: {},
    daily: {
      id: 'rec1', method: 'daily.checkout.change', summary: pushCard.title, target: { run_id: 'run_push' }, outcome: 'failed', created_at: created, confirmation_id: 'card-push',
      error: 'Nothing was run: Head pinned changed after the card was made. It was 7c41e0d; it is now 9d0e6aa.', daily: pushCard, again: true,
    },
  }

  it('draws the record of a card whose fact changed, with Ask again sending in one tap and Dismiss to its line', async () => {
    useStore.setState({ assistantDraft: 'my own words' })
    vi.mocked(api.assistantPrompt).mockClear().mockResolvedValue({})
    render(<ActionCard action={failed} />)
    expect(screen.getByText('Can no longer run.')).toBeTruthy()
    expect(screen.getByText(failed.daily!.error!)).toBeTruthy()
    const ask = screen.getByRole('button', { name: 'Ask again' })
    fireEvent.click(ask)
    fireEvent.click(ask)
    await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledTimes(1))
    expect((ask as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(ask)
    expect(api.assistantPrompt).toHaveBeenCalledTimes(1)
    expect(vi.mocked(api.assistantPrompt).mock.calls[0]![0]).toBe(`Ask again: ${pushCard.title}`)
    expect(useStore.getState().assistantDraft).toBe('my own words')
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByText('Can no longer run.')).toBeNull()
    expect(screen.getByRole('button', { name: 'Details' })).toBeTruthy()
  })

  it('asks again with the card for the server to mark, off on every device once marked and on after a failed send', async () => {
    useStore.setState({ expandedRows: {}, assistantStatus: null })
    vi.mocked(api.assistantPrompt).mockClear().mockRejectedValueOnce(new Error('offline'))
    render(<ActionCard action={failed} />)
    const ask = () => screen.getByRole('button', { name: 'Ask again' }) as HTMLButtonElement
    fireEvent.click(ask())
    await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.assistantPrompt).mock.calls[0]![5]).toBe('card-push')
    await waitFor(() => expect(ask().disabled).toBe(false))
    expect(screen.queryByText(/^Asked again at/)).toBeNull()
    cleanup()

    const at = '2026-12-16T18:46:00Z'
    useStore.setState({ assistantStatus: { ...assistantOn, asked_again: { 'card-push': at } } })
    render(<ActionCard action={failed} />)
    expect(ask().disabled).toBe(true)
    expect(screen.getByText(`Asked again at ${clockTime(at)}.`)).toBeTruthy()
  })

  it('turns Ask again on again when a later status shows the card no longer marked', async () => {
    useStore.setState({ expandedRows: {}, assistantStatus: { ...assistantOn } })
    vi.mocked(api.assistantPrompt).mockClear().mockResolvedValueOnce({})
    render(<ActionCard action={failed} />)
    const ask = () => screen.getByRole('button', { name: 'Ask again' }) as HTMLButtonElement
    fireEvent.click(ask())
    await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledTimes(1))
    await act(async () => {})
    act(() => useStore.setState({ assistantStatus: { ...assistantOn, asked_again: { 'card-push': '2026-12-16T18:46:00Z' } } }))
    expect(ask().disabled).toBe(true)
    act(() => useStore.setState({ assistantStatus: { ...assistantOn } }))
    await waitFor(() => expect(ask().disabled).toBe(false))
    expect(screen.queryByText(/^Asked again at/)).toBeNull()
  })

  it('shows the card asked again at the time the server answers, with Ask again off', async () => {
    const at = '2026-12-16T18:46:00Z'
    useStore.setState({ expandedRows: {}, assistantStatus: { ...assistantOn } })
    vi.mocked(api.assistantPrompt).mockClear().mockRejectedValueOnce(
      new ApiError(200, `assistant.prompt: card card-push was already asked again at ${at}`, -32003, { asked_again_at: at }))
    render(<ActionCard action={failed} />)
    const ask = () => screen.getByRole('button', { name: 'Ask again' }) as HTMLButtonElement
    fireEvent.click(ask())
    expect(await screen.findByText(`Asked again at ${clockTime(at)}.`)).toBeTruthy()
    expect(ask().disabled).toBe(true)
  })

  it('on a second device, follows the mark once the status shows it, so a released mark turns Ask again on', async () => {
    const at = '2026-12-16T18:46:00Z'
    useStore.setState({ expandedRows: {}, assistantStatus: { ...assistantOn } })
    vi.mocked(api.assistantPrompt).mockClear().mockRejectedValueOnce(
      new ApiError(200, `assistant.prompt: card card-push was already asked again at ${at}`, -32003, { asked_again_at: at }))
    render(<ActionCard action={failed} />)
    const ask = () => screen.getByRole('button', { name: 'Ask again' }) as HTMLButtonElement
    fireEvent.click(ask())
    expect(await screen.findByText(`Asked again at ${clockTime(at)}.`)).toBeTruthy()
    act(() => useStore.setState({ assistantStatus: { ...assistantOn, asked_again: { 'card-push': at } } }))
    expect(ask().disabled).toBe(true)
    act(() => useStore.setState({ assistantStatus: { ...assistantOn } }))
    await waitFor(() => expect(ask().disabled).toBe(false))
    expect(screen.queryByText(/^Asked again at/)).toBeNull()
  })

  it('turns Ask again off for a card the server no longer keeps', async () => {
    useStore.setState({ expandedRows: {}, assistantStatus: { ...assistantOn }, assistantError: undefined })
    const gone = 'assistant: card card-push is no longer kept; ask the Assistant in your own words'
    vi.mocked(api.assistantPrompt).mockClear().mockRejectedValueOnce(new ApiError(200, gone, -32000))
    render(<ActionCard action={failed} />)
    const ask = () => screen.getByRole('button', { name: 'Ask again' }) as HTMLButtonElement
    fireEvent.click(ask())
    await waitFor(() => expect(useStore.getState().assistantError).toBe(gone))
    expect(ask().disabled).toBe(true)
  })

  it('ties the record of an answer the session replaced to its aether_answer call', () => {
    const answer = { id: '1:t0', tool: 'other', label: '', status: 'done' as const, at: created, name: 'aether_answer', input: { run_id: 'run_push', question_id: 'q1', option_id: 'merge' } }
    const replaced = 'Nothing was run: the session replaced this question; it is at version 2 now.'
    const daily: DailyCard = { title: 'Answer the question of fix-login-redirect', target: { kind: 'run', id: 'run_push', label: 'fix-login-redirect · atlas' }, lines: [{ label: 'Answer', value: 'Merge now' }], facts: [] }
    const records = new Map([['ev:1', {
      id: 'rec1', method: 'question.answer', summary: daily.title, target: { run_id: 'run_push' }, outcome: 'failed' as const, approval: 'card' as const, confirmation_id: 'card-answer',
      created_at: created, error: replaced, daily, again: true,
    }]])
    const view = assistantView([stepsBlock('b1', [{ kind: 'tool', id: answer.id, at: created, entry: answer }], created), { kind: 'event', id: 'ev:1', at: created, text: daily.title }], [], { records, calls: new Map() })
    render(<ActionCard action={view.actions[0]!} />)
    expect(screen.getByText('Can no longer run.')).toBeTruthy()
    expect(screen.getByText(replaced)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Ask again' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Dismiss' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('offers no Ask again when no fact changed', () => {
    render(<ActionCard action={{ ...failed, id: 'a2', daily: { ...failed.daily!, again: false, error: 'run.release: the sandbox is busy' } }} />)
    expect(screen.getByText('run.release: the sandbox is busy')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Ask again' })).toBeNull()
  })
})

describe('a waiting card in Needs you', () => {
  const item: AttentionItem = {
    kind: 'assistant_card', run_id: '', workspace_id: '', harness: '',
    title: 'Push 2 commits to cloudfield/fix-login-redirect', reason: 'fix-login-redirect · atlas', since: created,
    card: { id: 'card_1', expires_at: expires },
  }

  const later: AttentionItem = { ...item, kind: 'some-later-kind' as AttentionItem['kind'], run_id: 'run_other', title: 'A later kind', reason: 'Waits for you', card: undefined }

  async function showNeedsYou(width: number, first: AttentionItem[], route: 'needs-you' | 'board' = 'needs-you') {
    atViewport(width, width < 768 ? { pointer: 'coarse' } : {})
    useStore.getState().setOnboarded(true)
    await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]) }))
    useStore.setState({
      runs: {},
      route: { name: route, params: {} },
      capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
      assistantOpen: false,
      assistantCard: null,
    })
    const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items: first })
    onTestFinished(() => {
      list.mockRestore()
      useAttention.setState({ items: null })
    })
    render(<AppShell />)
    return list
  }

  it('a card raised while the page is open joins the list and the count without a reload', async () => {
    const list = await showNeedsYou(390, [later])
    const cards = within(await screen.findByRole('list', { name: 'Needs you' }))
    expect(screen.getByRole('button', { name: 'Needs you, 1' })).toBeTruthy()
    list.mockResolvedValue({ items: [item, later] })
    await act(async () => void (await applyEvent(useStore, { id: 'e1', seq: 0, time: '', workspace_id: workspace.id, run_id: '', actor_id: '', type: 'assistant.cards', payload: null })))
    expect(await cards.findByRole('group', { name: 'Push 2 commits to cloudfield/fix-login-redirect' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Needs you, 2' })).toBeTruthy()
  })

  it('Needs you re-reads when a card is raised, with the Assistant panel closed', async () => {
    const list = await showNeedsYou(1280, [], 'board')
    await waitFor(() => expect(useAttention.getState().items).toEqual([]))
    const reads = list.mock.calls.length
    list.mockResolvedValue({ items: [item] })
    await act(async () => void (await applyEvent(useStore, { id: 'e1', seq: 0, time: '', workspace_id: '', run_id: '', actor_id: '', type: 'assistant.cards', payload: null })))
    expect(await screen.findByRole('button', { name: 'Needs you, 1 waiting' })).toBeTruthy()
    expect(list).toHaveBeenCalledTimes(reads + 1)
  })

  it('the desktop Needs you button counts a waiting card', async () => {
    await showNeedsYou(1280, [item])
    await screen.findByRole('list', { name: 'Needs you' })
    expect(await screen.findByRole('button', { name: 'Needs you, 1 waiting' })).toBeTruthy()
  })

  it('Needs you row has one Open card button', async () => {
    await showNeedsYou(390, [item, later])
    const cards = within(await screen.findByRole('list', { name: 'Needs you' }))
    const row = cards.getByRole('group', { name: 'Push 2 commits to cloudfield/fix-login-redirect' })
    expect(within(row).getByText('fix-login-redirect · atlas')).toBeTruthy()
    expect(within(row).getAllByRole('button').map((button) => button.textContent)).toEqual(['Open card'])
    // A kind this dashboard does not know keeps today's row.
    expect(cards.getByRole('group', { name: 'A later kind' })).toBeTruthy()
    act(() => fireEvent.click(within(row).getByRole('button', { name: 'Open card' })))
    expect(useStore.getState().assistantOpen).toBe(true)
    expect(useStore.getState().assistantCard).toBe('card_1')
  })

  it("Needs you row says why the member's level did not pass the card alone", async () => {
    const why = "On this session your Assistant can only pick the session's own default answer."
    await showNeedsYou(390, [{ ...item, card: { ...item.card!, not_alone: why } }])
    const cards = within(await screen.findByRole('list', { name: 'Needs you' }))
    const row = cards.getByRole('group', { name: 'Push 2 commits to cloudfield/fix-login-redirect' })
    expect(within(row).getByText(why).className).toContain('text-text')
  })

  it('Now bar counts waiting cards only', () => {
    const waiting = card()
    const running = { ...card(), id: 'card_2', state: 'running' as const }
    const approved = { ...card(), id: 'card_3', state: 'approved' as const }
    expect(assistantWaiting({ assistantConfirmations: [waiting, running, approved], acpSessions: {} })).toBe(1)
    expect(asking([item, { ...item, kind: 'ready' }])).toEqual([item])
  })
})

describe('a terminal card', () => {
  const resizeCard: DailyCard = {
    title: 'Resize terminal tab-1',
    target: { kind: 'run', id: 'run_push', label: 'fix-login-redirect · atlas' },
    lines: [{ label: 'Session', value: 'yours' }, { label: 'Terminal', value: 'tab-1' }],
    body: { kind: 'table', label: 'Steps', rows: [['Step', 'Exactly what is sent'], ['1', 'resize to 100 × 30'], ['2', 'resize to 120 × 40'], ['3', 'resize to 90 × 20']] },
    facts: [{ name: 'incarnation', label: 'Terminal incarnation', value: '8f3a51c2d9e04b7a6c1d2e3f40516273' }],
    confirm: 'Resize',
    warning: 'Takes the terminal only if nobody is driving it, for at most 2 minutes.',
  }
  const action = (outcome: 'approved' | 'failed' | 'succeeded', error?: string): AssistantAction => ({
    id: 'a-drive', tool: 'aether_session_drive', read: false, at: created, state: outcome === 'approved' ? 'running' : outcome === 'failed' ? 'failed' : 'done',
    input: { action: 'terminal_steps', run_id: 'run_push', terminal_id: 'tab-1' }, result: {},
    daily: { id: 'rec-drive', method: 'daily.drive', summary: resizeCard.title, target: { run_id: 'run_push' }, outcome, approval: 'card',
      confirmation_id: 'card_drive', created_at: created, ...(error ? { error } : {}), daily: resizeCard },
  })

  it('while its batch runs, shows every step whole and Stop, which ends the batch of its card', async () => {
    atViewport(390, { pointer: 'coarse' })
    vi.mocked(api.dailyDriveStop).mockClear().mockResolvedValue({ stopped: true })
    render(<ActionCard action={action('approved')} />)
    for (const step of ['resize to 100 × 30', 'resize to 120 × 40', 'resize to 90 × 20']) expect(screen.getByText(step)).toBeTruthy()
    const stop = screen.getByRole('button', { name: 'Stop steps' })
    expect(stop.closest('[data-slot="request-footer"]')?.className).toMatch(/sticky/)
    expect(stop.className).toMatch(/min-h-11/)
    fireEvent.click(stop)
    expect(api.dailyDriveStop).toHaveBeenCalledWith('card_drive')
    await waitFor(() => expect(screen.getByText('Stopping before the next step.')).toBeTruthy())
    expect((stop as HTMLButtonElement).disabled).toBe(true)
  })

  it('shows the real error when Stop fails', async () => {
    vi.mocked(api.dailyDriveStop).mockClear().mockRejectedValue(new Error('daily.drive.stop: only you press a card\'s Stop steps, in the Cloudfield app'))
    render(<ActionCard action={action('approved')} />)
    fireEvent.click(screen.getByRole('button', { name: 'Stop steps' }))
    expect(await screen.findByRole('alert')).toHaveProperty('textContent', 'daily.drive.stop: only you press a card\'s Stop steps, in the Cloudfield app')
  })

  it('once stopped, says where and why and marks the steps that were sent', () => {
    render(<ActionCard action={action('failed', 'Stopped at step 2: Pat took over.')} />)
    expect(screen.getByText('Stopped at step 2: Pat took over.')).toBeTruthy()
    expect(screen.getByText('stopped')).toBeTruthy()
    expect(screen.queryByText('Can no longer run.')).toBeNull()
    expect(screen.getByText('✓ 1')).toBeTruthy()
    expect(screen.queryByText('✓ 2')).toBeNull()
  })

  it('when the page left its host after the last step, marks every step it sent', () => {
    const why = 'Stopped after step 3: the page went to sso.example.test, not localhost:3000.'
    render(<ActionCard action={action('failed', why)} />)
    expect(screen.getByText(why)).toBeTruthy()
    expect(screen.getByText('stopped')).toBeTruthy()
    for (const n of ['✓ 1', '✓ 2', '✓ 3']) expect(screen.getByText(n)).toBeTruthy()
  })

  it('when a stop is not confirmed, says so and marks nothing sent', () => {
    const why = "Stop not confirmed: terminal tab-1's process was not seen to end; it may still be running."
    render(<ActionCard action={action('failed', why)} />)
    expect(screen.getByText(why)).toBeTruthy()
    expect(screen.getByText('not confirmed')).toBeTruthy()
    expect(screen.queryByText('Can no longer run.')).toBeNull()
    expect(screen.queryByText('✓ 1')).toBeNull()
  })

  it('once done, marks every step', () => {
    render(<ActionCard action={action('succeeded')} />)
    for (const n of ['✓ 1', '✓ 2', '✓ 3']) expect(screen.getByText(n)).toBeTruthy()
  })

  it('says so when Stop finds no batch left to end', async () => {
    vi.mocked(api.dailyDriveStop).mockClear().mockResolvedValue({ stopped: false })
    render(<ActionCard action={action('approved')} />)
    fireEvent.click(screen.getByRole('button', { name: 'Stop steps' }))
    await waitFor(() => expect(screen.getByText('Nothing to stop: the steps already ended.')).toBeTruthy())
    expect(screen.queryByText('Stopping before the next step.')).toBeNull()
  })

  it('shows no Stop on a start, which Stop cannot end', () => {
    const start = action('approved')
    render(<ActionCard action={{ ...start, input: { action: 'terminal_start', run_id: 'run_push' } }} />)
    expect(screen.queryByRole('button', { name: 'Stop steps' })).toBeNull()
  })

  it('leaves Stop to the conversation card while it is on screen, and shows it again once it is not', () => {
    const running: AssistantConfirmation = {
      id: 'card_drive', method: 'daily.drive', summary: 'Resize terminal tab-1', created_at: created, expires_at: created,
      params: { action: 'terminal_steps', run_id: 'run_push', terminal_id: 'tab-1' }, state: 'running', decided_at: created, daily: resizeCard, daily_digest: 'd',
    }
    let seen: (inView: boolean) => void = () => {}
    vi.stubGlobal('IntersectionObserver', class {
      constructor(callback: IntersectionObserverCallback) {
        seen = (isIntersecting) => callback([{ isIntersecting } as IntersectionObserverEntry], this as unknown as IntersectionObserver)
      }
      observe() {}
      disconnect() {}
    })
    try {
      render(<><ActionCard action={action('approved')} /><ConfirmationCard confirmation={running} /></>)
      act(() => seen(true))
      expect(screen.getAllByRole('button', { name: 'Stop steps' })).toHaveLength(1)
      expect(screen.getByText(/running…$/)).toBeDefined()
      act(() => seen(false))
      expect(screen.getAllByRole('button', { name: 'Stop steps' })).toHaveLength(2)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('shows Stop on its approved confirmation, with no conversation row, at phone width', () => {
    atViewport(390, { pointer: 'coarse' })
    vi.mocked(api.dailyDriveStop).mockClear().mockResolvedValue({ stopped: true })
    const running: AssistantConfirmation = {
      id: 'card_drive', method: 'daily.drive', summary: 'Resize terminal tab-1', created_at: created, expires_at: created,
      params: { action: 'terminal_steps', run_id: 'run_push', terminal_id: 'tab-1' }, state: 'running', decided_at: created, daily: resizeCard, daily_digest: 'd',
    }
    render(<ConfirmationCard confirmation={running} />)
    const stop = screen.getByRole('button', { name: 'Stop steps' })
    expect(stop.closest('[data-slot="request-footer"]')?.className).toMatch(/sticky/)
    fireEvent.click(stop)
    expect(api.dailyDriveStop).toHaveBeenCalledWith('card_drive')
  })
})
