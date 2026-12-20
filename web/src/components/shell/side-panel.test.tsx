import { fireEvent, render, screen } from '@testing-library/react'
import { SidePanel, SidePanelToggle } from '@/components/shell/side-panel'
import { useStore } from '@/store'
import { maxSidePanelWidth, minSidePanelWidth } from '@/store/ui'
import { atViewport } from '@/test/viewport'

it('resizes by its left edge in 16px steps up to its limit, and slides shut keeping its content', async () => {
  atViewport(1920)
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

it('narrows so the main panel keeps its readable width, down to its own narrowest', async () => {
  const resize = atViewport(1100)
  useStore.setState({ sidePanelOpen: true, sidePanelWidth: maxSidePanelWidth, sidebarCollapsed: false, sidebarWidth: 258 })
  render(<SidePanel label="Note" tab="Note"><p>Kept</p></SidePanel>)
  const panel = await screen.findByRole('complementary', { name: 'Note' })
  expect(panel.style.width).toBe(`${1100 - 258 - 560}px`)

  resize(800)
  expect(panel.style.width).toBe(`${minSidePanelWidth}px`)
  expect(screen.getByRole('separator', { name: 'Resize side panel' }).getAttribute('aria-valuemax')).toBe(`${minSidePanelWidth}`)
})
