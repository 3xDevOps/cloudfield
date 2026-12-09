import { createRootStore } from '@/store'

const stored = () => JSON.parse(localStorage.getItem('aether.ui')!)

describe('aether.ui persistence', () => {
  it('writes once after loading, then only when a persisted preference changes, and then at once', () => {
    const store = createRootStore()
    const setItem = vi.spyOn(Storage.prototype, 'setItem')

    for (let i = 0; i < 50; i++) store.setState({ hydrated: i % 2 === 0 })
    expect(setItem).toHaveBeenCalledTimes(1)

    store.getState().setOwnerFilter('mem_bob')
    expect(setItem).toHaveBeenCalledTimes(2)
    expect(stored().state.ownerFilter).toBe('mem_bob')
  })
  it('keeps the owner filter and open session across a new store', () => {
    const store = createRootStore()
    store.getState().setOwnerFilter('mem_bob')
    store.getState().navigate('run', { runId: 'run_1', view: 'session' })

    const reloaded = createRootStore()

    expect(reloaded.getState()).toMatchObject({
      ownerFilter: 'mem_bob',
      route: { name: 'run', params: { runId: 'run_1', view: 'session' } },
    })
  })
  it('uses an explicit URL route over the saved location', () => {
    const store = createRootStore()
    store.getState().navigate('run', { runId: 'run_saved' })
    window.history.replaceState(null, '', '/?run=run_link')

    const reloaded = createRootStore()

    expect(reloaded.getState().route).toEqual({ name: 'run', params: { runId: 'run_link' } })
  })
  it('ignores a malformed saved route', () => {
    localStorage.setItem('aether.ui', JSON.stringify({
      state: { route: { name: 'run', params: null } },
      version: 15,
    }))

    const store = createRootStore()

    expect(store.getState().route).toEqual({ name: 'board', params: {} })
  })

  it('retries a preference write the browser refused', () => {
    const store = createRootStore()
    vi.spyOn(Storage.prototype, 'setItem').mockImplementationOnce(() => {
      throw new DOMException('full', 'QuotaExceededError')
    })
    expect(() => store.getState().setOwnerFilter('mem_bob')).toThrow('full')

    store.setState({ hydrated: true })
    expect(stored().state.ownerFilter).toBe('mem_bob')
  })

  it('drops the Mine switch a version 12 stored, so the owner filter starts at everyone', () => {
    localStorage.setItem('aether.ui', JSON.stringify({ state: { mineOnly: true, activeWorkspace: 'wsp_1' }, version: 12 }))
    const store = createRootStore()
    expect(store.getState()).toMatchObject({ ownerFilter: '', activeWorkspace: 'wsp_1' })
    expect(store.getState()).not.toHaveProperty('mineOnly')
    expect(stored()).toMatchObject({ version: 15 })
    expect(stored().state).not.toHaveProperty('mineOnly')
  })
})
