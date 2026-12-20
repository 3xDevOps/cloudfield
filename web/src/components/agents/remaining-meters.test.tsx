import { render, screen } from '@testing-library/react'
import { RemainingMeters } from '@/components/agents/remaining-meters'

it('names the remaining fraction for each login window and rounds a reset up to the next minute', () => {
  const windows = [
    { id: 'five_hour', label: '5 hours', used_percent: 12.5, resets_at: '2026-11-26T11:08:01Z' },
    { id: 'seven_day', label: '7 days', used_percent: 99.9, resets_at: '2026-11-28T10:00:00Z' },
  ]
  const { container } = render(<RemainingMeters label="Login work" windows={windows} now={Date.parse('2026-11-26T10:00:00Z')} />)
  expect(screen.getByRole('meter', { name: 'Login work 5 hours left', value: { now: 87.5, text: '87.5% left' } })).toBeDefined()
  expect(screen.getByRole('meter', { name: 'Login work 7 days left', value: { text: '0.1% left' } })).toBeDefined()
  expect(container.textContent).toContain('0.1% left')
  expect(screen.getByText('resets in 1h 9m')).toBeDefined()
  expect(screen.getByText('resets in 2d')).toBeDefined()
})

it('does not round a partially used window to empty or full', () => {
  const windows = [
    { id: 'primary', label: '5 hours', used_percent: 99.999 },
    { id: 'secondary', label: '7 days', used_percent: 0.001 },
  ]
  const { container } = render(<RemainingMeters label="Codex" windows={windows} now={0} compact />)
  expect(container.textContent).toContain('<0.01% left')
  expect(container.textContent).toContain('>99.99% left')
  expect(container.textContent).not.toContain('resets in')
})
