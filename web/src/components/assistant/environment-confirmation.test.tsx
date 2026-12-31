import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { ConfirmationCard } from '@/components/assistant/cards'
import { api } from '@/lib/api'
import { useStore } from '@/store'
import { environmentInstallCard, serverInfo } from '@/test/fixtures'

const install = environmentInstallCard(Date.parse('2026-01-01T10:00:00Z'))

beforeEach(() => {
  useStore.setState({ info: serverInfo })
  vi.spyOn(api, 'assistantConfirm').mockResolvedValue({})
  vi.useFakeTimers()
  vi.setSystemTime(new Date(install.created_at))
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('Environment draft install', () => {
  it('shows the exact operation, draft, deadline and only the two one-time choices', () => {
    const card = { ...install, rule: { wording: 'Always approve' }, summary: 'Other action', reason: 'Other action' }
    render(<ConfirmationCard confirmation={card} />)
    const group = screen.getByRole('group', { name: 'Install sample-tool version 1.2.3 in your Environment draft Tools, revision 7' })
    expect(group.textContent).toContain('Install sample-tool version 1.2.3')
    for (const hidden of [install.params.Member, install.params.Digest, install.params.Session, card.summary, card.rule.wording]) {
      expect(group.textContent).not.toContain(hidden)
    }
    expect(group.textContent).toContain('Environment draft Tools, revision 7')
    expect(group.textContent).toContain('If validation passes, Cloudfield automatically publishes the draft for future sessions. Existing sessions stay unchanged.')
    expect(group.querySelector('time')?.dateTime).toBe(install.expires_at)
    expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual(['Decline', 'Approve once'])
  })

  it.each([['Approve once', true], ['Decline', false]] as const)('accepts one click on %s and waits for the server', (label, approve) => {
    const { rerender } = render(<ConfirmationCard confirmation={install} />)
    fireEvent.click(screen.getByRole('button', { name: label }))
    expect(vi.mocked(api.assistantConfirm).mock.calls).toEqual([[install.id, approve]])
    rerender(<ConfirmationCard confirmation={{ ...install }} />)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('status').textContent).toBe('Waiting for the server…')
  })

  it('offers the pending choices again after a request error', async () => {
    vi.mocked(api.assistantConfirm).mockRejectedValueOnce(new Error('Connection closed'))
    render(<ConfirmationCard confirmation={install} />)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Approve once' })) })
    expect(screen.getByRole('alert').textContent).toBe('Connection closed')
    fireEvent.click(screen.getByRole('button', { name: 'Decline' }))
    expect(vi.mocked(api.assistantConfirm).mock.calls).toEqual([[install.id, true], [install.id, false]])
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it.each([
    { ID: 'another-card' }, { Expires: install.params.Expires + 1 }, { Action: 'edit' }, { Draft: '' },
    { Draft: 'Tools\nExample' }, { Package: 'sample tool' }, { Version: undefined }, { Generation: Number.MAX_SAFE_INTEGER + 1 },
    { Generation: -1 }, { Digest: '' }, { ArgumentDigest: undefined }, { MembershipRevision: 0 }, { Member: '' }, { Member: 'different' },
  ])('waits for a complete operation when given %o', (params) => {
    render(<ConfirmationCard confirmation={{ ...install, params: { ...install.params, ...params } }} />)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('status').textContent).toBe('Waiting for the server…')
  })

  it.each([
    { params: null }, { id: 'another-card' }, { expires_at: '' }, { created_at: install.expires_at },
    { expires_at: install.expires_at.replace('.000Z', '.000001Z') },
    { state: undefined }, { state: 'approved' }, { state: 'succeeded' }, { state: 'failed' },
    { state: 'succeeded', environment_result: { status: 'failed' } },
    { state: 'succeeded', environment_result: { status: 'published', failure: 'stale' } },
    { state: 'failed', environment_result: { status: 'published' } },
    { state: 'failed', environment_result: { status: 'failed' } },
    { state: 'pending', environment_result: { status: 'published' } },
    { state: 'pending', decided_at: install.created_at },
  ] as const)('needs matching confirmation and result for %o', (changes) => {
    const card = { ...install, ...changes, summary: 'Published' }
    render(<ConfirmationCard confirmation={card} />)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('status').textContent).toBe('Waiting for the server…')
    expect(screen.queryByText(/Published/)).toBeNull()
  })

  it('stops taking decisions at the deadline even between ticks and defers to a server result', () => {
    const { rerender } = render(<ConfirmationCard confirmation={install} />)
    vi.setSystemTime(new Date(install.expires_at))
    fireEvent.click(screen.getByRole('button', { name: 'Approve once' }))
    expect(api.assistantConfirm).not.toHaveBeenCalled()
    act(() => { vi.advanceTimersByTime(1000) })
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('status').textContent).toContain('Approval window closed.')
    rerender(<ConfirmationCard confirmation={{ ...install, state: 'succeeded', environment_result: { status: 'published' } }} />)
    expect(screen.getByRole('status').textContent).toBe('Published for future sessions. Existing sessions stay unchanged.')
  })

  it('keeps a failed update on the same card without claiming publication', () => {
    const { rerender } = render(<ConfirmationCard confirmation={{ ...install, state: 'running' }} />)
    const card = screen.getByRole('group')
    expect(screen.getByRole('status').textContent).toBe('Approved. Installing in the draft…')
    expect(card.textContent).not.toMatch(/publish/i)
    expect(screen.queryByRole('button')).toBeNull()
    const failed = { ...install, state: 'failed', environment_result: { status: 'failed', failure: 'Published' }, error: 'Published' } as const
    rerender(<ConfirmationCard confirmation={failed} />)
    expect(screen.getByRole('group')).toBe(card)
    expect(card.textContent).toContain('Environment draft Tools, revision 7')
    expect(screen.getByRole('status').textContent).toBe('Draft update failed. This change wasn’t published. Review the draft in Environment.')
    expect(card.textContent).not.toContain('Published')
    expect(screen.queryByRole('button')).toBeNull()
  })

  it.each([
    ['stale', 'The draft changed.'],
    ['invalid', 'The draft failed validation.'],
    ['interrupted', 'The draft edit was interrupted.'],
  ])('explains the server result for %s', (failure, reason) => {
    render(<ConfirmationCard confirmation={{ ...install, state: 'failed', environment_result: { status: 'failed', failure } }} />)
    expect(screen.getByRole('status').textContent).toBe(reason + ' This change wasn’t published. Review the draft in Environment.')
    expect(screen.queryByRole('button')).toBeNull()
  })

  it.each([
    ['declined', 'Declined. Nothing ran.'],
    ['expired', 'Expired. Nothing ran.'],
    ['withdrawn', 'Withdrawn. Nothing ran.'],
  ] as const)('shows the %s outcome without accepting decisions or repeating free text', (state, text) => {
    const confirmation = { ...install, state, summary: 'Untrusted summary', error: 'Untrusted error' }
    render(<ConfirmationCard confirmation={confirmation} />)
    expect(screen.getByRole('status').textContent).toBe(text)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('group').textContent).not.toContain('Untrusted')
  })
})
