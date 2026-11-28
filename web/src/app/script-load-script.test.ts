import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { scriptLoadScript, scriptReloadKey } from '@/app/script-load-script'

describe('first-page script that does not load', () => {
  const reload = vi.fn()
  let stop: AbortController

  const start = () => {
    stop?.abort()
    stop = new AbortController()
    const listen = window.addEventListener.bind(window)
    vi.stubGlobal('addEventListener', (type: string, listener: EventListener, capture: boolean) => listen(type, listener, { capture, signal: stop.signal }))
    vi.stubGlobal('location', { ...window.location, reload, href: window.location.href, origin: window.location.origin })
    new Function(scriptLoadScript)()
  }
  beforeEach(start)
  afterEach(() => {
    stop.abort()
    vi.unstubAllGlobals()
    reload.mockReset()
    sessionStorage.clear()
    delete document.documentElement.dataset.scriptReload
    document.body.replaceChildren()
  })

  const fail = (src: string) => {
    const script = document.createElement('script')
    document.body.append(script)
    Object.defineProperty(script, 'src', { value: src })
    script.dispatchEvent(new Event('error'))
  }
  const chunk = `${window.location.origin}/_next/static/chunks/abc.js`
  const alerts = () => document.querySelectorAll('[role=alert]')

  it('reloads the page once, however many scripts fail, and says nothing', () => {
    fail(chunk)
    fail(`${window.location.origin}/_next/static/chunks/def.js`)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(sessionStorage.getItem(scriptReloadKey)).not.toBeNull()
    expect('scriptReload' in document.documentElement.dataset).toBe(true)
    expect(alerts()).toHaveLength(0)
  })

  it('names the script on the second failure in a row and reloads only when asked', () => {
    fail(chunk)
    reload.mockReset()
    start()

    fail(chunk)
    expect(reload).not.toHaveBeenCalled()
    expect(alerts()[0].textContent).toContain('Cloudfield could not load this script')
    expect(alerts()[0].querySelector('code')!.textContent).toBe('/_next/static/chunks/abc.js')

    fail(`${window.location.origin}/_next/static/chunks/def.js`)
    expect(alerts()).toHaveLength(1)
    expect(alerts()[0].querySelector('code')!.textContent).toBe('/_next/static/chunks/def.js')

    alerts()[0].querySelector('button')!.click()
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it.each(['getItem', 'setItem'] as const)('names the script without reloading when session storage refuses %s', (method) => {
    vi.spyOn(Storage.prototype, method).mockImplementation(() => {
      throw new Error('denied')
    })
    fail(chunk)
    vi.restoreAllMocks()
    expect(reload).not.toHaveBeenCalled()
    expect(alerts()).toHaveLength(1)
  })

  it('names the script without reloading once the address has changed', () => {
    location.href = `${location.href}?route=settings`
    fail(chunk)
    expect(reload).not.toHaveBeenCalled()
    expect(sessionStorage.getItem(scriptReloadKey)).toBeNull()
    expect(alerts()).toHaveLength(1)
  })

  it.each([
    ['a handed link', { hash: '#join=link' }],
    ['a shared prompt', { search: '?new=1&prompt=text' }],
  ])('names the script without reloading while %s is in the address', (_, address) => {
    Object.assign(location, address)
    fail(chunk)
    expect(reload).not.toHaveBeenCalled()
    expect(sessionStorage.getItem(scriptReloadKey)).toBeNull()
    expect(alerts()).toHaveLength(1)
  })

  it('leaves a script that fails once the app has mounted to the view that asked for it', () => {
    const app = document.createElement('div')
    app.dataset.app = ''
    document.body.append(app)
    fail(chunk)
    expect(reload).not.toHaveBeenCalled()
    expect(alerts()).toHaveLength(0)
  })

  it('ignores a script that is not the dashboard\'s own', () => {
    fail(`${window.location.origin}/other.js?from=/_next/static/`)
    fail('https://example.test/_next/static/chunks/abc.js')
    expect(reload).not.toHaveBeenCalled()
    expect(alerts()).toHaveLength(0)
  })
})
