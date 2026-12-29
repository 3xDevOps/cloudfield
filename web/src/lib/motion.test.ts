import { flash } from '@/lib/motion'

it('holds the fill before it fades, and under reduced motion shows it still for as long', () => {
  const animate = vi.spyOn(Element.prototype, 'animate')
  const media = vi.spyOn(window, 'matchMedia')
  onTestFinished(() => {
    animate.mockRestore()
    media.mockRestore()
  })
  const frames = () => (animate.mock.lastCall![0] as Keyframe[]).map(({ backgroundColor, offset }) => [backgroundColor === 'transparent' ? 'none' : 'fill', offset])
  flash(document.body)
  expect(frames()).toEqual([['fill', undefined], ['fill', 0.4], ['none', undefined]])
  media.mockReturnValue({ matches: true } as MediaQueryList)
  flash(document.body)
  expect(frames()).toEqual([['fill', undefined], ['fill', undefined]])
})
