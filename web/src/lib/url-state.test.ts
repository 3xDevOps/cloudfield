import { act } from '@testing-library/react'
import { bindRouteToUrl, historyDepth, hrefFor, redirectRoute, routeFromQuery, routeQuery, sessionEntry } from '@/lib/url-state'
import { createRootStore } from '@/store'
import { atViewport } from '@/test/viewport'
import type { Route } from '@/store/ui'

const query = (route: Route) => routeQuery(route).toString()

afterEach(() => {
  window.history.replaceState(null, '', '/')
})

describe('route in the query string', () => {
  it('keeps a memory path with a version in the settings entry', () => {
    for (const entry of ['procedures/release-checklist.md@2', ':quarantined', 'team/shop/']) {
      const route: Route = { name: 'settings', params: { section: 'memory', entry } }
      expect(routeFromQuery(routeQuery(route))).toEqual(route)
    }
  })

  it.each<[Route, string]>([
    [{ name: 'board', params: {} }, ''],
    [{ name: 'run', params: { runId: 'run_1' } }, 'run=run_1'],
    [{ name: 'run', params: { runId: 'run_1', view: 'changes' } }, 'run=run_1&view=changes'],
    [{ name: 'run', params: { runId: 'run_1', view: 'changes', main: 'trace' } }, 'run=run_1&view=changes&main=trace'],
    [{ name: 'run', params: { runId: 'run_1', view: 'changes', repo: 'wsp_docs' } }, 'run=run_1&view=changes&repo=wsp_docs'],
    [{ name: 'run', params: { runId: 'run_1', view: 'files', main: 'changes', repo: 'wsp_docs' } }, 'run=run_1&view=files&main=changes&repo=wsp_docs'],
    [{ name: 'run', params: { runId: 'run_1', view: 'session', agent: 'toolu_1' } }, 'run=run_1&view=session&agent=toolu_1'],
    [{ name: 'run', params: { runId: 'run_1', message: 'm1' } }, 'run=run_1&message=m1'],
    [{ name: 'run', params: { runId: 'run_1', view: 'session', message: 'm1', kind: 'steer_request' } }, 'run=run_1&view=session&message=m1&kind=steer_request'],
    [{ name: 'settings', params: {} }, 'page=settings'],
    [{ name: 'settings', params: { section: 'connectors' } }, 'page=settings&id=connectors'],
    [{ name: 'workspace', params: { workspaceId: 'wsp_1' } }, 'page=workspace&id=wsp_1'],
    [{ name: 'templates', params: { template: 'dep-audit' } }, 'page=templates&id=dep-audit'],
    [{ name: 'needs-you', params: { question: 'q-a1b2c3d4e5' } }, 'page=needs-you&id=q-a1b2c3d4e5'],
    [{ name: 'needs-you', params: { tab: 'history' } }, 'page=needs-you&tab=history'],
    [{ name: 'needs-you', params: { request: 'carry-a1b2c3d4e5' } }, 'page=needs-you&request=carry-a1b2c3d4e5'],
    [{ name: 'review', params: { runId: 'run_1', view: 'changes', repo: 'wsp_docs' } }, 'page=review&id=run_1&repo=wsp_docs'],
  ])('writes %o as "%s" and reads it back', (route, text) => {
    expect(query(route)).toBe(text)
    expect(routeFromQuery(new URLSearchParams(text))).toEqual(route)
  })

  it('reads the shells\' bare ?run= deep link as that run with its default view', () => {
    expect(routeFromQuery(new URLSearchParams('run=run_9'))).toEqual({ name: 'run', params: { runId: 'run_9' } })
  })

  it('reads a link to a message to the agent as Chat, whatever view it names or leaves out', () => {
    const route = { name: 'run', params: { runId: 'run_9', view: 'session', message: 'm1', kind: 'steer_request' } }
    for (const view of ['', '&view=changes&main=trace']) expect(routeFromQuery(new URLSearchParams(`run=run_9${view}&message=m1&kind=steer_request`))).toEqual(route)
  })

  it('reads the old diff view as Changes and drops a view, or a main view, it does not know', () => {
    expect(routeFromQuery(new URLSearchParams('run=run_9&view=diff'))).toEqual({ name: 'run', params: { runId: 'run_9', view: 'changes' } })
    expect(routeFromQuery(new URLSearchParams('run=run_9&view=events'))).toEqual({ name: 'run', params: { runId: 'run_9' } })
    expect(routeFromQuery(new URLSearchParams('run=run_9&main=trace'))).toEqual({ name: 'run', params: { runId: 'run_9' } })
    expect(routeFromQuery(new URLSearchParams('run=run_9&view=files&main=board'))).toEqual({ name: 'run', params: { runId: 'run_9', view: 'files' } })
    expect(routeFromQuery(new URLSearchParams('run=run_9&view=files&repo=wsp_docs'))).toEqual({ name: 'run', params: { runId: 'run_9', view: 'files' } })
  })

  it('keeps every other query parameter and the hash', () => {
    expect(hrefFor('http://h/?keep=1&page=files#x', { name: 'run', params: { runId: 'r' } }))
      .toBe('http://h/?keep=1&run=r#x')
    expect(hrefFor('http://h/?run=r&agent=old&keep=1', { name: 'run', params: { runId: 'r' } }))
      .toBe('http://h/?keep=1&run=r')
    expect(hrefFor('http://h/?run=r&message=m1&kind=comment&keep=1', { name: 'run', params: { runId: 'r' } }))
      .toBe('http://h/?keep=1&run=r')
    expect(hrefFor('http://h/?page=needs-you&tab=history', { name: 'needs-you', params: {} }))
      .toBe('http://h/?page=needs-you')
  })
})

