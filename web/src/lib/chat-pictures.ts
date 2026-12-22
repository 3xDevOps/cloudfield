import { useCallback, useSyncExternalStore, type RefObject } from 'react'
import { message } from '@/lib/format'
import { useStore } from '@/store'

export interface ChatPicture {
  url: string
  width: number
  height: number
}

type State = { picture?: ChatPicture; error?: string }
type Load = (signal: AbortSignal) => Promise<Blob | string>
type Place = RefObject<HTMLElement | null>

interface Read {
  key: string
  load: Load
  abort: AbortController
  state: State
  /** What to tell of a change, and where each shows the picture. */
  watchers: Map<() => void, Place>
}

// Browsers give a plain HTTP gateway six connections, which messages to the agent need too.
const atOnce = 4
// shortcut: counts pictures, not bytes, so 100 of the largest hold 800 MiB; weigh them if chats fill with pictures that size.
const kept = 100
const loading: State = {}

// The list unmounts a row that scrolls away and the server sends pictures as no-store, so without this every pass over
// a picture downloads it again. Least recently shown first.
const reads = new Map<string, Read>()
const waiting = new Set<Read>()
const running = new Set<Read>()

const reachOf = (s: ReturnType<typeof useStore.getState>) => `${s.identityKey}\n${s.reachChanges}\n${s.terminalCacheEpoch}`

function forget(read: Read) {
  if (read.state.picture) URL.revokeObjectURL(read.state.picture.url)
  if (reads.get(read.key) === read) reads.delete(read.key)
}

useStore.subscribe((state, previous) => {
  if (reachOf(state) !== reachOf(previous)) reads.forEach(forget)
})

/** Reads the picture's size too, so a row takes its final height in one step. */
function decode(url: string): Promise<ChatPicture> {
  return new Promise((resolve, reject) => {
    const image = new Image()
    image.onload = () => resolve({ url, width: image.naturalWidth, height: image.naturalHeight })
    image.onerror = () => {
      URL.revokeObjectURL(url)
      reject(new Error('The image could not be decoded.'))
    }
    image.src = url
  })
}

async function run(read: Read) {
  try {
    const source = await read.load(read.abort.signal)
    read.state = { picture: await decode(typeof source === 'string' ? source : URL.createObjectURL(source)) }
  } catch (error) {
    read.state = { error: message(error) }
  }
  if (reads.get(read.key) !== read || (read.state.error && read.watchers.size === 0)) forget(read)
  read.watchers.forEach((_, changed) => changed())
}

/** Twice the distance from the middle of the window to the nearest place that shows the picture. */
const away = (read: Read) => Math.min(...[...read.watchers.values()].map(({ current }) => {
  const box = current?.getBoundingClientRect()
  return box ? Math.abs(box.top + box.bottom - window.innerHeight) : Infinity
}))

/** Starts the pictures nearest the screen. One scrolled past is finished and kept unless its turn is needed. */
function next() {
  for (const read of waiting) {
    if (read.watchers.size > 0) continue
    waiting.delete(read)
    forget(read)
  }
  const distance = new Map([...waiting].map((read) => [read, away(read)]))
  for (const read of [...waiting].sort((a, b) => distance.get(a)! - distance.get(b)!)) {
    if (running.size === atOnce) {
      for (const passed of running) if (passed.watchers.size === 0) return passed.abort.abort()
      return
    }
    waiting.delete(read)
    running.add(read)
    void run(read).finally(() => {
      running.delete(read)
      next()
    })
  }
}

function queue(read: Read) {
  waiting.add(read)
  // Once every picture mounted together waits, so they are compared.
  queueMicrotask(next)
}

function watch(key: string, load: Load | undefined, place: Place, changed: () => void): () => void {
  let read = reads.get(key)
  if (!read || (read.abort.signal.aborted && !read.state.picture)) {
    if (!load) return () => {}
    read = { key, load, abort: new AbortController(), state: loading, watchers: new Map() }
    queue(read)
  }
  const { watchers } = read
  watchers.set(changed, place)
  reads.delete(key)
  reads.set(key, read)
  for (const old of reads.values()) {
    if (reads.size <= kept) break
    if (old.state.picture && old.watchers.size === 0) forget(old)
  }
  return () => {
    watchers.delete(changed)
    if (read.state.error && watchers.size === 0) forget(read)
  }
}

/**
 * A picture of a session's chat, kept after its row leaves the screen. `id` names the session, the message and the
 * picture: an agent often writes a new picture to the path of an earlier one. Without `load`, only one already kept.
 */
export function useChatPicture(id: unknown[], load: Load | undefined, place: Place): State & { retry: () => void } {
  const key = `${useStore(reachOf)}\n${JSON.stringify(id)}`
  const readable = load !== undefined
  const state = useSyncExternalStore(
    useCallback((changed) => watch(key, load, place, changed), [key, readable]),
    () => reads.get(key)?.state ?? loading,
  )
  return {
    ...state,
    retry: () => {
      const read = reads.get(key)
      if (!read?.state.error) return
      read.state = loading
      read.watchers.forEach((_, changed) => changed())
      queue(read)
    },
  }
}
