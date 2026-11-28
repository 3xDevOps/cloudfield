/**
 * Runs before the first-page scripts execute. A browser cancels a request in
 * flight when the device changes network, and a first-page script that does
 * not load leaves the splash up for ever. This names the script and offers
 * Reload; nothing reloads on its own, for the reason `lazy-chunk.tsx` does
 * not. The scripts above this one in the head start loading before it runs,
 * so it also reads the failures the browser has already recorded. `App`
 * removes the notice when it mounts: the framework fetches a script it asked
 * for itself a second time.
 */
export const scriptLoadScript = `(() => {
  const own = (src) => {
    const url = new URL(src, location.href)
    return url.origin === location.origin && url.pathname.startsWith('/_next/static/') ? url.pathname : ''
  }
  const show = (path) => {
    if (document.querySelector('[data-app], [data-script-error]')) return
    const box = document.createElement('div')
    box.dataset.scriptError = ''
    box.setAttribute('role', 'alert')
    box.style.cssText = 'position:fixed;inset:calc(50% + min(72px, 12vh) + 32px) 0 auto;display:grid;justify-items:center;gap:12px;padding:0 16px;text-align:center;font:14px/1.5 var(--font-sans);color:var(--text)'
    const text = document.createElement('p')
    text.style.cssText = 'margin:0;max-width:100%'
    text.textContent = 'Cloudfield could not load this script, so the dashboard cannot start:'
    const code = document.createElement('code')
    code.style.cssText = 'display:block;margin-top:4px;font:13px/1.5 var(--font-code);color:var(--state-failed);white-space:nowrap;overflow-x:auto'
    code.textContent = path
    text.append(code)
    const reload = document.createElement('button')
    reload.type = 'button'
    reload.textContent = 'Reload'
    reload.style.cssText = 'min-height:44px;padding:0 16px;font:inherit;color:inherit;background:var(--raised);border:1px solid var(--seam);border-radius:6px;box-shadow:var(--button-shadow);cursor:pointer'
    reload.addEventListener('click', () => location.reload())
    box.append(text, reload)
    document.body.append(box)
  }
  const report = (src) => {
    const path = own(src)
    if (!path) return
    if (document.body) show(path)
    else addEventListener('DOMContentLoaded', () => show(path), { once: true })
  }
  addEventListener('error', (event) => {
    if (event.target instanceof HTMLScriptElement) report(event.target.src)
  }, true)
  for (const entry of performance.getEntriesByType('resource')) {
    if (entry.initiatorType === 'script' && entry.responseStatus === 0) report(entry.name)
  }
})()`
