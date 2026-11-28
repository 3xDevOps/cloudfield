/**
 * Runs before the first-page scripts. A browser cancels a request in flight
 * when the device changes network, and a first-page script that does not
 * load leaves the splash up for ever. This names the script and offers
 * Reload; nothing reloads on its own, for the reason `lazy-chunk.tsx`
 * does not. Once the app has mounted, a view's own script is that file's to
 * report.
 */
export const scriptLoadScript = `(() => {
  addEventListener('error', (event) => {
    const script = event.target
    if (!(script instanceof HTMLScriptElement) || !script.src.includes('/_next/static/')) return
    if (document.querySelector('[data-app], [data-script-error]')) return
    const box = document.createElement('div')
    box.dataset.scriptError = ''
    box.setAttribute('role', 'alert')
    box.style.cssText = 'position:fixed;inset:auto 0 12vh;display:grid;justify-items:center;gap:12px;padding:0 24px;text-align:center;font:14px/1.5 system-ui,sans-serif;color:var(--text)'
    const text = document.createElement('p')
    text.style.cssText = 'margin:0;max-width:40rem;overflow-wrap:anywhere'
    text.textContent = 'Cloudfield could not load ' + new URL(script.src).pathname + ', so the dashboard cannot start.'
    const reload = document.createElement('button')
    reload.type = 'button'
    reload.textContent = 'Reload'
    reload.style.cssText = 'font:inherit;color:inherit;background:transparent;border:1px solid currentColor;border-radius:6px;padding:6px 14px;cursor:pointer'
    reload.addEventListener('click', () => location.reload())
    box.append(text, reload)
    document.body.append(box)
  }, true)
})()`
