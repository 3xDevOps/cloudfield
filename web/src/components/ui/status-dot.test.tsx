import { render } from '@testing-library/react'
import { StatusMark } from '@/components/ui/status-dot'

// A mark builds its class names once a render, so counting the calls counts its renders.
const classNames = vi.hoisted(() => ({ calls: 0 }))
vi.mock('@/lib/utils', async (importOriginal) => {
  const utils = await importOriginal<typeof import('@/lib/utils')>()
  return { ...utils, cn: (...inputs: Parameters<typeof utils.cn>) => (classNames.calls++, utils.cn(...inputs)) }
})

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

  it('does not render again when its parent does and its props are the same', () => {
    const Row = ({ unread }: { unread: boolean }) => <span data-unread={unread}><StatusMark tone="ended" /></span>
    const { rerender } = render(<Row unread={false} />)
    const first = classNames.calls
    rerender(<Row unread />)
    expect(classNames.calls).toBe(first)
  })
})
