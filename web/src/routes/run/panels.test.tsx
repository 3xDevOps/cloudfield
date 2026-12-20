import { render, screen } from '@testing-library/react'
import type { RefObject } from 'react'
import { PanelColumn } from '@/routes/run/panels'
import type { RunView } from '@/routes/run/views'

function column(panels: RunView[], asked: RefObject<RunView | null>, kept: RunView[] = [], inset = 0) {
  return (
    <PanelColumn runId="run_1" panels={panels} kept={kept} areaWidth={1000} minWidth={320} maxWidth={440} overlay={false} covers={false} tabWidth={0} inset={inset} beside asked={asked} onClose={() => {}} onDetach={() => {}}>
      {(view) => view}
    </PanelColumn>
  )
}

describe('the panel column', () => {
  afterEach(() => {
    vi.restoreAllMocks()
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

  it('starts Changes taller than Files and a Terminal shorter, until resized', () => {
    render(column(['changes', 'files', 'terminal'], { current: null }))
    const grow = (name: string) => Number(screen.getByRole('region', { name }).style.flexGrow).toFixed(3)
    expect([grow('Changes'), grow('Files'), grow('Terminal')]).toEqual(['0.500', '0.333', '0.167'])
  })

  it('lifts a column that lies over the main view onto a raised surface with a control edge', () => {
    const { rerender } = render(column(['changes'], { current: null }))
    const lifted = () => ['bg-raised', 'border-control'].every((name) => screen.getByRole('region', { name: 'Changes' }).parentElement!.classList.contains(name))
    expect(lifted()).toBe(false)
    rerender(
      <PanelColumn runId="run_1" panels={['changes']} kept={[]} areaWidth={1000} minWidth={320} maxWidth={440} overlay covers={false} tabWidth={0} inset={0} beside asked={{ current: null }} onClose={() => {}} onDetach={() => {}}>
        {(view) => view}
      </PanelColumn>,
    )
    expect(lifted()).toBe(true)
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

  it('ends where the floating assistant begins, and moves at once when the assistant closes', () => {
    const asked: RefObject<RunView | null> = { current: null }
    const { rerender } = render(column(['changes'], asked, [], 400))
    const changes = screen.getByRole('region', { name: 'Changes' }).parentElement!
    expect([changes.style.marginRight, changes.closest('[inert]')]).toEqual(['400px', null])
    const animate = vi.spyOn(Element.prototype, 'animate')
    rerender(column(['changes'], asked))
    expect(changes.style.marginRight).toBe('0px')
    expect(animate).not.toHaveBeenCalled()
  })

  it('moves left on the assistant\'s slide at its final width, only while the assistant slides', () => {
    const asked: RefObject<RunView | null> = { current: null }
    const { rerender } = render(column(['changes'], asked))
    const changes = screen.getByRole('region', { name: 'Changes' }).parentElement!
    const animate = vi.spyOn(Element.prototype, 'animate')
    rerender(column(['changes'], asked, [], 400))
    expect(animate).not.toHaveBeenCalled()

    rerender(column(['changes'], asked))
    const assistant = document.body.appendChild(Object.assign(document.createElement('aside'), { id: 'assistant' }))
    assistant.getAnimations = () => [{} as Animation]
    rerender(column(['changes'], asked, [], 400))
    expect(animate.mock.contexts).toEqual([changes])
    expect(animate.mock.calls[0]![0]).toEqual([{ translate: '400px' }, { translate: 'none' }])
    expect(changes.style.width).toBe('440px')

    const cancel = vi.spyOn(animate.mock.results[0]!.value as Animation, 'cancel')
    rerender(column(['changes'], asked))
    expect(cancel).toHaveBeenCalled()
  })
})
