import { render, screen, within } from '@testing-library/react'
import { StaleBanner } from '@/components/shell/stale-banner'
import { useStore } from '@/store'

afterEach(() => useStore.setState({ staleSince: null, hydrationError: null }))

it('names the toggle by its state, inside the live region', () => {
  useStore.setState({ staleSince: Date.now(), hydrationError: null, connection: 'reconnecting' })
  render(<StaleBanner />)
  expect(within(screen.getByRole('status')).getByRole('button', { name: 'reconnecting' })).toBeDefined()
})
