// Holds a page's live events at the first step of a session's end, or of
// the release of its sandbox, which takes the same steps. A real end saves
// the work and removes the sandbox in a second or two, faster than
// a test can look at the step it shows meanwhile, so what the server sends
// after that step reaches the page only when the test releases it, in order.

import type { Page } from '@playwright/test'

/** Installed before the page loads, since the page opens its event socket there; returns the release. */
export async function holdEnd(page: Page): Promise<() => void> {
  const held: (string | Buffer)[] = []
  let started = false
  let released = false
  let toPage: ((message: string | Buffer) => void) | undefined
  await page.routeWebSocket(/\/ws\/events/, (ws) => {
    const server = ws.connectToServer()
    toPage = (message) => ws.send(message)
    server.onMessage((message) => {
      if (started && !released) {
        held.push(message)
        return
      }
      ws.send(message)
      started ||= ending(message)
    })
    ws.onMessage((message) => server.send(message))
  })
  return () => {
    released = true
    for (const message of held.splice(0)) toPage?.(message)
  }
}

function ending(message: string | Buffer): boolean {
  try {
    const event = JSON.parse(message.toString()) as { type?: string; payload?: { sandbox?: { state?: string } } }
    return event.type === 'run.sleep' && ['ending', 'releasing'].includes(event.payload?.sandbox?.state ?? '')
  } catch {
    return false
  }
}
