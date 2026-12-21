import { act, render, screen } from '@testing-library/react'
import { useStore } from '@/store'
import { useKept } from '@/store/kept'

let write: (next: string) => void = () => {}

function Page({ id }: { id: string }) {
  const [answer, setAnswer] = useKept(`page:${id}`, 'loading')
  write = setAnswer
  return <output aria-label="answer">{answer}</output>
}

const answer = () => screen.getByLabelText('answer').textContent

describe('useKept', () => {
  beforeEach(() => useStore.setState({ identityKey: 'alice@one' }))

  it('draws the last answer at once when the page opens again', () => {
    const first = render(<Page id="a" />)
    act(() => write('three notes'))
    first.unmount()
    render(<Page id="a" />)
    expect(answer()).toBe('three notes')
  })

  it('keeps each key apart and starts over for another member', () => {
    const first = render(<Page id="b" />)
    act(() => write('b notes'))
    first.rerender(<Page id="c" />)
    expect(answer()).toBe('loading')
    first.rerender(<Page id="b" />)
    expect(answer()).toBe('b notes')
    act(() => useStore.setState({ identityKey: 'bob@one' }))
    expect(answer()).toBe('loading')
  })

  it('keeps an answer read before the first sign-in of a load lands, and drops it on sign-out', () => {
    act(() => useStore.setState({ identityKey: null }))
    render(<Page id="e" />)
    act(() => write('read at load'))
    act(() => useStore.setState({ identityKey: 'alice@one' }))
    expect(answer()).toBe('read at load')
    act(() => useStore.setState({ identityKey: null }))
    expect(answer()).toBe('loading')
  })

  it('drops an answer that lands after its page closed', () => {
    const first = render(<Page id="d" />)
    const late = write
    first.unmount()
    render(<Page id="d" />)
    act(() => write('fresh'))
    act(() => late('stale'))
    expect(answer()).toBe('fresh')
  })
})
