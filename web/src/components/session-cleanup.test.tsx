import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { SessionCleanup, type SessionCleanupProps } from '@/components/session-cleanup'

const sessions = [
  { id: 'new', title: 'Review changes', lastUsed: '2026-04-15T12:30:00Z' },
  { id: 'live', title: 'Run checks', lastUsed: '2026-04-01T00:00:00Z', heldReason: 'Still running' },
  { id: 'middle', title: 'Read guide', lastUsed: '2026-04-13T12:30:00Z' },
  { id: 'old', title: 'Plan release', lastUsed: '2026-04-13T13:00:00+01:00' },
]

function fixture() {
  return {
    sessions,
    enabled: true,
    canDelete: true,
    revision: 'first',
    estimate: vi.fn<SessionCleanupProps['estimate']>(async () => ({ ids: ['old', 'middle'], reclaimableBytes: 1_250_000_000 })),
    onConfirm: vi.fn(),
  }
}

const button = (name: string) => screen.getByRole('button', { name })
const checkbox = (name: string) => screen.getByRole('checkbox', { name: `Select ${name}` })
const input = (name: string, value: string) => fireEvent.change(screen.getByRole('spinbutton', { name }), { target: { value } })

it('stays off by default and shows nothing without permission', () => {
  const props = fixture()
  const view = render(<SessionCleanup {...props} enabled={undefined} />)
  expect(view.container.childElementCount).toBe(0)
  view.rerender(<SessionCleanup {...props} canDelete={false} />)
  expect(view.container.childElementCount).toBe(0)
  expect(props.estimate).not.toHaveBeenCalled()
})

it('checks the oldest eligible sessions and confirms the complete selection in one alert', async () => {
  const props = fixture()
  const received = Promise.withResolvers<void>()
  props.onConfirm.mockReturnValue(received.promise)
  render(<SessionCleanup {...props} />)
  expect(screen.getByText('3 eligible, 1 excluded')).toBeDefined()
  expect(screen.getByText(/Still running/)).toBeDefined()
  expect(checkbox('Run checks').hasAttribute('disabled')).toBe(true)
  expect(screen.getAllByText(/Last used/)).toHaveLength(sessions.length)
  expect(button('Review selection').hasAttribute('disabled')).toBe(true)
  input('Session count', '2')
  fireEvent.click(button('Select oldest'))
  expect(props.estimate).toHaveBeenCalledWith({ ids: ['old', 'middle'] })
  await screen.findByText('Estimated to free 1.25 GB')
  expect(checkbox('Plan release').getAttribute('aria-checked')).toBe('true')
  expect(checkbox('Read guide').getAttribute('aria-checked')).toBe('true')
  expect(checkbox('Review changes').getAttribute('aria-checked')).toBe('false')

  fireEvent.click(button('Review selection'))
  const review = within(await screen.findByRole('alertdialog', { name: 'Delete 2 sessions?' }))
  expect(screen.queryByRole('dialog', { hidden: true })).toBeNull()
  expect(document.activeElement).toBe(review.getByRole('button', { name: 'Cancel' }))
  expect(review.getAllByRole('listitem')).toHaveLength(2)
  expect(review.getByText('Plan release')).toBeDefined()
  expect(review.getByText('Read guide')).toBeDefined()
  expect(review.getByText('old')).toBeDefined()
  expect(review.getByText('middle')).toBeDefined()
  expect(review.queryByText('Run checks')).toBeNull()
  expect(review.getByText(/removes the selected sessions and their transcripts/)).toBeDefined()
  expect(review.getByText('Published branches remain. Shared data stays while in use.')).toBeDefined()
  expect(review.getByText('Estimated to free 1.25 GB. Space is freed later.')).toBeDefined()
  expect(review.getByText('You cannot undo this.')).toBeDefined()
  fireEvent.click(review.getByText('Cancel'))
  expect(props.onConfirm).not.toHaveBeenCalled()
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(screen.getByText('2 selected')).toBeDefined()
  fireEvent.click(button('Review selection'))
  fireEvent.click(button('Delete 2 sessions'))
  fireEvent.click(button('Delete 2 sessions'))
  expect(props.onConfirm).toHaveBeenCalledExactlyOnceWith(['old', 'middle'])
  await act(async () => received.resolve())
  await screen.findByText('0 selected')
  expect(screen.getAllByRole('checkbox')).toHaveLength(sessions.length)
})

it('excludes unknown last use, rejects duplicate IDs and prevents impossible counts', () => {
  const props = fixture()
  const unknown = { id: 'unknown', title: 'Check dates', lastUsed: '' }
  const view = render(<SessionCleanup {...props} sessions={[unknown, ...sessions]} />)
  expect(checkbox(unknown.title).hasAttribute('disabled')).toBe(true)
  expect(screen.getByText(/Last use unknown/)).toBeDefined()
  for (const value of ['0', '-1', '1.5', '4']) {
    input('Session count', value)
    expect(button('Select oldest').hasAttribute('disabled')).toBe(true)
    const field = screen.getByRole('spinbutton', { name: 'Session count' })
    expect(field.getAttribute('aria-invalid')).toBe('true')
    expect(document.getElementById(field.getAttribute('aria-describedby')!)?.textContent).toBe('Enter a whole number from 1 to 3.')
  }
  expect(props.estimate).not.toHaveBeenCalled()
  view.rerender(<SessionCleanup {...props} sessions={[sessions[0], ...sessions]} />)
  expect(screen.getByRole('alert').textContent).toContain('session ID')
  expect(screen.queryByRole('checkbox')).toBeNull()
})

