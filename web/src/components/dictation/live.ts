import { base64, joined, pcm16, speechRate } from '@/components/dictation/wav'
import { api, type DictationStreamParams, type DictationStreamResult } from '@/lib/api'
import { hostedTerms } from './choice'

const interval = 1000
const minSamples = speechRate / 4
// 44000 bytes of PCM keep the request line under the server's 64 KiB frame.
const maxSamples = 22_000

export interface LiveDictation {
  readonly confirmed: string
  /** Sends the audio left, the last request `final`; resolves to the committed text, or to null when a request failed or it was cancelled. */
  finish: () => Promise<string | null>
  /** Requests hosted cancellation immediately. Local cancellation waits for pending audio. */
  cancel: () => void
}

function spoken({ committed, tentative }: DictationStreamResult): string {
  return [committed.trim(), tentative.trim()].filter(Boolean).join(' ')
}

/** Streams one recording to `dictation.stream` about once a second, one request at a time, and reports the text so far after each answer. */
export function startLive({ expected_server_id, expected_member_id, allowed = () => true, sameIdentity = () => true, canCancel = sameIdentity, watchCancel, take, provider, terms_version, hints, onText, onFail }: {
  allowed?: () => boolean
  sameIdentity?: () => boolean
  canCancel?: () => boolean
  watchCancel?: (check: () => void) => () => void
  /** The samples at `speechRate` recorded since the last take. */
  take: () => Float32Array
  onText: (text: string) => void
  onFail: (err: unknown, committed: string) => void
} & ({ provider: 'deepgram'; terms_version: number; expected_server_id: string; expected_member_id: string; hints?: never } | { provider?: never; expected_server_id?: never; expected_member_id?: never; terms_version?: never; hints: string[] })): LiveDictation {
  if (provider && (!expected_server_id?.trim() || !expected_member_id?.trim() || terms_version !== hostedTerms)) throw new Error('Your dictation choice changed.')
  const session = crypto.randomUUID()
  const target = provider ? { session, provider, terms_version, expected_server_id, expected_member_id } : { session }
  let opening: Promise<DictationStreamResult> | undefined
  let committed = ''
  let seq = 0
  let held: Float32Array = new Float32Array(0)
  let finishing = false
  let cancelled = false
  let wake = () => {}

  const send = (params: Omit<DictationStreamParams, 'session' | 'seq' | 'provider' | 'terms_version'>) => api.dictationStream({ ...target, seq: seq++, ...params })

  const flush = async (final: boolean): Promise<DictationStreamResult | null> => {
    const audio = held
    held = new Float32Array(0)
    const count = Math.max(1, Math.ceil(audio.length / maxSamples))
    const size = Math.ceil(audio.length / count)
    let answer: DictationStreamResult | null = null
    for (let i = 0; i < count && !cancelled; i++) {
      const piece = audio.subarray(i * size, (i + 1) * size)
      const params: Parameters<typeof send>[0] = piece.length > 0 ? { audio_base64: base64(pcm16(piece)) } : {}
      if (i < count - 1) params.more = true
      else if (final) params.final = true
      if (!allowed() || (provider && !sameIdentity())) return null
      answer = await send(params)
      if (provider && (cancelled || !sameIdentity() || !allowed())) return null
      if (answer.committed.trim()) committed = answer.committed.trim()
    }
    return cancelled ? null : answer
  }

  const done = (async (): Promise<string | null> => {
    try {
      let due = Date.now()
      if (!allowed() || (provider && !sameIdentity())) return null
      opening = send(hints ? { hints } : {})
      try {
        await opening
      } finally {
        opening = undefined
      }
      for (;;) {
        due = Math.max(due + interval, Date.now())
        if (!finishing && !cancelled) {
          await new Promise<void>((resolve) => {
            wake = resolve
            setTimeout(resolve, due - Date.now())
          })
        }
        if (cancelled) return null
        const final = finishing
        held = joined(held, take())
        if (!final && held.length < minSamples) continue
        const answer = await flush(final)
        if (!answer || (provider && cancelled)) return null
        if (final) return provider ? committed : answer.committed.trim()
        onText(spoken(answer))
      }
    } catch (err) {
      if (!cancelled) onFail(err, committed)
      return null
    }
  })()

  return {
    get confirmed() { return committed },
    finish: () => {
      finishing = true
      wake()
      return done
    },
    cancel: () => {
      if (cancelled) return
      cancelled = true
      wake()
      const discard = async () => {
        if (!provider) {
          await done
          if (sameIdentity()) await send({ cancel: true })
          return
        }
        if (!canCancel()) return
        const pending = opening
        const packet = { ...target, seq, cancel: true }
        let current = true
        const unsubscribe = pending && watchCancel?.(() => { current &&= canCancel() })
        try {
          await api.dictationStream(packet)
        } catch {
          if (!pending) return
          await pending
          if (current && canCancel()) await api.dictationStream(packet)
        } finally {
          unsubscribe?.()
        }
      }
      void discard().catch(() => {})
    },
  }
}
