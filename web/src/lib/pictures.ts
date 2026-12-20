import { useEffect, useSyncExternalStore } from 'react'
import { api } from '@/lib/api'
import { useStore } from '@/store'

type Kind = 'member' | 'workspace'
type Held = { version: string; url?: string }

const reads: Record<Kind, (id: string) => Promise<Blob>> = {
  member: (id) => api.memberPicture(id),
  workspace: (id) => api.workspaceIcon(id),
}

// One read per member or workspace and version for the whole app. A failed read stays failed until the version
// changes, so a picture nobody may see is never asked for again.
const held = new Map<string, Held>()
const listeners = new Set<() => void>()
const notify = () => listeners.forEach((listener) => listener())

function drop(key: string) {
  const url = held.get(key)?.url
  if (url) URL.revokeObjectURL(url)
  held.delete(key)
}

function load(kind: Kind, id: string, version: string) {
  const key = `${kind}/${id}`
  if (held.get(key)?.version === version) return
  drop(key)
  const entry: Held = { version }
  held.set(key, entry)
  reads[kind](id).then((blob) => {
    if (held.get(key) !== entry) return
    entry.url = URL.createObjectURL(blob)
    notify()
  }, () => undefined)
}

useStore.subscribe((state, previous) => {
  if (state.identityKey === previous.identityKey) return
  for (const key of [...held.keys()]) drop(key)
  notify()
})

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

/**
 * A member's picture or a workspace's icon at `version`, as an object URL: undefined without a version, while it
 * loads and once it failed. Call `failed` when the image does not decode, so nothing tries it again.
 */
export function usePicture(kind: Kind, id = '', version = ''): { url?: string; failed: () => void } {
  const key = `${kind}/${id}`
  useEffect(() => {
    if (id && version) load(kind, id, version)
  }, [kind, id, version])
  const url = useSyncExternalStore(subscribe, () => (version && held.get(key)?.version === version ? held.get(key)?.url : undefined), () => undefined)
  return {
    url,
    failed: () => {
      const entry = held.get(key)
      if (!entry?.url || entry.version !== version) return
      URL.revokeObjectURL(entry.url)
      entry.url = undefined
      notify()
    },
  }
}
