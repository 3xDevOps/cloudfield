export type Choice = { provider: 'local' } | { provider: 'deepgram'; terms: number | null }
export const hostedTerms = 2
export const disclosure = [
  'Hosted dictation sends your microphone audio outside your Cloudfield server.',
  'Your server sends the audio and a recording ID to the operator’s relay. The relay checks your numeric GitHub account ID and current membership, and counts your usage.',
  'The relay passes the audio and a fixed public glossary to Deepgram in the US. Cloudfield adds no workspace, repository or session names. Anything you say is in the audio.',
  'Usage is shared across your teams and devices. Hosted dictation stops at your account limit.',
  'Canceling a recording discards the text. It can’t recall audio already sent.',
  'Before recording, check with the server operator about retention, backups and how to request deletion of relay data.',
]
export const guides = [
  ['How dictation handles data', 'dictation'],
  ['Dictation retention and deletion', 'dictation-retention-and-deletion'],
] as const

export function providerFor(saved: Choice | null, local: boolean, hosted: boolean): Choice['provider'] | null {
  if (saved?.provider === 'deepgram') return hosted && saved.terms === hostedTerms ? 'deepgram' : null
  return local ? 'local' : null
}

// Each member and server has an independent write, including when two tabs save at once.
export const choiceKey = (identity: string) => 'cloudfield.dictation.' + identity
const page = new Map<string, Choice | null>()
const choiceChanged = 'cloudfield-dictation-choice'

export function readChoice(identity: string | null): Choice | null {
  if (!identity) return null
  if (page.has(identity)) return page.get(identity) ?? null
  try {
    const value = JSON.parse(localStorage.getItem(choiceKey(identity)) ?? 'null')
    if (value?.provider === 'local') return { provider: 'local' }
    if (value?.provider === 'deepgram') {
      return { provider: 'deepgram', terms: Number.isSafeInteger(value.terms) ? value.terms : null }
    }
  } catch {
    // Missing access or invalid JSON grants no permission.
  }
  return null
}

export function saveChoice(identity: string, choice: Choice | null, scoped = false) {
  const key = choiceKey(identity)
  try {
    if (choice || scoped) localStorage.setItem(key, JSON.stringify(choice))
    else localStorage.removeItem(key)
    page.delete(identity)
  } catch {
    if (choice?.provider === 'local' || (scoped && !choice)) {
      try {
        const stored = JSON.parse(localStorage.getItem(key) ?? 'null')
        if (stored?.provider === 'deepgram') localStorage.removeItem(key)
      } catch {
        // The page choice still applies when storage is unavailable.
      }
    }
    page.set(identity, choice)
  }
  window.dispatchEvent(new Event(choiceChanged))
}

export function watchChoice(identity: string, scope: string | null, refresh: (external: boolean) => void) {
  const storage = (event: StorageEvent) => {
    if (event.key !== null && event.key !== choiceKey(identity) && (!scope || event.key !== choiceKey(scope))) return
    if (!event.key || event.key === choiceKey(identity)) page.delete(identity)
    if (scope && (!event.key || event.key === choiceKey(scope))) page.delete(scope)
    refresh(true)
  }
  const changed = () => refresh(false)
  window.addEventListener('storage', storage)
  window.addEventListener(choiceChanged, changed)
  return () => {
    window.removeEventListener('storage', storage)
    window.removeEventListener(choiceChanged, changed)
  }
}

export function destination(identity: string | null, server?: string, member?: string) {
  if (!identity || typeof server !== 'string' || !server.trim() || typeof member !== 'string' || !member.trim()) return null
  return JSON.stringify([identity, server, member])
}

function matchesIdentity(identity: string, scope: string) {
  try {
    const pair = JSON.parse(scope)
    return Array.isArray(pair) && destination(identity, pair[1], pair[2]) === scope
  } catch {
    return false
  }
}

export function selectedChoice(identity: string | null, scope: string | null): Choice | null {
  if (!identity || (scope !== null && !matchesIdentity(identity, scope))) return null
  const selected = readChoice(scope)
  if (selected || (scope && page.has(scope))) return selected
  // A reset belongs to one destination, even if an older preference still exists.
  try {
    if (scope && localStorage.getItem(choiceKey(scope)) === 'null') return null
  } catch {
    // A page-only preference can still be available.
  }
  const legacy = readChoice(identity)
  return legacy?.provider === 'deepgram' ? { provider: 'deepgram', terms: null } : legacy
}

export function selectChoice(identity: string, scope: string | null, choice: Choice | null) {
  if (!identity || (scope !== null && !matchesIdentity(identity, scope))) return
  if (!scope && choice?.provider === 'deepgram') return
  // An unbound reader must ask again even when local is also available.
  if (scope && choice?.provider === 'deepgram' && readChoice(identity)?.provider !== 'deepgram') {
    saveChoice(identity, { provider: 'deepgram', terms: null })
  }
  saveChoice(scope ?? identity, choice, !!scope)
}
