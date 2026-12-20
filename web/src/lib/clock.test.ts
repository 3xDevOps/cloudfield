import { act, renderHook } from '@testing-library/react'
import { useClock, useClockText } from '@/lib/clock'

describe('useClock', () => {
  afterEach(() => vi.useRealTimers())

  it('reads the current time when the first subscriber arrives after a pause', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-10-06T10:00:00Z'))
    const first = renderHook(() => useClock())
    expect(first.result.current).toBe(Date.parse('2026-10-06T10:00:00Z'))
    first.unmount()

    vi.setSystemTime(new Date('2026-10-06T10:05:00Z'))
    const next = renderHook(() => useClock())
    expect(next.result.current).toBe(Date.parse('2026-10-06T10:05:00Z'))
    next.unmount()
  })
})

describe('useClockText', () => {
  afterEach(() => vi.useRealTimers())

  it('re-renders on a tick only when the text changes', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-10-06T10:00:00Z'))
    let renders = 0
    const hour = (now: number) => `${new Date(now).getUTCHours()}h`
    const { result, unmount } = renderHook(() => {
      renders++
      return useClockText(hour)
    })
    expect(result.current).toBe('10h')
    act(() => vi.advanceTimersByTime(30 * 60_000))
    expect(renders).toBe(1)
    act(() => vi.advanceTimersByTime(30 * 60_000))
    expect(result.current).toBe('11h')
    expect(renders).toBe(2)
    unmount()
  })
})
