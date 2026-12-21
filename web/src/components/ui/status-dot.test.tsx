import { render } from '@testing-library/react'
import { StatusMark } from '@/components/ui/status-dot'

describe('StatusMark', () => {
  it('layers and clips only a moving mark; a resting one is a single svg in the flow', () => {
    const { container } = render(<><StatusMark tone="working" mark="start" /><StatusMark tone="working" mark="start" still /><StatusMark tone="ended" /></>)
    const [moving, still, resting] = [...container.querySelectorAll<HTMLElement>('[data-slot=status-mark]')]
    expect(moving!.className).toContain('supports-[overflow-clip-margin:2px]:motion-safe:overflow-clip')
    // Chromium drops a calc() clip margin and cuts the strokes at the box.
    expect(moving!.className).toContain('motion-safe:[overflow-clip-margin:2px]')
    expect(moving!.querySelectorAll('svg.absolute')).toHaveLength(2)
    for (const mark of [still!, resting!]) {
      expect(mark.className).not.toMatch(/overflow-clip|relative/)
      expect(mark.querySelectorAll('svg')).toHaveLength(1)
      expect(mark.querySelector('svg.absolute')).toBeNull()
    }
    expect(still!.querySelectorAll('path')).toHaveLength(3)
  })
})