it('asks for a decimal GB target and re-estimates exactly the checked IDs after an edit', async () => {
  const props = fixture()
  render(<SessionCleanup {...props} />)
  fireEvent.click(screen.getByRole('radio', { name: 'GB' }))
  input('Target GB', '-1')
  const target = screen.getByRole('spinbutton', { name: 'Target GB' })
  expect(target.getAttribute('aria-invalid')).toBe('true')
  expect(document.getElementById(target.getAttribute('aria-describedby')!)?.textContent).toBe('Enter a positive amount in GB.')
  expect(button('Select oldest').hasAttribute('disabled')).toBe(true)
  input('Target GB', '1.1')
  expect(target.hasAttribute('aria-invalid')).toBe(false)
  fireEvent.click(button('Select oldest'))
  expect(props.estimate).toHaveBeenCalledWith({ targetBytes: 1_100_000_000 })
  await screen.findByText('Estimated to free 1.25 GB')
  props.estimate.mockResolvedValueOnce({ ids: ['middle'], reclaimableBytes: 0 })
  fireEvent.click(checkbox('Plan release'))
  expect(props.estimate).toHaveBeenLastCalledWith({ ids: ['middle'] })
  expect(button('Review selection').hasAttribute('disabled')).toBe(true)
  await screen.findByText('Estimated to free 0 GB')
  expect(screen.queryByText('Estimated to free 1.25 GB')).toBeNull()
  fireEvent.click(button('Clear'))
  expect(button('Review selection').hasAttribute('disabled')).toBe(true)
})

it('ignores late estimates after selection edits and rejects mismatches, failed requests and unreachable targets', async () => {
  const props = fixture()
  const first = Promise.withResolvers<Awaited<ReturnType<SessionCleanupProps['estimate']>>>()
  props.estimate.mockReturnValueOnce(first.promise)
  render(<SessionCleanup {...props} />)
  fireEvent.click(checkbox('Plan release'))
  fireEvent.click(checkbox('Read guide'))
  await screen.findByText('Estimated to free 1.25 GB')
  await act(async () => first.resolve({ ids: ['old'], reclaimableBytes: 200 }))
  expect(screen.getByText('Estimated to free 1.25 GB')).toBeDefined()
  fireEvent.click(checkbox('Review changes'))
  await screen.findByText(/estimate does not match/)
  expect(button('Review selection').hasAttribute('disabled')).toBe(true)
  props.estimate.mockRejectedValueOnce(new Error('Storage snapshot expired'))
  fireEvent.click(button('Select oldest'))
  await screen.findByText('Storage snapshot expired')
  expect(button('Review selection').hasAttribute('disabled')).toBe(true)
  fireEvent.click(screen.getByRole('radio', { name: 'GB' }))
  input('Target GB', '2')
  fireEvent.click(button('Select oldest'))
  await screen.findByText(/cannot free that much space/)
  expect(button('Review selection').hasAttribute('disabled')).toBe(true)
  expect(props.onConfirm).not.toHaveBeenCalled()
})

it('never accepts a GB result that skips the oldest eligible row or includes an excluded one', async () => {
  const props = fixture()
  render(<SessionCleanup {...props} />)
  fireEvent.click(screen.getByRole('radio', { name: 'GB' }))
  for (const ids of [['middle'], ['live', 'old']]) {
    props.estimate.mockResolvedValueOnce({ ids, reclaimableBytes: 2_000_000_000 })
    fireEvent.click(button('Select oldest'))
    await screen.findByText(/estimate does not match/)
    expect(button('Review selection').hasAttribute('disabled')).toBe(true)
    expect(screen.getByText('0 selected')).toBeDefined()
  }
})

it.each([
  { revision: 'second' },
  { canDelete: false },
  { sessions: sessions.map((row) => row.id === 'old' ? { ...row, heldReason: 'Protected' } : row) },
])('drops the confirmation when the snapshot or authority changes', async (change) => {
  const props = fixture()
  const view = render(<SessionCleanup {...props} />)
  input('Session count', '2')
  fireEvent.click(button('Select oldest'))
  await screen.findByText('Estimated to free 1.25 GB')
  fireEvent.click(button('Review selection'))
  expect(button('Delete 2 sessions')).toBeDefined()
  view.rerender(<SessionCleanup {...props} {...change} />)
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(screen.queryByRole('dialog')).toBeNull()
  view.rerender(<SessionCleanup {...props} />)
  expect(button('Review selection').hasAttribute('disabled')).toBe(true)
  expect(props.onConfirm).not.toHaveBeenCalled()
})

it('uses the store order when two sessions have the same last use', async () => {
  const props = fixture()
  props.estimate.mockResolvedValue({ ids: ['run-Z'], reclaimableBytes: 1_000_000_000 })
  const rows = [{ ...sessions[0], id: 'run-a' }, { ...sessions[0], id: 'run-Z' }]
  render(<SessionCleanup {...props} sessions={rows} />)
  fireEvent.click(button('Select oldest'))
  await screen.findByText('Estimated to free 1 GB')
  expect(props.estimate).toHaveBeenCalledWith({ ids: ['run-Z'] })
})
