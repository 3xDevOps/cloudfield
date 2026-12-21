import { render, screen } from '@testing-library/react'
import { ServerTooOldBanner } from '@/components/server-too-old-banner'

test('the notice is a named status with the version pair', () => {
  render(<ServerTooOldBanner client="0.10.0" server="0.9.1" onContinue={() => {}} />)
  expect(screen.getByRole('status', { name: 'This server is older than this app' }).textContent).toContain('0.10.0 app / 0.9.1 server.')
})
