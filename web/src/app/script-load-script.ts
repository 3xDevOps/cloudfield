/**
 * The first thing in the head of the built `index.html` (`head-script.ts`
 * moves it there, ahead of the stylesheet and scripts Next writes before a
 * layout's own head). A browser cancels a request in flight when the device
 * changes network, and a script written in the page that does not load
 * leaves the splash up for ever. The page reloads itself once; `App` clears
 * the mark when it mounts, so a second failure in a row is named with a
 * Reload button and nothing loads a third time. The notice names the latest
 * failure, and `App` removes it: the framework fetches a script it asked for
 * itself a second time. Once the app has taken a handed link or a token out
 * of the address a reload would lose it, and the framework is running by
 * then and reports its own scripts, so this stands aside.
 */
export const scriptReloadKey = 'aether.script-reload'

export const scriptLoadScript = `(() => {
  const address = location.href
  let failed = ''
  let reloading = false
  const show = () => {
    if (document.querySelector('[data-app]')) return
    const shown = document.querySelector('[data-script-error] code')
    if (shown) {
      shown.textContent = failed
      return
    }
    const box = document.createElement('div')
    box.dataset.scriptError = ''
    box.setAttribute('role', 'alert')
    box.style.cssText = 'position:fixed;inset:min(calc(50% + min(72px, 12vh) + 32px), calc(100% - 140px)) 0 auto;display:grid;justify-items:center;gap:12px;padding:0 16px;text-align:center;font:14px/1.5 var(--font-sans);color:var(--text)'
    const text = document.createElement('p')
    text.style.cssText = 'margin:0;max-width:100%;text-wrap:balance'
    text.textContent = 'Cloudfield could not load this script, so the dashboard cannot start:'
    const code = document.createElement('code')
    code.style.cssText = 'display:block;margin-top:4px;font:13px/1.5 var(--font-code);color:var(--state-failed);white-space:nowrap;overflow-x:auto'
    code.textContent = failed
    text.append(code)
    const reload = document.createElement('button')
    reload.type = 'button'
    reload.textContent = 'Reload'
    reload.style.cssText = 'min-height:44px;padding:0 16px;font:inherit;color:inherit;background:var(--raised);border:1px solid var(--seam);border-radius:6px;box-shadow:var(--button-shadow);cursor:pointer'
    reload.addEventListener('click', () => location.reload())
    box.append(text, reload)
    document.body.append(box)
  }
  addEventListener('error', (event) => {
    if (!(event.target instanceof HTMLScriptElement)) return
    const url = new URL(event.target.src, location.href)
    if (url.origin !== location.origin || !url.pathname.startsWith('/_next/static/')) return
    if (reloading || location.href !== address || document.querySelector('[data-app]')) return
    try {
      if (sessionStorage.getItem('${scriptReloadKey}') === null) {
        sessionStorage.setItem('${scriptReloadKey}', '1')
        reloading = true
      }
    } catch {}
    if (reloading) return location.reload()
    failed = url.pathname
    if (document.body) show()
    else addEventListener('DOMContentLoaded', show, { once: true })
  }, true)
})()`