describe('bindRouteToUrl', () => {
  it('reads a phone\'s bare address as Needs you when Back returns to it, as on load', () => {
    atViewport(390, { pointer: 'coarse' })
    window.history.replaceState(null, '', '/')
    const store = createRootStore()
    const stop = bindRouteToUrl(store)
    onTestFinished(stop)
    window.history.replaceState(null, '', '/')

    act(() => store.getState().navigate('run', { runId: 'run_1' }))
    act(() => {
      window.history.back()
    })
    return vi.waitFor(() => expect(store.getState().route).toEqual({ name: 'needs-you', params: {} }))
  })

  it('remembers where a session was opened across its own entries, for a phone\'s Back', () => {
    const store = createRootStore()
    store.setState({ route: { name: 'needs-you', params: {} } })
    const stop = bindRouteToUrl(store)
    onTestFinished(stop)
    expect(sessionEntry()).toBeUndefined()

    act(() => store.getState().navigate('run', { runId: 'run_1' }))
    act(() => redirectRoute(store, { name: 'run', params: { runId: 'run_1', view: 'terminal' } }))
    act(() => store.getState().navigate('run', { runId: 'run_1', view: 'session', agent: 'toolu_1' }))
    expect([historyDepth(), sessionEntry()]).toEqual([2, 1])

    act(() => store.getState().navigate('run', { runId: 'run_2' }))
    expect([historyDepth(), sessionEntry()]).toEqual([3, 3])
    act(() => store.getState().navigate('settings'))
    expect([historyDepth(), sessionEntry()]).toEqual([4, undefined])
  })

  it('starts the store on the address, pushes each navigation and follows back', () => {
    window.history.replaceState(null, '', '/?run=run_1&view=changes')
    const store = createRootStore()
    expect(store.getState().route).toEqual({ name: 'run', params: { runId: 'run_1', view: 'changes' } })
    const stop = bindRouteToUrl(store)
    onTestFinished(stop)

    act(() => store.getState().navigate('settings'))
    expect(window.location.search).toBe('?page=settings')

    act(() => {
      window.history.back()
    })
    // On a desktop Changes opens beside Chat, and the entry learns that main view in place.
    return vi.waitFor(() => {
      expect(window.location.search).toBe('?run=run_1&view=changes&main=session')
      expect(store.getState().route).toEqual({ name: 'run', params: { runId: 'run_1', view: 'changes', main: 'session' } })
    })
  })

  it('opens panels of the session on screen, and returns to its main view, in its entry, and pushes a subagent opened there', () => {
    const store = createRootStore()
    store.setState({ route: { name: 'settings', params: {} } })
    const stop = bindRouteToUrl(store)
    onTestFinished(stop)
    // jsdom's history keeps the entries earlier tests went back from, so count the dashboard's own pushes.
    act(() => store.getState().navigate('run', { runId: 'run_1', view: 'changes' }))
    expect(historyDepth()).toBe(1)
    act(() => store.getState().navigate('run', { runId: 'run_1', view: 'files' }))
    act(() => store.getState().navigate('run', { runId: 'run_1', view: 'session' }))
    expect(window.location.search).toBe('?run=run_1&view=session')
    expect(historyDepth()).toBe(1)
    act(() => store.getState().navigate('run', { runId: 'run_1', view: 'changes' }))
    act(() => store.getState().navigate('run', { runId: 'run_1', view: 'session', agent: 'toolu_1' }))
    expect(historyDepth()).toBe(2)
  })

  it('shows the view an entry names on back without remembering it', () => {
    window.history.replaceState(null, '', '/?run=run_1&view=terminal')
    const store = createRootStore()
    const stop = bindRouteToUrl(store)
    onTestFinished(stop)

    act(() => store.getState().navigate('run', { runId: 'run_1', view: 'session' }))
    act(() => {
      window.history.back()
    })
    return vi.waitFor(() => {
      expect(store.getState().route).toEqual({ name: 'run', params: { runId: 'run_1', view: 'terminal' } })
      expect(store.getState().runViewMemory).toEqual({ run_1: 'session' })
    })
  })

  it('leaves the history alone when the route does not change the address', () => {
    const store = createRootStore()
    const stop = bindRouteToUrl(store)
    onTestFinished(stop)
    const length = window.history.length

    act(() => store.getState().navigate('board'))

    expect(window.history.length).toBe(length)
  })

  it('replaces the entry on a redirect so back skips the redirected address', () => {
    window.history.replaceState(null, '', '/?page=settings')
    window.history.pushState(null, '', '/?run=run_gone')
    const store = createRootStore()
    const stop = bindRouteToUrl(store)
    onTestFinished(stop)

    act(() => redirectRoute(store, { name: 'board', params: {} }))
    expect(window.location.search).toBe('')

    act(() => {
      window.history.back()
    })
    return vi.waitFor(() => {
      expect(window.location.search).toBe('?page=settings')
      expect(store.getState().route).toEqual({ name: 'settings', params: {} })
    })
  })
})

