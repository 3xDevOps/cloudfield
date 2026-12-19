import { act, fireEvent, render, renderHook, screen } from '@testing-library/react'
import { onTestFinished } from 'vitest'
import { Bot } from '@/components/icons'
import { EmptyState } from '@/components/ui/empty-state'
import { FadeStrip } from '@/components/ui/fade-strip'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { PageBody } from '@/components/ui/page-body'
import { PaneHeader } from '@/components/ui/pane-header'
import { StatTile } from '@/components/ui/stat-tile'
import { useTween } from '@/lib/use-tween'

describe('PageBody', () => {
  it('centres one column at the named width and fades in', () => {
    render(<PageBody width="xl" data-testid="body" />)
    const cls = screen.getByTestId('body').getAttribute('class')!
    expect(cls).toContain('max-w-6xl')
    expect(cls).toContain('gap-8')
    expect(cls).toContain('animate-fade-in')
    expect(cls).toContain('motion-reduce:animate-none')
  })

  it('lets a page tighten its own gap', () => {
    render(<PageBody className="gap-6" data-testid="body" />)
    const cls = screen.getByTestId('body').getAttribute('class')!
    expect(cls).toContain('max-w-3xl')
    expect(cls).toContain('gap-6')
    expect(cls).not.toContain('gap-8')
  })
})

describe('InsetList', () => {
  it('is a plain row without onOpen', () => {
    render(<InsetList aria-label="Things"><InsetListItem>One</InsetListItem></InsetList>)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByRole('list', { name: 'Things' }).getAttribute('class')).toContain('divide-y')
  })

  it('makes the whole row one button named by its content', () => {
    const open = vi.fn()
    render(
      <InsetList>
        <InsetListItem onOpen={open} className="flex-col">
          <span>session run_1</span>
          <span>4 KB</span>
        </InsetListItem>
      </InsetList>,
    )
    const button = screen.getByRole('button', { name: /^session run_1/ })
    expect(button.getAttribute('class')).toContain('flex-col')
    expect(button.closest('li')!.getAttribute('class')).toContain('hover:bg-hover')
    fireEvent.click(button)
    expect(open).toHaveBeenCalledTimes(1)
  })
})

describe('StatTile', () => {
  it('names itself by its label and puts the chart at the foot', () => {
    render(<StatTile label="Success rate" value="40%" spark={<i data-testid="spark" />}>Runs: 2 of 5</StatTile>)
    const tile = screen.getByRole('article', { name: 'Success rate' })
    expect(tile.textContent).toContain('40%')
    expect(tile.querySelector('p')!.getAttribute('class')).toContain('text-stat')
    expect(screen.getByTestId('spark').parentElement!.getAttribute('class')).toContain('mt-auto')
  })

  it('reads as a group, and compact for a line of words', () => {
    render(<StatTile role="group" label="Pressure" value="CPU 3%" compact />)
    expect(screen.getByRole('group', { name: 'Pressure' }).querySelector('p')!.getAttribute('class')).toContain('text-prose')
  })
})

describe('EmptyState', () => {
  it('draws its icon in a circle above the title', () => {
    render(<EmptyState icon={<Bot />} title="No agents" action={<button type="button">Add</button>}>Agents you install show here.</EmptyState>)
    const circle = document.querySelector('[data-slot="empty-state-icon"]')!
    expect(circle.className).toContain('rounded-full')
    expect(circle.querySelector('svg')).not.toBeNull()
    expect(circle.nextElementSibling!.textContent).toBe('No agents')
  })

  it('draws no circle without an icon, and frames itself only on a page', () => {
    render(<EmptyState title="Nothing" />)
    expect(document.querySelector('[data-slot="empty-state-icon"]')).toBeNull()
    expect(document.querySelector('[data-slot="empty-state"]')!.className).not.toContain('rounded-card')
    render(<EmptyState framed title="Framed" />)
    expect(document.querySelectorAll('[data-slot="empty-state"]')[1].className).toContain('rounded-card')
  })
})

