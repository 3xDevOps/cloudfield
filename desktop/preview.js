'use strict'

const { PreviewPage, PreviewError, check } = require('./preview-page')

const localHosts = new Set(['127.0.0.1', 'localhost', '0.0.0.0', '[::1]'])
const port = (url) => Number(url.port || (['https:', 'wss:'].includes(url.protocol) ? 443 : 80))
const validPort = (n) => Number.isInteger(n) && n > 0 && n <= 65535

async function forwards(gateway) {
  const url = new URL(gateway)
  const response = await fetch(new URL('/local/v1/forward.status', url), {
    method: 'POST', redirect: 'error', body: '{}', signal: AbortSignal.timeout(3000),
    headers: { 'content-type': 'application/json', authorization: `Bearer ${url.searchParams.get('token')}` },
  })
  check(response.ok, 'Cannot read forwarded sites', 'unavailable')
  return (await response.json()).forwards
}

// One ephemeral Chromium session per lease, shared only by that lease's pages.
// Validate every request, including redirects and WebSockets: a listener can
// disappear and its loopback address can be reused by a different program.
class Partition {
  constructor(id, ses, gateway, status) {
    this.id = id
    this.gateway = gateway()
    const gatewayPort = port(new URL(this.gateway))
    this.pages = new Map()
    this.sites = []
    const refresh = async () => {
      check(this.gateway === gateway(), 'Preview gateway changed', 'unavailable')
      const entries = await status(this.gateway)
      check(this.gateway === gateway() && this.pages.size, 'Preview closed', 'unavailable')
      this.sites = entries.filter((entry) => entry.target === `run:${this.run}` &&
        ['http', 'https'].includes(entry.scheme) && validPort(entry.port) && validPort(entry.local_port) &&
        entry.local_port !== gatewayPort)
    }
    this.refresh = () => this.pending ??= refresh().finally(() => { this.pending = null })
    ses.setPermissionCheckHandler(() => false)
    ses.setPermissionRequestHandler((_contents, _permission, reply) => reply(false))
    ses.setDevicePermissionHandler(() => false)
    ses.on('will-download', (event) => event.preventDefault())
    ses.webRequest.onBeforeRequest((details, reply) => {
      const page = this.pages.get(details.webContentsId)
      if (details.url === 'about:blank') return reply({ cancel: false })
      if (!page?.id || !this.site(details.url)) return reply({ cancel: true })
      this.refresh().then(() => reply({ cancel: !this.site(details.url) || !this.pages.has(details.webContentsId) }),
        () => reply({ cancel: true }))
    })
    ses.webRequest.onHeadersReceived(({ responseHeaders, resourceType }, reply) => {
      const headers = responseHeaders || {}
      for (const name of Object.keys(headers)) {
        if (/^(alt-svc|nel|report-to|reporting-endpoints|x-dns-prefetch-control)$/i.test(name)) delete headers[name]
      }
      if (resourceType === 'mainFrame' || resourceType === 'subFrame') {
        const key = Object.keys(headers).find((name) => name.toLowerCase() === 'content-security-policy') || 'Content-Security-Policy'
        const sites = this.sites.map(({ scheme, local_port }) =>
          `${scheme}://127.0.0.1:${local_port} ${scheme === 'http' ? 'ws' : 'wss'}://127.0.0.1:${local_port}`)
        headers[key] = [...(headers[key] || []), `sandbox allow-forms allow-scripts allow-same-origin; object-src 'none'; worker-src 'none'; frame-src 'self'; connect-src 'self' ${sites.join(' ')}`]
        headers['X-DNS-Prefetch-Control'] = ['off']
      }
      reply({ responseHeaders: headers })
    })
    const log = (details) => {
      const failure = details.error === 'net::OK' ? undefined : details.error
      if (failure || details.statusCode >= 400) this.pages.get(details.webContentsId)?.log('network', {
        url: this.remote(details.url), method: details.method, status: details.statusCode, text: failure,
      })
    }
    ses.webRequest.onCompleted(log)
    ses.webRequest.onErrorOccurred(log)
  }

