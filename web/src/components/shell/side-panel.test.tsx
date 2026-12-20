import { fireEvent, render, screen } from '@testing-library/react'
import { SidePanel, SidePanelToggle } from '@/components/shell/side-panel'
import { useStore } from '@/store'
import { maxSidePanelWidth } from '@/store/ui'
import { atWindowWidth } from '@/test/viewport'

it('resizes by its left edge in 16px steps up to its limit, and slides shut keeping its content', async () => {
  atWindowWidth(1920)
  useStore.setState({ sidePanelOpen: true, sidePanelWidth: 340 })
  render(<><SidePanelToggle /><SidePanel label="Note" tab="Note"><p>Kept</p></SidePanel></>)
  const edge = await screen.findByRole('separator', { name: 'Resize side panel' })
  fireEvent.keyDown(edge, { key: 'ArrowLeft' })
  expect(useStore.getState().sidePanelWidth).toBe(356)
  fireEvent.keyDown(edge, { key: 'End' })
  expect(useStore.getState().sidePanelWidth).toBe(maxSidePanelWidth)

  fireEvent.click(screen.getByRole('button', { name: 'Hide side panel' }))
  expect(useStore.getState().sidePanelOpen).toBe(false)
  expect(screen.getByText('Kept').closest('aside')!.hasAttribute('inert')).toBe(true)
  expect(screen.getByRole('button', { name: 'Show side panel' }).getAttribute('aria-expanded')).toBe('false')
})

it('narrows to keep the main panel readable, and docks nowhere without room for its narrowest', async () => {
  atWindowWidth(1100)
  useStore.setState({ sidePanelOpen: true, sidePanelWidth: 640, sidebarCollapsed: false, sidebarWidth: 258 })
  const { rerender } = render(<><SidePanelToggle /><SidePanel label="Note" tab="Note"><p>Kept</p></SidePanel></>)
  expect((await screen.findByRole('complementary', { name: 'Note' })).style.width).toBe(`${1100 - 258 - 560}px`)

  atWindowWidth(900)
  rerender(<><SidePanelToggle /><SidePanel label="Note" tab="Note"><p>Kept</p></SidePanel></>)
  expect(screen.queryByRole('complementary')).toBeNull()
  expect(screen.queryByRole('button', { name: /side panel/ })).toBeNull()
})
