const linkSecret = /^[a-z2-7]{16}$/
const serverId = /^[a-z2-7]{26}$/
const invitationId = /^[a-z0-9-]{1,64}$/
const dnsLabel = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/
const linkSchemes = ['cloudfield:', 'aether:']

/** Reads a claim code from a bare code or a pasted claim link,
 * `cloudfield://claim?edge=<relay origin>&server=<server id>#<secret>`, also
 * spelled `aether://`, which also names the edge to claim through, as edgeproto.ParseClaimCode and
 * edgeproto.ParseClaimLink do. Null when the text is neither, so nothing
 * unchecked reaches a shell command. */
export function parseClaim(input: string): { code: string; edge?: string } | null {
  const text = input.trim()
  let url: URL
  try {
    url = new URL(text)
  } catch {
    const code = claimCode(text)
    return code ? { code } : null
  }
  const code = claimCode(`${url.searchParams.get('server') ?? ''}-${url.hash.slice(1)}`)
  const edge = origin(url.searchParams.get('edge') ?? '')
  return deepLink(url, 'claim', 2) && code && edge ? { code, edge } : null
}

function claimCode(text: string): string | null {
  const code = text.trim().toLowerCase()
  const [server, secret] = code.split('-')
  return code.length === 43 && serverId.test(server) && linkSecret.test(secret) ? code : null
}

/** Reads the edge, ids and secret a join link names, as
 * edgeproto.ParseJoinLink does:
 * `<https or loopback http>://<edge host>/join/<server id>/<invitation id>#<secret>` or
 * `cloudfield://join?edge=<relay origin>&server=<server id>&invitation=<invitation id>#<secret>`,
 * also spelled `aether://`.
 * Null when the text is neither, so nothing unchecked reaches a shell command. */
export function parseJoin(input: string): { edge: string; server: string; invitation: string; secret: string } | null {
  const text = input.trim()
  let url: URL
  try {
    url = new URL(text)
  } catch {
    return null
  }
  let parts: string[]
  // From the text, as URL resolves dot segments and drops an explicit :443,
  // which edgeproto does not.
  const page = /^(https?:\/\/[^/?#]*)\/join\/([^/?#]*)\/([^/?#]*)#/.exec(url.protocol + text.slice(url.protocol.length))
  if (page) parts = page.slice(1)
  else if (deepLink(url, 'join', 3)) parts = ['edge', 'server', 'invitation'].map((key) => url.searchParams.get(key) ?? '')
  else return null
  const [named, server, invitation] = parts
  const edge = origin(named)
  const secret = url.hash.slice(1)
  return edge && serverId.test(server) && invitationId.test(invitation) && linkSecret.test(secret)
    ? { edge, server, invitation, secret }
    : null
}

/** Whether url is cloudfield://<host> or aether://<host> with no user or path and exactly keys
 * distinct query parameters. */
function deepLink(url: URL, host: string, keys: number): boolean {
  return linkSchemes.includes(url.protocol) && url.host === host && !url.username && !url.password &&
    (url.pathname === '' || url.pathname === '/') && new Set(url.searchParams.keys()).size === keys
}

/** edge as edgeproto.Origin canonicalizes it, scheme://host[:port] in lower
 * case, or null where Origin refuses it: https, or http for a loopback
 * host, and a DNS name or IP address with a port from 1 to 65535. */
function origin(edge: string): string | null {
  const m = /^(https?:\/\/)(\[[0-9a-f:.]+\]|[a-z0-9.-]+)(:\d+)?\/?$/.exec(edge.toLowerCase())
  if (!m || !URL.canParse(edge)) return null
  const [, scheme, host, port = ''] = m
  if (!host.startsWith('[') && (host.length > 253 || !host.split('.').every((label) => dnsLabel.test(label)))) return null
  if ((port && !Number(port.slice(1))) || (scheme === 'http://' && !loopback(host))) return null
  return scheme + host + port
}

/** localhost, 127.0.0.0/8, or ::1, also IPv4-mapped, as URL serializes them. */
function loopback(hostname: string): boolean {
  return hostname === 'localhost' || hostname === '[::1]' || /^127\.\d+\.\d+\.\d+$/.test(hostname) ||
    /^\[::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}\]$/.test(hostname)
}
