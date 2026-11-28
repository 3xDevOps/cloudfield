import { afterEach, describe, expect, it, vi } from 'vitest'
import { scriptLoadScript } from '@/app/script-load-script'

describe('first-page script that does not load', () => {
  const reload = vi.fn()
  let stop: AbortController

  const start = (recorded: object[] = []) => {
    stop = new AbortController()
    const listen = window.addEventListener.bind(window)
    vi.stubGlobal('addEventListener', (type: string, listener: EventListener, capture: boolean) => listen(type, listener, { capture, signal: stop.signal }))
    vi.stubGlobal('location', { ...window.location, reload, href: window.location.href, origin: window.location.origin })
    vi.spyOn(performance, 'getEntriesByType').mockReturnValue(recorded as PerformanceEntryList)
    new Function(scriptLoadScript)()
  }
  afterEach(() => {
    stop.abort()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    reload.mockReset()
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

  it('names the script with a Reload button, once, and reloads only when asked', () => {
    start()
    fail(chunk)
    expect(alerts()[0].textContent).toContain('Cloudfield could not load this script')
    expect(alerts()[0].querySelector('code')!.textContent).toBe('/_next/static/chunks/abc.js')
    expect(reload).not.toHaveBeenCalled()

    fail(`${window.location.origin}/_next/static/chunks/def.js`)
    expect(alerts()).toHaveLength(1)

    alerts()[0].querySelector('button')!.click()
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('names a script that failed before it ran', () => {
    start([
      { initiatorType: 'script', name: `${window.location.origin}/_next/static/chunks/ok.js`, responseStatus: 200 },
      { initiatorType: 'link', name: `${window.location.origin}/_next/static/chunks/preload.js`, responseStatus: 0 },
      { initiatorType: 'script', name: chunk, responseStatus: 0 },
    ])
    expect(alerts()).toHaveLength(1)
    expect(alerts()[0].querySelector('code')!.textContent).toBe('/_next/static/chunks/abc.js')
  })

  it('leaves a script that fails once the app has mounted to the view that asked for it', () => {
    start()
    const app = document.createElement('div')
    app.dataset.app = ''
    document.body.append(app)
    fail(chunk)
    expect(alerts()).toHaveLength(0)
  })

  it('ignores a script that is not the dashboard\'s own', () => {
    start()
    fail('https://example.test/other.js?from=/_next/static/')
    fail('https://example.test/_next/static/chunks/abc.js')
    expect(alerts()).toHaveLength(0)
  })
})
