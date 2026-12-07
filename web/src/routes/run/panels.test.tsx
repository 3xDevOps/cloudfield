import { render, screen } from '@testing-library/react'
import type { RefObject } from 'react'
import { PanelColumn } from '@/routes/run/panels'
import type { RunView } from '@/routes/run/views'

const assistant = vi.hoisted(() => ({ floating: 0 }))
vi.mock('@/components/assistant/panel', () => ({ useAssistantFloating: () => assistant.floating }))

function column(panels: RunView[], asked: RefObject<RunView | null>, kept: RunView[] = [], alone = true) {
  return (
    <PanelColumn runId="run_1" panels={panels} kept={kept} areaWidth={1000} maxWidth={440} overlay={false} alone={alone} asked={asked} onClose={() => {}} onDetach={() => {}}>
      {(view) => view}
    </PanelColumn>
  )
}

describe('the panel column', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    assistant.floating = 0
    document.getElementById('assistant')?.remove()
  })

  it('moves only for a panel the viewer asked this tile for', () => {
    const animate = vi.spyOn(Element.prototype, 'animate')
    const asked: RefObject<RunView | null> = { current: null }
    render(column(['changes'], asked)).unmount()
    expect(animate).not.toHaveBeenCalled()

    asked.current = 'changes'
    const { rerender } = render(column(['changes'], asked))
    const slide = screen.getByRole('region', { name: 'Changes' }).parentElement
    expect(animate.mock.contexts).toEqual([slide])
    expect(animate.mock.calls[0]![0]).toEqual([{ translate: '100%' }, { translate: 'none' }])
    expect(asked.current).toBeNull()

    asked.current = 'files'
    rerender(column(['changes', 'files'], asked))
    expect(animate.mock.contexts).toEqual([slide, screen.getByRole('region', { name: 'Files' })])
    expect(animate.mock.calls[1]![0]).toEqual([{ opacity: 0 }, { opacity: 1 }])

    rerender(column(['changes', 'files', 'browser'], asked))
    expect(animate).toHaveBeenCalledTimes(2)
  })

  it('keeps a closed panel mounted and inert, and slides the same column in when it opens again', () => {
    const animate = vi.spyOn(Element.prototype, 'animate')
    const asked: RefObject<RunView | null> = { current: null }
    const { rerender } = render(column(['changes'], asked))
    const changes = screen.getByRole('region', { name: 'Changes' })
    rerender(column([], asked, ['changes']))
    expect(changes.isConnected).toBe(true)
    expect([changes.hasAttribute('inert'), changes.parentElement!.hasAttribute('inert')]).toEqual([true, true])

    asked.current = 'changes'
    rerender(column(['changes'], asked))
    expect(changes.closest('[inert]')).toBeNull()
    expect(animate.mock.contexts).toEqual([changes.parentElement])
  })

  it('stays still under reduced motion', () => {
    vi.spyOn(window, 'matchMedia').mockImplementation(
      (query: string) => ({ matches: query.includes('prefers-reduced-motion'), addEventListener() {}, removeEventListener() {} }) as unknown as MediaQueryList,
    )
    const animate = vi.spyOn(Element.prototype, 'animate')
    const asked: RefObject<RunView | null> = { current: 'changes' }
    const { rerender } = render(column(['changes'], asked))
    asked.current = 'files'
    rerender(column(['changes', 'files'], asked))
    expect(animate).not.toHaveBeenCalled()
  })

  it('is inert while it lies wholly under the floating assistant, alone in its tile, and comes back when the assistant closes', () => {
    assistant.floating = 400
    const asked: RefObject<RunView | null> = { current: null }
    const { rerender } = render(column(['changes'], asked))
    const changes = screen.getByRole('region', { name: 'Changes' }).parentElement!
    expect(changes.hasAttribute('inert')).toBe(true)
    rerender(column(['changes'], asked, [], false))
    expect(changes.hasAttribute('inert')).toBe(false)

    rerender(column(['changes'], asked))
    assistant.floating = 0
    rerender(column(['changes'], asked))
    expect(changes.hasAttribute('inert')).toBe(false)
  })

  it('follows the sliding assistant from where its own slide-in has it', () => {
    const asked: RefObject<RunView | null> = { current: null }
    const { rerender } = render(column(['changes'], asked))
    const changes = screen.getByRole('region', { name: 'Changes' }).parentElement!
    const slide = document.body.appendChild(Object.assign(document.createElement('aside'), { id: 'assistant' }))
    slide.getAnimations = () => [{ finished: new Promise(() => {}) } as unknown as Animation]
    const style = getComputedStyle
    vi.spyOn(window, 'getComputedStyle').mockImplementation((el) => (el === changes ? ({ translate: '60%' } as CSSStyleDeclaration) : style(el)))
    const animate = vi.spyOn(Element.prototype, 'animate')
    assistant.floating = 400
    rerender(column(['changes'], asked))
    expect(animate.mock.contexts).toEqual([changes])
    expect(animate.mock.calls[0]![0]).toEqual([{ translate: '60%' }, { translate: '40px' }])
  })
})
