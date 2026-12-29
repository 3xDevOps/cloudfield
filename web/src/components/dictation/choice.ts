export type Choice = { provider: 'local' } | { provider: 'deepgram'; terms: number }
export const hostedTerms = 1
export const disclosure = [
  'Hosted dictation sends your microphone audio outside your Cloudfield server.',
  'Your server sends the audio to the operator’s relay. The relay checks your numeric GitHub account ID and current membership, and counts your usage.',
  'The relay passes the audio and a fixed public glossary to Deepgram in the US. Cloudfield adds no workspace, repository or session names. Anything you say is in the audio.',
  'Canceling discards the text. It can’t recall audio already sent.',
]
export const guides = [
  ['How dictation handles data', 'dictation'],
  ['Deleting your data', 'deleting-your-data'],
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
    if (value?.provider === 'deepgram' && Number.isSafeInteger(value.terms)) {
      return { provider: 'deepgram', terms: value.terms }
    }
  } catch {
    // Missing access or invalid JSON grants no permission.
  }
  return null
}

export function saveChoice(identity: string, choice: Choice | null) {
  const key = choiceKey(identity)
  try {
    if (choice) localStorage.setItem(key, JSON.stringify(choice))
    else localStorage.removeItem(key)
    page.delete(identity)
  } catch {
    page.set(identity, choice)
  }
  window.dispatchEvent(new Event(choiceChanged))
}

export function watchChoice(identity: string, refresh: (external: boolean) => void) {
  const storage = (event: StorageEvent) => {
    if (event.key !== null && event.key !== choiceKey(identity)) return
    page.delete(identity)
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
