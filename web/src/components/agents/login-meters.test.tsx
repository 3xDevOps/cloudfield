import { render, screen } from '@testing-library/react'
import { LoginMeters } from '@/components/agents/login-meters'

it('names the used share of each login window and rounds a reset up to the next minute', () => {
  const windows = [
    { id: 'five_hour', label: '5 hours', used_percent: 12.5, resets_at: '2026-11-26T11:08:01Z' },
    { id: 'seven_day', label: '7 days', used_percent: 99.9, resets_at: '2026-11-28T10:00:00Z' },
  ]
  const { container } = render(<LoginMeters label="Login work" windows={windows} now={Date.parse('2026-11-26T10:00:00Z')} />)
  expect(screen.getByRole('meter', { name: 'Login work 5 hours used', value: { now: 12.5, text: '12.5% used' } })).toBeDefined()
  expect(screen.getByRole('meter', { name: 'Login work 7 days used', value: { text: '99.9% used' } })).toBeDefined()
  expect(container.textContent).toContain('99.9% used')
  expect(screen.getByText('resets in 1h 9m')).toBeDefined()
  expect(screen.getByText('resets in 2d')).toBeDefined()
})

it('warns from 80 percent used', () => {
  const windows = [
    { id: 'five_hour', label: '5 hours', used_percent: 79 },
    { id: 'seven_day', label: '7 days', used_percent: 80 },
  ]
  render(<LoginMeters label="Codex" windows={windows} now={0} compact />)
  expect(screen.getByText('79%').className).not.toContain('text-state-warning')
  expect(screen.getByText('80%').className).toContain('text-state-warning')
})

it('does not round a partially used window to empty or full', () => {
  const windows = [
    { id: 'primary', label: '5 hours', used_percent: 99.999 },
    { id: 'secondary', label: '7 days', used_percent: 0.001 },
  ]
  const { container } = render(<LoginMeters label="Codex" windows={windows} now={0} compact />)
  expect(container.textContent).toContain('>99.99% used')
  expect(container.textContent).toContain('<0.01% used')
  expect(container.textContent).not.toContain('resets in')
})

const line = '[data-slot="limit-line"]'

it('marks a usage limit on the bars it counts, and says it with their share used', () => {
  const windows = [
    { id: 'five_hour', label: '5 hours', used_percent: 62 },
    { id: 'seven_day', label: '7 days', used_percent: 20 },
    { id: 'seven_day_opus', label: '7 days (Opus)', used_percent: 30 },
  ]
  const { container } = render(<LoginMeters label="Login work" windows={windows} now={0} compact limit={60} />)
  for (const [name, text] of [['5 hours', '62% used; use only up to 60%'], ['7 days', '20% used; use only up to 60%']]) {
    const mark = screen.getByRole('meter', { name: `Login work ${name} used`, value: { text } }).parentElement?.querySelector<HTMLElement>(line)
    expect(mark?.style.left).toBe('60%')
    expect(mark?.getAttribute('aria-hidden')).toBe('true')
  }
  expect(screen.getByRole('meter', { name: 'Login work 7 days (Opus) used', value: { text: '30% used' } })).toBeDefined()
  expect(container.querySelectorAll(line)).toHaveLength(2)
})

it('draws no limit at 100, the same as without one', () => {
  const windows = [{ id: 'five_hour', label: '5 hours', used_percent: 62 }]
  const without = render(<LoginMeters label="Login work" windows={windows} now={0} compact />).container.innerHTML
  expect(render(<LoginMeters label="Login work" windows={windows} now={0} compact limit={100} />).container.innerHTML).toBe(without)
  expect(without).not.toContain('limit-line')
})
