import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { EnvironmentConfirmationCard } from '@/components/assistant/environment-confirmation'

const install = {
  id: 'sample-card',
  created_at: '2026-01-01T10:00:00Z',
  expires_at: '2026-01-01T10:10:00Z',
  state: 'pending',
  draftName: 'Tools',
  revision: 7,
  packageName: 'sample-tool',
  version: '1.2.3',
} as const

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date(install.created_at))
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

describe('Environment draft install', () => {
  it('shows the exact operation, draft, deadline and only the two one-time choices', () => {
    render(<EnvironmentConfirmationCard confirmation={install} onDecide={vi.fn()} />)
    const group = screen.getByRole('group', { name: 'Install sample-tool version 1.2.3 in your Environment draft Tools, revision 7' })
    expect(group.textContent).toContain('Install sample-tool version 1.2.3')
    expect(group.textContent).toContain('Environment draft Tools, revision 7')
    expect(group.textContent).toContain('If validation passes, Cloudfield automatically publishes the draft for future sessions. Existing sessions stay unchanged.')
    expect(group.querySelector('time')?.dateTime).toBe(install.expires_at)
    expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual(['Decline', 'Approve once'])
  })

  it.each([['Approve once', true], ['Decline', false]] as const)('accepts one click on %s and waits for the server', (label, approve) => {
    const onDecide = vi.fn()
    const { rerender } = render(<EnvironmentConfirmationCard confirmation={install} onDecide={onDecide} />)
    fireEvent.click(screen.getByRole('button', { name: label }))
    expect(onDecide.mock.calls).toEqual([[install.id, approve]])
    rerender(<EnvironmentConfirmationCard confirmation={{ ...install }} onDecide={onDecide} />)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('status').textContent).toBe('Waiting for the server…')
  })

  it('stops taking decisions at the deadline even between ticks and defers to a server result', () => {
    const onDecide = vi.fn()
    const { rerender } = render(<EnvironmentConfirmationCard confirmation={install} onDecide={onDecide} />)
    vi.setSystemTime(new Date(install.expires_at))
    fireEvent.click(screen.getByRole('button', { name: 'Approve once' }))
    expect(onDecide).not.toHaveBeenCalled()
    act(() => { vi.advanceTimersByTime(1000) })
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('status').textContent).toContain('Approval window closed.')
    rerender(<EnvironmentConfirmationCard confirmation={{ ...install, state: 'published' }} onDecide={onDecide} />)
    expect(screen.getByRole('status').textContent).toBe('Published for future sessions. Existing sessions stay unchanged.')
  })

  it('keeps a failed update on the same card without claiming publication', () => {
    const onDecide = vi.fn()
    const { rerender } = render(<EnvironmentConfirmationCard confirmation={{ ...install, state: 'running' }} onDecide={onDecide} />)
    const card = screen.getByRole('group')
    expect(screen.getByRole('status').textContent).toBe('Approved. Installing in the draft…')
    expect(card.textContent).not.toMatch(/publish/i)
    expect(screen.queryByRole('button')).toBeNull()
    const failed = { ...install, state: 'failed', failure: 'Published', error: 'Published' } as const
    rerender(<EnvironmentConfirmationCard confirmation={failed} onDecide={onDecide} />)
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
    render(<EnvironmentConfirmationCard confirmation={{ ...install, state: 'failed', failure }} onDecide={vi.fn()} />)
    expect(screen.getByRole('status').textContent).toBe(reason + ' This change wasn’t published. Review the draft in Environment.')
    expect(screen.queryByRole('button')).toBeNull()
  })

  it.each([
    ['declined', 'Declined. Nothing ran.'],
    ['expired', 'Expired. Nothing ran.'],
    ['withdrawn', 'Withdrawn. Nothing ran.'],
  ] as const)('shows the %s outcome without accepting decisions or repeating free text', (state, text) => {
    const confirmation = { ...install, state, summary: 'Untrusted summary', error: 'Untrusted error' }
    render(<EnvironmentConfirmationCard confirmation={confirmation} onDecide={vi.fn()} />)
    expect(screen.getByRole('status').textContent).toBe(text)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('group').textContent).not.toContain('Untrusted')
  })
})