  site(address) {
    if (!URL.canParse(address)) return
    const url = new URL(address)
    if (url.hostname !== '127.0.0.1' || url.username || url.password) return
    return this.sites.find((site) => site.local_port === port(url) &&
      [site.scheme + ':', site.scheme === 'http' ? 'ws:' : 'wss:'].includes(url.protocol))
  }

  remote(address) {
    const site = this.site(address)
    if (!site) return address === 'about:blank' ? address : ''
    const url = new URL(address)
    url.hostname = 'localhost'
    url.port = String(site.port)
    return url.href.slice(0, 2048)
  }

  async local(address) {
    if (address === 'about:blank') return address
    check(typeof address === 'string' && address.length <= 8192 && URL.canParse(address), 'Invalid preview address')
    const url = new URL(address)
    check(localHosts.has(url.hostname) && ['http:', 'https:'].includes(url.protocol) && !url.username && !url.password,
      'Preview requires a forwarded HTTP(S) site in this session')
    await this.refresh()
    const site = this.sites.find((entry) => entry.port === port(url) && entry.scheme + ':' === url.protocol)
    check(site, 'Site is not forwarded for this session', 'unavailable')
    url.hostname = '127.0.0.1'
    url.port = String(site.local_port)
    return url.href
  }
}

function previews(session, gateway, inspector, status = forwards) {
  const guests = new Map()
  const partitions = new WeakMap()

  function install(host) {
    host.on('will-attach-webview', (event, prefs, params) => {
      const id = params.partition
      if (!gateway() || !host.getURL().startsWith(new URL(gateway()).origin + '/') ||
          params.src !== 'about:blank' || typeof id !== 'string' || !/^preview-[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(id) ||
          params.preload || params.webpreferences || params.httpreferrer || params.useragent || params.allowpopups || params.nodeintegration || params.disablewebsecurity) {
        return event.preventDefault()
      }
      // Build preferences from scratch, never merge webview attributes.
      for (const key of Object.keys(prefs)) delete prefs[key]
      Object.assign(prefs, {
        partition: id, sandbox: true, contextIsolation: true, webSecurity: true, nodeIntegration: false,
        nodeIntegrationInSubFrames: false, webviewTag: false, disablePopups: true, disableDialogs: true,
        devTools: false, plugins: false, navigateOnDragDrop: false, spellcheck: false, zoomFactor: 1,
      })
      const ses = session.fromPartition(id, { cache: false })
      if (!partitions.has(ses)) partitions.set(ses, new Partition(id, ses, gateway, status))
    })
    host.on('did-attach-webview', (_event, guest) => {
      const group = partitions.get(guest.session)
      if (!group || guest.hostWebContents !== host || group.pages.size >= 16) return guest.close()
      const id = guest.id
      const page = new PreviewPage(guest, group, inspector)
      guests.set(id, page)
      group.pages.set(id, page)
      const ses = guest.session
      guest.once('destroyed', () => {
        guests.delete(id)
        group.pages.delete(id)
        if (!group.pages.size) void ses.clearStorageData().catch((err) => console.error('Cannot clear preview storage:', err))
      })
    })
  }

  async function command(host, guestID, runID, request) {
    try {
      const page = guests.get(guestID)
      check(page && page.guest.hostWebContents === host && page.group.gateway === gateway() &&
        typeof runID === 'string' && runID.length && runID.length <= 256 && request?.session_id === page.group.id &&
        (!page.group.run || page.group.run === runID), 'Preview session changed', 'stale_target')
      if (!page.id) {
        check(request.operation === 'open' && request.page_revision === 1 && typeof request.page_id === 'string' &&
          request.page_id.length && request.page_id.length <= 256 && ![...page.group.pages.values()].some((p) => p.id === request.page_id),
          'Expected a new preview page')
        page.group.run = runID
        page.id = request.page_id
      } else {
        check(request.operation !== 'open' && request.page_id === page.id, 'Preview page changed', 'stale_target')
      }
      return await page.command(request)
    } catch (error) {
      return { error: error instanceof PreviewError ? { code: error.code, message: error.message } :
        { code: 'unavailable', message: 'Preview operation failed. Check the site and its port forward.' } }
    }
  }
  return { install, command }
}

module.exports = { previews }
