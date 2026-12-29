export type Choice = { provider: 'local' } | { provider: 'deepgram'; terms: number | null }
export const hostedTerms = 2
export const storageWarning = 'Your browser couldn’t confirm the save. This choice applies only in this tab. Another tab can change it. An earlier choice may return after reload. Check that site storage is allowed and has space.'
export const localChoiceWarning = storageWarning + ' Review Dictation options before recording.'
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

export function saveChoice(identity: string, choice: Choice | null, version?: string) {
  const key = choiceKey(identity)
  try {
    if (choice) localStorage.setItem(key, JSON.stringify(version ? { ...choice, version } : choice))
    else localStorage.removeItem(key)
    page.delete(identity)
  } catch {
    if (choice?.provider === 'local') {
      try {
        const stored = JSON.parse(localStorage.getItem(key) ?? 'null')
        if (stored?.provider === 'deepgram') localStorage.removeItem(key)
      } catch {
        // The page choice still applies when storage is unavailable.
      }
    }
    // A page alone cannot establish a current destination preference.
    if (choice?.provider === 'deepgram') page.set(identity, askAgain)
    else page.set(identity, choice)
  }
  notify(key)
}

function notify(key: string) {
  window.dispatchEvent(new CustomEvent(choiceChanged, { detail: key }))
}

const withdrawalKey = (identity: string) => 'cloudfield.dictation-withdrawal.' + identity
const localHintKey = (identity: string) => 'cloudfield.dictation-local.' + identity
const pending = new Map<string, {
  version: string
  previous: string | null | undefined
  retry?: { scope: string; record: string | null }
}>()

function freshVersion(local: boolean) {
  const random = crypto.getRandomValues(new Uint8Array(16))
  return (local ? 'local:' : 'reset:') + Array.from(random, n => n.toString(16).padStart(2, '0')).join('')
}

export function watchChoice(identity: string, scope: string | null, refresh: (external: boolean) => void) {
  const relevant = (key: string | null) => key === null || key === withdrawalKey(identity) ||
    (!scope && key === localHintKey(identity)) || key === choiceKey(scope ?? identity)
  const storage = (event: StorageEvent) => {
    if (!relevant(event.key)) return
    if (!event.key || event.key === choiceKey(identity)) page.delete(identity)
    if (scope && (!event.key || event.key === choiceKey(scope))) page.delete(scope)
    refresh(true)
  }
  const changed = (event: Event) => {
    if (relevant((event as CustomEvent<string>).detail)) refresh(false)
  }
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

const askAgain = { provider: 'deepgram', terms: null } as const

function currentVersion(identity: string) {
  const fallback = pending.get(identity)
  if (fallback) return fallback.version
  return storedVersion(identity)
}

function storedVersion(identity: string) {
  const version = localStorage.getItem(withdrawalKey(identity))
  if (version !== null && !/^(local|reset):[a-f0-9]{32}$/.test(version)) throw new Error('Unknown preference version')
  return version ?? undefined
}

export function selectedChoice(identity: string | null, scope: string | null, localOnly = false): Choice | null {
  if (!identity || (scope !== null && !matchesIdentity(identity, scope))) return null
  if (scope && page.has(scope)) return page.get(scope) ?? null
  if (pending.has(identity) && !scope) return pending.get(identity)?.version.startsWith('local:') ? { provider: 'local' } : null
  try {
    const version = currentVersion(identity)
    const fallback = version?.startsWith('local:') ? { provider: 'local' } as const : null
    if (scope) {
      const raw = localStorage.getItem(choiceKey(scope))
      if (raw === 'null') return null
      const value = JSON.parse(raw ?? 'null')
      if (value?.provider === 'local') return { provider: 'local' }
      if (value?.provider === 'deepgram') {
        if (value.version !== version && !(version === undefined && value.version === 'initial')) return version ? fallback : askAgain
        return { provider: 'deepgram', terms: Number.isSafeInteger(value.terms) ? value.terms : null }
      }
    }
    if (!scope) {
      const last = JSON.parse(localStorage.getItem(localHintKey(identity)) ?? 'null')
      if (last && last.version === version && typeof last.scope === 'string' &&
        matchesIdentity(identity, last.scope) && readChoice(last.scope)?.provider === 'local') return { provider: 'local' }
    }
    const hint = JSON.parse(localStorage.getItem(choiceKey(identity)) ?? 'null')
    if (hint?.provider === 'deepgram' && hint.version === version) return askAgain
    if (version) return fallback
    const legacy = readChoice(identity)
    return legacy?.provider === 'deepgram' ? askAgain : legacy
  } catch {
    if (pending.has(identity)) return pending.get(identity)?.version.startsWith('local:') ? { provider: 'local' } : null
    if (localOnly && readChoice(scope ?? identity)?.provider !== 'deepgram' &&
      (!scope || readChoice(identity)?.provider !== 'deepgram')) return null
    return askAgain
  }
}

// A hint can select Local while the destination is unavailable. It cannot grant hosted use.
function rememberLocal(identity: string, scope: string | null) {
  const key = localHintKey(identity)
  try {
    if (scope) localStorage.setItem(key, JSON.stringify({ scope, version: currentVersion(identity) }))
    else localStorage.removeItem(key)
  } catch {
    return
  }
  notify(key)
}

function snapshot(key: string) {
  try {
    return localStorage.getItem(key)
  } catch {
    return undefined
  }
}

function removeOlderHosted(key: string, before: string | null | undefined) {
  const current = snapshot(key)
  if (current !== undefined && before !== undefined && current !== before) return
  const record = current === undefined ? before : current
  try {
    if (record === undefined || JSON.parse(record ?? 'null')?.provider === 'deepgram') localStorage.removeItem(key)
  } catch {
    // The page choice still applies.
  }
}

function destinations(identity: string) {
  const records = new Map<string, string | null | undefined>()
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i)
      if (key?.startsWith(choiceKey('')) && matchesIdentity(identity, key.slice(choiceKey('').length))) {
        records.set(key, snapshot(key))
      }
    }
  } catch {
    // Storage may allow access to only some keys.
  }
  return records
}

