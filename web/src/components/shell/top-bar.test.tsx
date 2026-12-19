// jsdom has no layout, so the header's widths are stubbed with what Chromium
// measures for the real fonts: each destination's width at the default and
// Larger text sizes, the 4px gap between them, and the row as the viewport
// less the 16px of padding, an 8px gap and the mark with a 15-character
// version beside it.

import { render, screen, within } from '@testing-library/react'
import { TopBar } from '@/components/shell/top-bar'
import { useStore } from '@/store'
import { serverInfo } from '@/test/fixtures'

const destinations = {
  default: [74, 80, 113, 65, 88, 100, 84, 84],
  larger: [79, 88, 128, 70, 96, 110, 94, 93],
}
const brand = { default: 127, larger: 141 }
const more = 28

function layOut(viewport: number, size: keyof typeof destinations) {
  const style = window.getComputedStyle
  vi.spyOn(window, 'getComputedStyle').mockImplementation((element, pseudo) =>
    element.matches('nav[aria-label="Main navigation"] ul') ? ({ columnGap: '4px' } as CSSStyleDeclaration) : style(element, pseudo))
  const real = Element.prototype.getBoundingClientRect
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
    const row = this.closest('nav[aria-label="Main navigation"] ul')
    if (this === row) return { width: viewport - 24 - brand[size] } as DOMRect
    if (this.parentElement === row && row) {
      const index = Array.from(row.children).indexOf(this)
      return { width: destinations[size][index] ?? more } as DOMRect
    }
    return real.call(this)
  })
}

beforeEach(() => {
  useStore.setState({
    info: serverInfo,
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach', 'terminal'] },
  })
})

afterEach(() => vi.restoreAllMocks())

describe('header brand', () => {
  it.each([
    [1280, 'default', true],
    [867, 'default', true],
    [866, 'default', false],
    [1280, 'larger', true],
    [951, 'larger', true],
    [950, 'larger', false],
    [768, 'larger', false],
  ] as const)('at %ipx and %s text shows the mark and version, Activity visible: %s', (viewport, size, activity) => {
    layOut(viewport, size)
    render(<TopBar />)
    const banner = screen.getByRole('banner')
    expect(within(banner).getAllByRole('img', { name: 'Cloudfield' }).map((mark) => mark.getAttribute('src'))).toEqual(['/cloudfield-mark.svg', '/cloudfield-mark-for-light-backgrounds.svg'])
    expect(within(banner).getByText('v1.2.3').getAttribute('title')).toBe(serverInfo.server_version)
    const navigation = within(banner).getByRole('navigation', { name: 'Main navigation' })
    expect(within(navigation).queryByRole('button', { name: 'Activity' }) !== null).toBe(activity)
    expect(within(navigation).queryByRole('button', { name: 'More navigation' }) === null).toBe(activity)
  })
})

it('lights a page tab under the pointer with the frame hover and leaves the current one to its fill', () => {
  layOut(1280, 'default')
  useStore.setState({ route: { name: 'board', params: {} } })
  render(<TopBar />)
  const tab = (name: string) => screen.getByRole('button', { name }).closest('[data-slot=list-row]')!.className

  expect(tab('Home')).not.toMatch(/hover:bg-/)
  expect(tab('Agents')).toContain('hover:bg-hover-chrome')
  expect(tab('Agents')).not.toMatch(/hover:bg-hover(?!-chrome)/)
})
