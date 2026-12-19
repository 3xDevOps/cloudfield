import { render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import { DecisionButtons } from '@/components/decision-buttons'
import { RequestAction, RequestActions, RequestPills } from '@/components/ui/request-choice'
import { useStore } from '@/store'

afterEach(() => useStore.setState({ staleSince: null }))

it('disables an action on a saved snapshot and says why', () => {
  useStore.setState({ staleSince: Date.now() })
  render(<RequestAction label="Approve" />)

  const button = screen.getByRole('button', { name: 'Approve' })
  expect((button as HTMLButtonElement).disabled).toBe(true)
  expect(button.getAttribute('title')).toBe('Reconnect to act')
})

it('writes the reason once beside a stale row of actions', () => {
  useStore.setState({ staleSince: Date.now() })
  render(
    <RequestActions>
      <DecisionButtons decide={async () => {}} />
      <RequestAction label="Reply" />
    </RequestActions>,
  )

  expect(screen.getAllByText('Reconnect to act')).toHaveLength(1)
})

it('leaves an action live once the state is live', () => {
  render(<RequestAction label="Approve" />)

  expect((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled).toBe(false)
})

it('raises only the chosen pill, on a sunk track the others sit in', () => {
  render(
    <RequestPills
      value="once"
      onValueChange={() => {}}
      items={[{ value: 'once', label: 'Just once' }, { value: 'rule', label: "Agent's own rule" }]}
    />,
  )

  expect(screen.getByRole('radiogroup', { name: 'How long' }).className).toMatch(/\bbg-soft\b.*\bshadow-sunk\b/)
  const chosen = screen.getByRole('radio', { name: 'Just once' }).className
  const other = screen.getByRole('radio', { name: "Agent's own rule" }).className
  expect(chosen).toContain('data-[state=checked]:bg-raised')
  // A fill on the other pill would match the chosen one's under the pointer, leaving no way to tell which holds.
  expect(other).not.toMatch(/(?<![:\w-])bg-/)
})
