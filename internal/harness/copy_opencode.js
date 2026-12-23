// Lists the messages people sent in OpenCode conversation argv.at(-1), one JSON
// line, then reads the id of one and copies the conversation up to it. Runs in
// OpenCode's own binary (BUN_BE_BUN=1), against a server of its own.
const session = process.argv.at(-1)
const password = crypto.randomUUID()
const { BUN_BE_BUN, ...env } = process.env
process.env.NO_PROXY = process.env.no_proxy = '127.0.0.1' // fetch sends even loopback to a proxy the workspace sets
const version = Bun.spawnSync([process.execPath, '--version'], { env }).stdout.toString().trim()
const v2 = /(^|\s)v2\./.test(version)
if (!v2 && !/^1\./.test(version)) throw new Error('unsupported OpenCode version: ' + version)
// No plugins: they would run here too, and OpenCode 2's own fork-notice tells
// the model that the original conversation "may be active right now".
env.OPENCODE_PURE = '1'
if (v2) {
  const config = Bun.JSONC.parse(env.OPENCODE_CONFIG_CONTENT || '{}')
  env.OPENCODE_CONFIG_CONTENT = JSON.stringify({ ...config, plugins: [...(config.plugins ?? []), '-*'] })
}
// The shell stops the server when its stdin closes, which it does however this
// process ends.
const server = Bun.spawn(
  ['/bin/sh', '-c', '"$0" serve --hostname 127.0.0.1 --port 0 </dev/null & p=$!; exec >&- 2>/dev/null; read -r _; kill $p; { sleep 3; kill -9 $p; } & wait $p; kill $!', process.execPath],
  { env: { ...env, OPENCODE_SERVER_PASSWORD: password, OPENCODE_PASSWORD: password }, stdio: ['pipe', 'pipe', 'inherit'] },
)
let out = '', url
for await (const chunk of server.stdout) if ((url = (out += Buffer.from(chunk)).match(/listening on (http:\S+)\s/)?.[1])) break
if (!url) throw new Error('opencode serve did not start: ' + out)

const call = async (path, body) => {
  const res = await fetch(`${url}${v2 ? '/api' : ''}/session/${path}`, {
    method: body ? 'POST' : 'GET', body: body && JSON.stringify(body), signal: AbortSignal.timeout(30000),
    headers: { authorization: 'Basic ' + btoa('opencode:' + password), 'content-type': 'application/json' },
  })
  const text = await res.text()
  if (!res.ok) throw new Error(`HTTP ${res.status}: ${text}`)
  return JSON.parse(text)
}
const read = async (id) => {
  const all = []
  if (!v2) {
    let cost = 0
    for (const { info, parts } of await call(id + '/message')) {
      cost += info.cost ?? 0
      const own = parts.filter((part) => !part.synthetic)
      if (info.role !== 'user' || !own.length || own.some((part) => part.type === 'compaction' && part.auto)) continue
      const text = own.some((part) => part.type === 'compaction') ? '/compact' : own.filter((part) => part.type === 'text').map((part) => part.text).join('\n')
      all.push({ id: info.id, text })
    }
    return { messages: all, cost }
  }
  // OpenCode 2 keeps a prompt's blocks for the agent alone as a message of
  // their own, just before the prompt's.
  let context
  for (let query = 'order=asc'; query; ) {
    const { data, cursor } = await call(`${id}/message?limit=200&${query}`)
    for (const m of data) {
      if (m.type === 'user') all.push({ id: context ?? m.id, text: m.text })
      else if (m.type === 'compaction' && m.reason === 'manual') all.push({ id: m.id, text: '/compact' })
      context = m.type === 'synthetic' && m.description === 'ACP embedded context' ? m.id : undefined
    }
    query = cursor.next && 'cursor=' + encodeURIComponent(cursor.next)
  }
  return { messages: all } // a copy counts its cost from zero
}

console.log(JSON.stringify(await read(session)))
let chosen
for await (const line of console) { chosen = line.trim(); break }
if (chosen) {
  const made = await call(session + '/fork', v2 ? { before: chosen } : { messageID: chosen })
  const { id } = made.data ?? made
  console.log(JSON.stringify({ id, ...await read(id) }))
}
server.stdin.end()
await server.exited
process.exit(0)