it('hands a redirect to Next as a new address, keeping what the entry holds', () => {
  window.history.replaceState({ __NA: true, depth: 2 }, '', '/?run=run_1&message=m1')
  const replace = vi.spyOn(window.history, 'replaceState')
  onTestFinished(() => replace.mockRestore())
  redirectRoute(createRootStore(), { name: 'run', params: { runId: 'run_1' } })
  expect(replace.mock.lastCall![0].__NA).toBeUndefined()
  expect(historyDepth()).toBe(2)
  expect(window.location.search).toBe('?run=run_1')
})

describe('an address the desktop app moves to', () => {
  it('is seen with its query before the route rewrites it', () => {
    const store = createRootStore()
    const seen: string[] = []
    const stop = bindRouteToUrl(store, (query) => seen.push(query.toString()))
    window.history.pushState(null, '', '/?assistant=1&card=c1')
    window.dispatchEvent(new PopStateEvent('popstate'))
    stop()
    window.history.replaceState(null, '', '/')
    expect(seen).toEqual(['assistant=1&card=c1'])
  })

  it('opens a card over the page in place, so Back leaves it', () => {
    window.history.replaceState(null, '', '/?page=settings')
    window.history.pushState(null, '', '/?run=run_a')
    const store = createRootStore()
    const stop = bindRouteToUrl(store)
    onTestFinished(stop)
    const length = window.history.length

    act(() => {
      window.history.replaceState(window.history.state, '', '/?run=run_a&assistant=1&card=c1')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    expect(window.location.search).toBe('?run=run_a')
    expect(window.history.length).toBe(length)

    act(() => {
      window.history.back()
    })
    return vi.waitFor(() => {
      expect(window.location.search).toBe('?page=settings')
      expect(store.getState().route).toEqual({ name: 'settings', params: {} })
    })
  })
})