describe('useTween', () => {
  const frames: FrameRequestCallback[] = []

  beforeEach(() => {
    document.documentElement.style.setProperty('--duration-glide', '300ms')
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => frames.push(callback))
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    vi.spyOn(performance, 'now').mockReturnValue(0)
  })

  afterEach(() => {
    frames.length = 0
    document.documentElement.style.removeProperty('--duration-glide')
    vi.restoreAllMocks()
  })

  it('shows the first target at once, then glides to the next and lands on it', () => {
    const { result, rerender } = renderHook(({ value }) => useTween(value), { initialProps: { value: 10 as number | undefined } })
    expect(result.current).toBe(10)
    expect(frames).toHaveLength(0)

    rerender({ value: 20 })
    expect(frames).toHaveLength(1)
    act(() => frames.shift()!(150))
    expect(result.current).toBeGreaterThan(10)
    expect(result.current).toBeLessThan(20)
    act(() => frames.shift()!(300))
    expect(result.current).toBe(20)
    expect(frames).toHaveLength(0)
  })

  it('shows the first value at once when it arrives after mount', () => {
    const { result, rerender } = renderHook(({ value }) => useTween(value), { initialProps: { value: undefined as number | undefined } })
    expect(result.current).toBeUndefined()
    rerender({ value: 42 })
    expect(result.current).toBe(42)
    expect(frames).toHaveLength(0)
  })

  it('treats a reading that is not finite as none and recovers on the next valid one', () => {
    const { result, rerender } = renderHook(({ value }) => useTween(value), { initialProps: { value: 10 as number | undefined } })
    rerender({ value: Infinity })
    expect(result.current).toBeUndefined()
    rerender({ value: 30 })
    expect(result.current).toBe(30)
    expect(frames).toHaveLength(0)
  })

  it('snaps under reduced motion', () => {
    vi.spyOn(window, 'matchMedia').mockImplementation(
      (query: string) => ({ matches: query.includes('prefers-reduced-motion'), addEventListener() {}, removeEventListener() {} }) as unknown as MediaQueryList,
    )
    const { result, rerender } = renderHook(({ value }) => useTween(value), { initialProps: { value: 10 } })
    rerender({ value: 20 })
    expect(result.current).toBe(20)
    expect(frames).toHaveLength(0)
  })
})

describe('FadeStrip', () => {
  it('scrolls sideways under an upright wheel until it reaches an end, then lets the page scroll', () => {
    render(<FadeStrip data-testid="strip">tabs</FadeStrip>)
    const strip = screen.getByTestId('strip')
    let left = 0
    Object.defineProperty(strip, 'scrollLeft', { get: () => left, set: (value: number) => { left = Math.max(0, Math.min(value, 150)) } })

    expect(fireEvent.wheel(strip, { deltaY: 100 })).toBe(false)
    expect(left).toBe(100)
    expect(fireEvent.wheel(strip, { deltaY: 100 })).toBe(false)
    expect(left).toBe(150)
    expect(fireEvent.wheel(strip, { deltaY: 100 })).toBe(true)
    expect(fireEvent.wheel(strip, { deltaX: 40, deltaY: 10 })).toBe(true)
    expect(left).toBe(150)
  })
})

describe('PaneHeader', () => {
  it('takes a parent crumb that wrapped onto the clipped line out of the tab order', () => {
    const observers: ResizeObserverCallback[] = []
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: ResizeObserverCallback) { observers.push(callback) }
      observe() {}
      disconnect() {}
    })
    let wrapped = false
    const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const top = wrapped && this.hasAttribute('data-crumb') ? 40 : 0
      return { x: 0, y: top, top, left: 0, right: 100, bottom: top + 28, width: 100, height: 28, toJSON: () => ({}) }
    })
    onTestFinished(() => {
      rect.mockRestore()
      vi.unstubAllGlobals()
    })
    render(<PaneHeader title="docs-site" parents={[{ label: 'Manage workspaces', onClick: () => {} }]} />)
    const crumb = screen.getByRole('button', { name: 'Manage workspaces' })
    const measure = () => act(() => observers.forEach((callback) => callback([], {} as ResizeObserver)))

    measure()
    expect(crumb.closest('[inert]')).toBeNull()
    wrapped = true
    measure()
    expect(crumb.closest('[inert]')).not.toBeNull()
  })

  it('keeps the view switch beside the title and the state line after it', () => {
    render(<PaneHeader title="Home" viewSwitch={<span>views</span>} stateLine={<span>Reconnecting</span>} actions={<span>filter</span>} />)
    const order = ['Home', 'views', 'Reconnecting', 'filter'].map((text) => screen.getByText(text))
    for (const [before, after] of order.slice(0, -1).map((node, i) => [node, order[i + 1]!])) {
      expect(before!.compareDocumentPosition(after!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    }
  })
})
