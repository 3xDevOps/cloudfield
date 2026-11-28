import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { scriptLoadScript } from '@/app/script-load-script'

describe('first-page script that does not load', () => {
  const reload = vi.fn()
  let stop: AbortController

  beforeEach(() => {
    stop = new AbortController()
    const listen = window.addEventListener.bind(window)
    vi.stubGlobal('addEventListener', (type: string, listener: EventListener, capture: boolean) => listen(type, listener, { capture, signal: stop.signal }))
    vi.stubGlobal('location', { ...window.location, reload, href: window.location.href })
    new Function(scriptLoadScript)()
  })
  afterEach(() => {
    stop.abort()
    vi.unstubAllGlobals()
    reload.mockReset()
    document.body.replaceChildren()
  })

  const fail = (src: string) => {
    const script = document.createElement('script')
    document.body.append(script)
    Object.defineProperty(script, 'src', { value: src })
    script.dispatchEvent(new Event('error'))
  }
  const chunk = 'http://127.0.0.1:1234/_next/static/chunks/abc.js'

  it('names the script with a Reload button, once, and reloads only when asked', () => {
    fail(chunk)
    const alert = document.querySelector('[role=alert]')!
    expect(alert.textContent).toContain('Cloudfield could not load /_next/static/chunks/abc.js')
    expect(reload).not.toHaveBeenCalled()

    fail('http://127.0.0.1:1234/_next/static/chunks/def.js')
    expect(document.querySelectorAll('[role=alert]')).toHaveLength(1)

    alert.querySelector('button')!.click()
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('leaves a script that fails once the app has mounted to the view that asked for it', () => {
    const app = document.createElement('div')
    app.dataset.app = ''
    document.body.append(app)
    fail(chunk)
    expect(document.querySelector('[role=alert]')).toBeNull()
  })

  it('ignores a script that is not the dashboard\'s own', () => {
    fail('https://example.test/other.js')
    expect(document.querySelector('[role=alert]')).toBeNull()
  })
})
