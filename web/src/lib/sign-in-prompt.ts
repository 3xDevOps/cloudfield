// Finds the sign-in page in an agent's sign-in output by the link's shape and
// host alone, never by the words around it: the URL `claude auth login` and
// `codex login --device-auth` print. A device code stays in the terminal,
// where a person reads and selects it.

const escapes = /\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b\[[0-?]*[ -/]*[@-~]|\x1b[@-Z\\-_]/g

export interface SignInPrompt {
  url?: string
  /** The URL came from a terminal link, which keeps it whole when the screen wraps it. */
  linked?: boolean
}

// The vendors' own sign-in hosts: a button opens only those.
const hosts: Record<string, string[]> = { claude: ['claude.com', 'claude.ai', 'anthropic.com'], codex: ['openai.com', 'chatgpt.com'] }

/** Whether Cloudfield knows any sign-in host of the agent's vendor. */
export function knowsSignInPages(agent: string): boolean {
  return agent in hosts
}

/** Whether `url` is an https page on one of the agent's vendor's sign-in hosts, the only links a sign-in opens. */
export function vendorURL(url: string, agent: string): boolean {
  const parsed = URL.canParse(url) ? new URL(url) : null
  const host = parsed?.protocol === 'https:' ? parsed.hostname : ''
  return host !== '' && (hosts[agent] ?? []).some((h) => host === h || host.endsWith(`.${h}`))
}

/** The parts of an xterm buffer the screen reader needs. */
export interface ScreenBuffer {
  length: number
  baseY: number
  cursorY: number
  getLine(y: number): { isWrapped: boolean; translateToString(trimRight?: boolean): string } | undefined
}

/**
 * The newest vendor sign-in URL on a terminal screen, with soft-wrapped rows
 * joined. A replay drops link targets, so a URL the CLI itself broke across
 * lines looks like one ending at the right edge: that one, and one the
 * cursor still sits after, are not read.
 */
export function readScreenURL(buffer: ScreenBuffer, cols: number, agent: string): string | undefined {
  const cursor = buffer.baseY + buffer.cursorY
  let found: string | undefined
  for (let y = 0; y < buffer.length; y++) {
    let text = ''
    let last = y
    for (; ; last++) {
      const row = buffer.getLine(last)
      const wraps = buffer.getLine(last + 1)?.isWrapped === true
      text += row?.translateToString(!wraps) ?? ''
      if (!wraps) break
    }
    const edge = (buffer.getLine(last)?.translateToString(true).length ?? 0) >= cols
    for (const match of text.matchAll(/https:\/\/\S+/g)) {
      const ends = match.index + match[0].length === text.length
      if (ends && (edge || last === cursor)) continue
      if (vendorURL(match[0], agent)) found = match[0]
    }
    y = last
  }
  return found
}

/** The last line the sign-in printed, without escapes. */
export function lastLine(output: string): string {
  return output.replace(escapes, '').split(/\r?\n|\r/).map((line) => line.trim()).filter(Boolean).at(-1) ?? ''
}

export function readSignInPrompt(output: string, agent: string): SignInPrompt {
  const text = output.replace(escapes, '')
  // A link's target survives the CLI wrapping its text. A URL is whole only
  // once something follows it; output arrives in chunks. The last one wins,
  // since a retried sign-in prints a new one.
  const links = [...output.matchAll(/\x1b\]8;[^;\x07\x1b]*;(https:\/\/[^\x07\x1b]+)(?:\x07|\x1b\\)/g)].map((m) => m[1]!)
  const plain = [...text.matchAll(/https:\/\/\S+(?=\s)/g)].map((m) => m[0])
  const url = (links.length ? links : plain).filter((u) => vendorURL(u, agent)).at(-1)
  return links.length > 0 && url !== undefined ? { url, linked: true } : { url }
}
