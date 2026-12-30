import { renderHook, waitFor } from '@testing-library/react'
import { useWindowTitle } from '@/routes/run/pop-out-window'

it('keeps the window named when the framework writes the page title after it', async () => {
  document.title = 'Cloudfield'
  const { rerender } = renderHook(({ name }) => useWindowTitle(name), { initialProps: { name: 'Changes' } })
  expect(document.title).toBe('Changes')
  const late = document.createElement('title')
  late.textContent = 'Cloudfield'
  document.head.querySelector('title')!.replaceWith(late)
  await waitFor(() => expect(document.title).toBe('Changes'))
  rerender({ name: 'Changes: Fix the header' })
  expect(document.title).toBe('Changes: Fix the header')
})