export type UnsavedChoice = 'local' | 'reset' | 'unidentified' | null

export function unsavedChoice(identity: string | null, scope: string | null): UnsavedChoice {
  if (!identity || (scope !== null && !matchesIdentity(identity, scope))) return null
  if (scope && page.has(scope)) {
    const choice = page.get(scope)
    if (choice?.provider !== 'deepgram') return choice ? 'local' : 'reset'
  }
  const withdrawal = pending.get(identity)
  if (!scope && !withdrawal) {
    for (const [server, choice] of page) {
      if (choice?.provider !== 'deepgram' && matchesIdentity(identity, server)) return 'unidentified'
    }
  }
  if (withdrawal && scope) {
    // A saved Local or reset already takes precedence here. Keep warning on
    // other servers whose earlier choices could still return after reload.
    const record = snapshot(choiceKey(scope))
    if (record === 'null' || (record && readChoice(scope)?.provider === 'local')) return null
  }
  return withdrawal ? (withdrawal.version.startsWith('local:') ? 'local' : 'reset') : null
}

export function selectChoice(identity: string, scope: string | null, choice: Choice | null): boolean {
  if (!identity || (scope !== null && !matchesIdentity(identity, scope))) return false
  if (choice !== null && choice?.provider !== 'local' && choice?.provider !== 'deepgram') return false
  if (!scope) {
    if (choice?.provider === 'deepgram') return false
    const version = freshVersion(!!choice)
    const records = destinations(identity)
    const key = withdrawalKey(identity)
    const before = snapshot(key)
    try {
      localStorage.setItem(key, version)
    } catch {
      // Check for a concurrent withdrawal before removing older grants.
    }
    const current = snapshot(key)
    const saved = current === version
    if (saved) {
      pending.delete(identity)
      for (const [server, prior] of page) {
        if (prior?.provider !== 'deepgram' && matchesIdentity(identity, server)) page.delete(server)
      }
    } else {
      pending.set(identity, { version, previous: before === undefined ? null : before ?? undefined })
      if (current == null || before === undefined || current === before) {
        for (const [record, value] of records) removeOlderHosted(record, value)
      }
    }
    rememberLocal(identity, null)
    saveChoice(identity, choice)
    notify(key)
    return saved
  }
  if (choice?.provider !== 'deepgram') {
    const key = choiceKey(scope)
    const before = snapshot(key)
    const record = JSON.stringify(choice)
    let saved = false
    try {
      localStorage.setItem(key, record)
      saved = localStorage.getItem(key) === record
    } catch {
      // A failed write and a write that was ignored need the same fallback.
    }
    if (!saved) removeOlderHosted(key, before)
    try {
      storedVersion(identity)
    } catch {
      saved = false
    }
    if (saved) page.delete(scope)
    else page.set(scope, choice)
    notify(key)
    rememberLocal(identity, choice ? scope : null)
    return saved
  }
  if (choice.terms !== hostedTerms) return false
  const key = choiceKey(scope)
  const withdrawal = pending.get(identity)
  let written = false
  try {
    const before = localStorage.getItem(key)
    let version = storedVersion(identity)
    if (withdrawal) {
      // Keep masking old grants until a separate confirmation sees the same state.
      const retry = withdrawal.retry
      if (version !== withdrawal.previous || (retry && (retry.scope !== scope || retry.record !== before))) {
        withdrawal.previous = version
        withdrawal.retry = { scope, record: before }
        return false
      }
      const fallback = retry && version ? version : withdrawal.version
      version = freshVersion(fallback.startsWith('local:'))
      localStorage.setItem(withdrawalKey(identity), version)
      withdrawal.previous = version
      if (storedVersion(identity) !== version || pending.get(identity) !== withdrawal) return false
      pending.delete(identity)
      notify(withdrawalKey(identity))
    }
    saveChoice(identity, askAgain, version)
    if (storedVersion(identity) !== version || localStorage.getItem(key) !== before) return false
    const record = JSON.stringify({ ...choice, version: version ?? 'initial' })
    localStorage.setItem(key, record)
    written = true
    if (localStorage.getItem(key) !== record || storedVersion(identity) !== version || pending.has(identity)) return false
    page.delete(scope)
    notify(key)
    const saved = selectedChoice(identity, scope)
    if (saved?.provider !== 'deepgram' || saved.terms !== hostedTerms) return false
    rememberLocal(identity, null)
    return true
  } catch {
    if (written && !page.has(scope)) {
      page.set(scope, askAgain)
      notify(key)
    }
    return false
  }
}
