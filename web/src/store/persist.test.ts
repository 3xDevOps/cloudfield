import { createRootStore } from '@/store'

const stored = () => JSON.parse(localStorage.getItem('cloudfield.ui')!)

describe('cloudfield.ui persistence', () => {
  it('writes once after loading, then only when a persisted preference changes, and then at once', () => {
    const store = createRootStore()
    const setItem = vi.spyOn(Storage.prototype, 'setItem')

    for (let i = 0; i < 50; i++) store.setState({ hydrated: i % 2 === 0 })
    expect(setItem).toHaveBeenCalledTimes(1)

    store.getState().setOwnerFilter('mem_bob')
    expect(setItem).toHaveBeenCalledTimes(2)
    expect(stored().state.ownerFilter).toBe('mem_bob')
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
    localStorage.setItem('cloudfield.ui', JSON.stringify({ state: { mineOnly: true, activeWorkspace: 'wsp_1' }, version: 12 }))
    const store = createRootStore()
    expect(store.getState()).toMatchObject({ ownerFilter: '', activeWorkspace: 'wsp_1' })
    expect(store.getState()).not.toHaveProperty('mineOnly')
    expect(stored()).toMatchObject({ version: 16 })
    expect(stored().state).not.toHaveProperty('mineOnly')
  })

  it('drops the panel column widths a version 15 stored, for the workbench layout that replaces them', () => {
    localStorage.setItem('cloudfield.ui', JSON.stringify({ state: { runPanelWidth: 600, runPanelShares: { changes: 2 }, runDetailsWidth: 400 }, version: 15 }))
    const store = createRootStore()
    expect(store.getState()).not.toHaveProperty('runPanelWidth')
    expect(store.getState().runBench.columns).toEqual([['details']])
    expect(stored().state).not.toHaveProperty('runPanelShares')
  })
})
