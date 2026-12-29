import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import type * as React from 'react'
import { startCapture, type Capture } from '@/components/dictation/capture'
import { startLive, type LiveDictation } from '@/components/dictation/live'
import { setDictationState, useDictationState, type DictationState } from '@/components/dictation/state'
import { dictationHints, insertTranscript, withoutTranscript } from '@/components/dictation/text'
import { DictationVeil } from '@/components/dictation/veil'
import { base64, encodeWav, maxSeconds, resampler } from '@/components/dictation/wav'
import { ChevronDown, Mic, Square, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { hostedTerms, localChoiceWarning, providerFor, destination, selectedChoice, selectChoice, unsavedChoice, watchChoice } from './choice'
import { DictationOptions } from './options'
import { Spinner } from '@/components/ui/spinner'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore, type RootState } from '@/store'
import { capability } from '@/lib/capability'
import type { DictationProvider } from '@/store/ui'

/** A press held at least this long stops on release: hold-to-talk. Shorter is a tap that toggles. */
const holdMs = 300
const choiceError = "Your browser couldn't confirm your dictation choice. Check site storage and your current choice, then try again."
const meterMs = 1000 / 15
// The local gateway's bound on dictation.transcribe: the server's 3-minute dictation timeout plus 60 s.
const transcribeTimeout = 240_000
const meterBars = 7

type Phase =
  | { kind: 'idle' }
  | { kind: 'starting' }
  | { kind: 'recording'; since: number }
  | { kind: 'finishing' }
  | { kind: 'transcribing' }

const finishWord = 'Finish typing the current word to insert your dictation.'
const waiting = { starting: 'Starting mic…', finishing: 'Finishing…', transcribing: 'Transcribing…' }

/** The box's text with the words so far in place of the selection it had when recording started. */
type Live = { box: HTMLTextAreaElement; body: string; start: number; end: number }

function micError(err: unknown): { text: string; hint?: string } {
  if (!(err instanceof DOMException)) return { text: message(err) }
  const text = `Microphone: ${err.name}: ${err.message}`
  return err.name === 'NotAllowedError' ? { text, hint: "Allow the microphone for this site in your browser's settings, then press the mic again." } : { text }
}

function clock(ms: number): string {
  const seconds = Math.floor(ms / 1000)
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`
}

type DictationProps = {
  textarea: RefObject<HTMLTextAreaElement | null>
  onInsert: (next: string) => void
  /** An autosaving field can show provisional words separately from its draft. */
  onPreview?: (next: string, confirmedTask?: string) => void
  hostedPreview?: { isCurrent: () => boolean; show: (body?: string) => void; readDraft?: () => string | undefined }
  taskValue?: string
  hints?: string[]
  /** The idle mic's size, to match the tools beside it. */
  className?: string
}

function currentRead(state: RootState) {
  const ready = state.dictationReady
  if (!ready || !state.hydrated || state.connection !== 'live' || state.streamDead ||
      state.hydrationError || state.staleSince !== null || state.capabilities !== ready.caps ||
      state.identityKey !== ready.identity || state.info?.dictation_server_id !== ready.server ||
      state.info?.member?.id !== ready.member) return null
  return ready
}

/** Dictation inserts at the caret and never sends. A change of server or member ends any recording or open disclosure. */
export function DictationButton(props: DictationProps) {
  const info = useStore((s) => s.info)
  const identity = useStore((s) => s.identityKey)
  const caps = useStore((s) => s.capabilities)
  const ready = useStore(currentRead)
  return <Recorder key={identity} {...props} identity={identity} {...offers(info, identity, caps, ready)} />
}

function offers(info: RootState['info'], identity: string | null, caps: RootState['capabilities'], ready: RootState['dictationReady']) {
  const features = info?.features
  const versioned = features?.includes('dictation.deepgram.versioned')
  const cap = capability(caps)
  const clips = cap.hasMethod('dictation.transcribe')
  const streams = cap.hasMethod('dictation.stream')
  const scope = destination(identity, info?.dictation_server_id, info?.member?.id)
  const bound = !!caps && !!scope && !!ready &&
    (caps.gateway === 'server' || (caps.gateway === 'local' && caps.dictation_binding === true))
  const hosted = bound && !!versioned && info?.dictation_terms_version === hostedTerms && (streams || clips)
  const local = clips && !!features?.includes('dictation') && (features.includes('dictation.local') || (!versioned && !features.includes('dictation.deepgram')))
  return { ready, scope, hosted, local, streams, clips, localLive: !!features?.includes('dictation.live') }
}

function Recorder({ hostedPreview, taskValue, textarea, onInsert, onPreview, hints, className, identity, ready, scope, hosted, local, streams, localLive, clips }: DictationProps & ReturnType<typeof offers> & {
  identity: string | null
}) {
  const readSelection = () => ({
    saved: selectedChoice(identity, scope, local && !hosted),
    unsaved: unsavedChoice(identity, scope),
  })
  const [{ saved, unsaved }, setSelection] = useState(readSelection)
  const provider = providerFor(saved, local, hosted)
  const ask = !provider
  const [dialog, setDialog] = useState<'mic' | 'options' | null>(null)
  const { notice } = useDictationState(textarea)
  useEffect(() => {
    if (notice?.text === localChoiceWarning && (!unsaved || unsaved === 'reset')) setDictationState(textarea, { notice: null })
  }, [textarea, notice, unsaved])
  const opener = useRef<HTMLElement | null>(null)
  const pinned = useRef<{
    target: DictationProvider
    streaming: boolean
    ready: typeof ready
    scope: typeof scope
    choice: string
    member?: string
    server?: string
    fallback?: () => void
    confirmed?: string
    composedDraft?: string
    preliminary?: Live
    resume?: () => void
  } | null>(null)
  const [phase, setPhase] = useState<Phase>({ kind: 'idle' })
  const [status, setStatus] = useState('')
  const [meter, setMeter] = useState<{ elapsed: number; levels: number[] }>({ elapsed: 0, levels: [] })
  const [veil, setVeil] = useState<Live | null>(null)
  const capture = useRef<{ mic: Capture; provider: DictationProvider } | null>(null)
  const stream = useRef<LiveDictation | null>(null)
  const live = useRef<Live | null>(null)
  const request = useRef<AbortController | null>(null)
  const generation = useRef(0)
  const selection = useRef({ value: '', start: 0, end: 0 })
  const press = useRef<{ at: number; started: boolean; held: boolean } | null>(null)
  const mine = useRef<HTMLSpanElement>(null)
  const latest = useRef({ textarea, onInsert, onPreview, hints })
  latest.current = { textarea, onInsert, onPreview, hints }

  const show = (next: Phase, notice: DictationState['notice'] = null) => {
    if (next.kind === 'idle') pinned.current = null
    setPhase(next)
    setDictationState(latest.current.textarea, { active: next.kind !== 'idle', hostedActive: pinned.current?.target === 'deepgram', notice })
  }
  const fail = (text: string, error = true, hint?: string) => {
    show({ kind: 'idle' }, { text, error, hint })
    setStatus('')
  }
  const hintsNow = () => latest.current.hints ?? dictationHints(useStore.getState())
  const composing = useRef(false)
  const settling = useRef<ReturnType<typeof setTimeout> | null>(null)
  const place = (start: number, end: number, expected?: string) => {
    const run = generation.current
    const ref = latest.current.textarea
    const field = ref.current
    requestAnimationFrame(() => {
      if (run !== generation.current || identity !== useStore.getState().identityKey || ref !== latest.current.textarea || field !== ref.current) return
      if (composing.current || (expected !== undefined && field?.value !== expected)) return
      field?.focus()
      field?.setSelectionRange(start, end)
    })
  }

  const preview = useRef<DictationProps['hostedPreview']>(undefined)
  const hostedDraft = useRef<typeof textarea | null>(null)
  const originalBox = useRef<HTMLTextAreaElement | null>(null)
  const pending = useRef<{ box: HTMLTextAreaElement; body: string; error?: string } | null>(null)
  const uncertain = 'Check the draft. Words may be missing or unconfirmed.'
  const typing = 'Finish typing the current word, then try dictation again.'
  const sameSelection = (box: HTMLTextAreaElement) => box.value === selection.current.value &&
    box.selectionStart === selection.current.start && box.selectionEnd === selection.current.end
  const currentRange = (shown: Live, field: HTMLTextAreaElement) => preview.current ? preview.current.isCurrent() :
    (field.value.startsWith(shown.body.slice(0, shown.end)) && field.value.indexOf(shown.body, 1) < 0) ||
    (field.value.endsWith(shown.body) && field.value.indexOf(shown.body) === field.value.length - shown.body.length)

  const putLive = (next: Live | null) => {
    preview.current?.show(next?.body)
    live.current = next
    setVeil(next)
  }
  // Something else wrote the box while the words were live, such as an inserted template.
  const rebase = () => {
    const shown = live.current
    if (shown && shown.box.value !== shown.body) selection.current = withoutTranscript(shown, selection.current, shown.box.value)
  }
  const taskField = taskValue !== undefined
  const savedTask = useRef<string | undefined>(undefined)
  const showLive = (box: HTMLTextAreaElement, words: string) => {
    if (!preview.current) rebase()
    const text = words || 'Listening…'
    const { value, start, end } = selection.current
    const next = insertTranscript(value, text, start, end)
    const { onPreview, onInsert } = latest.current
    if (taskField && onPreview) {
      const confirmed = stream.current?.confirmed
      savedTask.current = confirmed ? insertTranscript(value, confirmed, start, end).body : value
      onPreview(next.body, savedTask.current)
    } else if (!preview.current) (onPreview ?? onInsert)(next.body)
    putLive({ box, body: next.body, start: next.caret - text.length, end: next.caret })
  }
  // Return true when the original selection needs restoring.
  const dropLive = (committed = '', kept?: (box: HTMLTextAreaElement, body: string) => void) => {
    stream.current?.cancel()
    stream.current = null
    const shown = live.current
    if (!shown) return false
    putLive(null)
    const field = latest.current.textarea.current
    if (preview.current && field !== shown.box) return false
    if (taskField && (field !== shown.box || field.value !== shown.body || field.readOnly)) return false
    if (hostedDraft.current) {
      if (field?.readOnly || hostedDraft.current !== latest.current.textarea || !currentRange(shown, field ?? shown.box)) return false
    } else if (field && field !== shown.box) return false
    const now = (field ?? shown.box).value
    if (!preview.current && now !== shown.body) {
      selection.current = withoutTranscript(shown, selection.current, now)
      // A replacement draft no longer contains our range.
      if (selection.current.value === now) return false
    }
    const { value, start, end } = selection.current
    if (!committed) {
      if (!preview.current && (!taskField || value !== savedTask.current)) latest.current.onInsert(value)
      return true
    }
    const next = insertTranscript(value, committed, start, end)
    if (!taskField || next.body !== savedTask.current) latest.current.onInsert(next.body)
    kept?.(field ?? shown.box, next.body)
    place(next.caret, next.caret, next.body)
    return false
  }
  const confirmedWords = () => pinned.current?.confirmed ?? stream.current?.confirmed
  const discard = (committed = '', kept?: (box: HTMLTextAreaElement, body: string) => void) => {
    pinned.current?.resume?.()
    pinned.current?.fallback?.()
    generation.current++
    capture.current?.mic.cancel()
    capture.current = null
    request.current?.abort()
    if (dropLive(committed, kept)) place(selection.current.start, selection.current.end, selection.current.value)
  }
  const interrupt = (text: string, committed = confirmedWords()) => {
    if (!pinned.current || identity !== useStore.getState().identityKey) return
    discard(committed, (box, body) => { pending.current = { box, body, error: text } })
    fail(text)
  }

  useLayoutEffect(() => {
    const draft = pinned.current?.composedDraft
    if (draft !== undefined && draft !== taskValue) return interrupt(uncertain)
    if (taskField && live.current && taskValue !== savedTask.current) {
      const pin = pinned.current
      putLive(null)
      if (pin?.target === 'local' && capture.current && allowed(generation.current)) {
        const confirmed = confirmedWords()
        if (confirmed && taskValue?.includes(confirmed)) return interrupt(uncertain)
        pin.streaming = false
        stream.current?.cancel()
        stream.current = null
        setDictationState(textarea, { preview: undefined })
        return
      }
      interrupt(uncertain)
    }
  }, [taskValue])

  // Controlled fields reflect onInsert after React commits the draft.
  useLayoutEffect(() => {
    const result = pending.current
    if (!result) return
    pending.current = null
    if (identity !== useStore.getState().identityKey) return
    if (result.box !== textarea.current || result.box.value !== result.body ||
        (hostedDraft.current && hostedDraft.current !== textarea)) return fail(uncertain)
    if (result.error !== undefined) fail(result.error, true, 'Confirmed words were kept. Check the text before sending.')
    else setStatus('Dictation inserted')
  })

  // Check the result of this edit on the next commit, after the field updates.
  useLayoutEffect(() => {
    const shown = live.current
    if (!shown || !preview.current || preview.current === hostedPreview) return
    // An Assistant edit can copy the displayed text and add a suffix or prefix.
    // Only rebase an unambiguous copy in the original field and conversation.
    const edit = preview.current.readDraft?.()
    if (edit && shown.box === latest.current.textarea.current && shown.box.value === edit &&
        (edit.startsWith(shown.body) || edit.endsWith(shown.body)) &&
        edit.indexOf(shown.body) === edit.lastIndexOf(shown.body)) {
      preview.current.show()
      preview.current = undefined
      interrupt(uncertain)
    } else interrupt(uncertain, '')
  }, [hostedPreview])

  const allowed = (run: number) => {
    const state = useStore.getState()
    const pin = pinned.current
    if (!pin || run !== generation.current || identity !== state.identityKey) return false
    const now = offers(state.info, identity, state.capabilities, currentRead(state))
    if (pin.target === 'local' && state.info && (state.info.member?.id !== pin.member ||
        state.info.dictation_server_id !== pin.server)) {
      // Session and Assistant local previews live in the draft. Restore only
      // our range while the original member still owns the field.
      if (!taskField && state.info.member?.id === pin.member) interrupt(uncertain, '')
      else {
        putLive(null)
        endRecording()
      }
      return false
    }
    const refreshing = pin.target === 'local' && capture.current && (!state.info || !state.capabilities)
    const available = pin.target === 'deepgram' ? now.hosted && pin.ready === now.ready && pin.scope === now.scope : now.local || refreshing
    if (!available || (pin.target === 'deepgram' && (pin.streaming ? !now.streams : !now.clips))) {
      if (pin.target === 'deepgram' && (pin.scope !== now.scope || pin.ready !== now.ready)) {
        interrupt('Hosted dictation is no longer available.', '')
        return false
      }
      interrupt(pin.target === 'deepgram' ? 'Hosted dictation is no longer available.' : 'Local dictation is no longer available.')
      return false
    }
    if (taskField && pin.target === 'local' && (!originalBox.current || originalBox.current !== latest.current.textarea.current || originalBox.current.readOnly)) {
      interrupt(uncertain)
      return false
    }
    if (pin.target === 'deepgram' && (hostedDraft.current !== latest.current.textarea ||
        originalBox.current !== latest.current.textarea.current || !originalBox.current || originalBox.current.readOnly)) {
      interrupt(uncertain)
      return false
    }
    if (pin.target === 'local' && pin.streaming && (refreshing || !now.streams || !now.localLive)) {
      pin.streaming = false
      pin.confirmed = stream.current?.confirmed ?? ''
      stream.current?.cancel()
      pin.fallback?.()
      const shown = live.current
      if (shown && pin.confirmed && shown.box.value === shown.body) {
        showLive(shown.box, pin.confirmed)
      } else {
        dropLive()
        if (taskField) setDictationState(latest.current.textarea, { preview: undefined })
      }
      stream.current = null
    }
    if (pin.target === 'deepgram' && JSON.stringify(selectedChoice(identity, pin.scope)) !== pin.choice) {
      interrupt('Your dictation choice changed.')
      return false
    }
    return true
  }

  const sameDestination = () => {
    const state = useStore.getState()
    if (!ready || ready !== currentRead(state) || identity !== state.identityKey) return false
    return offers(state.info, identity, state.capabilities, ready).hosted
  }
  const acceptedTarget = () => {
    const choice = selectedChoice(identity, scope)
    if (!ready || !sameDestination() || choice?.provider !== 'deepgram' || choice.terms !== hostedTerms) throw new Error('Your dictation choice changed.')
    return { terms_version: choice.terms, expected_server_id: ready.server, expected_member_id: ready.member }
  }

  const beginLive = (box: HTMLTextAreaElement, opened: Capture, target: DictationProvider) => {
    const localInfo = target === 'local' ? useStore.getState().info : null
    const epoch = useStore.getState().connectionEpoch
    const canCancel = () => {
      const state = useStore.getState()
      if (!identity || !ready || state.identityKey !== identity || state.connectionEpoch !== epoch ||
          state.connection !== 'live' || state.streamDead || state.unreachable || state.hydrationError ||
          state.info?.dictation_server_id !== ready.server || state.info?.member?.id !== ready.member ||
          state.capabilities?.gateway !== ready.caps.gateway ||
          (state.dictationReady !== null && !currentRead(state))) return false
      const available = offers(state.info, identity, state.capabilities, ready)
      return available.hosted && available.streams
    }
    const sameLocal = () => {
      const state = useStore.getState()
      return identity === state.identityKey && !!state.info && localInfo?.member?.id === state.info.member?.id &&
        localInfo?.dictation_server_id === state.info.dictation_server_id
    }
    const step = resampler(opened.rate)
    const run = generation.current
    const active = () => {
      if (run !== generation.current || identity !== useStore.getState().identityKey) return false
      if (box === latest.current.textarea.current) return true
      endRecording()
      return false
    }
    if (target === 'deepgram' && hostedPreview) {
      preview.current = hostedPreview
      if (!hostedPreview.isCurrent()) return interrupt(uncertain, '')
    }
    showLive(box, '')
    if (!allowed(run)) return
    stream.current = startLive({
      allowed: () => allowed(run) && !!pinned.current?.streaming,
      sameIdentity: target === 'deepgram' ? sameDestination : sameLocal,
      canCancel,
      watchCancel: (check) => useStore.subscribe(check),
      take: () => step(opened.take(target === 'deepgram' ? 'stream' : 'stream-and-keep')),
      ...(target === 'deepgram' ? { provider: target, ...acceptedTarget() } : { hints: hintsNow() }),
      onText: (words) => {
        if (!allowed(run) || !active()) return
        if (taskField && target === 'local' && pinned.current?.composedDraft !== undefined) return
        // A partial answer can arrive while finish is already awaiting the final one.
        if (!taskField && target === 'deepgram' && !capture.current) return
        const shown = live.current
        if (taskField && shown && box.value !== shown.body) return interrupt(uncertain)
        if (target === 'deepgram' && shown && (!currentRange(shown, box) || hostedDraft.current !== latest.current.textarea)) return interrupt(uncertain)
        showLive(box, words)
      },
      onFail: (err, committed) => {
        if (target === 'local' && !active()) return
        if (run !== generation.current || identity !== useStore.getState().identityKey) return
        if (target === 'deepgram') {
          if (allowed(run)) interrupt(message(err), committed)
          return
        }
        if (taskField && pinned.current?.composedDraft !== undefined) return
        if (taskField && committed) {
          if (live.current?.body !== box.value) return interrupt(uncertain)
          return showLive(box, committed)
        }
        stream.current = null
        dropLive()
        if (taskField) setDictationState(latest.current.textarea, { preview: undefined })
      },
    })
  }

  const start = async (target: DictationProvider) => {
    const state = useStore.getState()
    if (identity !== state.identityKey || pinned.current ||
        scope !== destination(identity, state.info?.dictation_server_id, state.info?.member?.id)) return
    const choice = selectedChoice(identity, scope, local && !hosted)
    setSelection({ saved: choice, unsaved: unsavedChoice(identity, scope) })
    if (providerFor(choice, local, hosted) !== target) return
    if (target === 'deepgram' && composing.current) return fail(typing)
    preview.current = undefined
    hostedDraft.current = target === 'deepgram' ? latest.current.textarea : null
    const box = latest.current.textarea.current
    originalBox.current = box
    // A read-only box is sending; the sent draft would replace whatever dictation put in it.
    if (box?.readOnly) return fail('The message is still sending; dictate again once it is sent.', false)
    const value = box?.value ?? ''
    selection.current = { value, start: box?.selectionStart ?? value.length, end: box?.selectionEnd ?? value.length }
    const run = ++generation.current
    const streaming = !!box && streams && (target === 'deepgram' || localLive)
    pinned.current = { target, streaming, ready, scope, choice: JSON.stringify(choice) }
    if (target === 'local') {
      pinned.current.member = state.info?.member?.id
      pinned.current.server = state.info?.dictation_server_id
    }
    if (taskField && target === 'local' && (composing.current || settling.current)) pinned.current.composedDraft = taskValue
    if (!allowed(run)) return
    show({ kind: 'starting' })
    setStatus('Starting microphone')
    try {
      const setup = new AbortController()
      request.current = setup
      const opened = await startCapture(setup.signal, () => {
        if (run !== generation.current) return
        if (target === 'local' && capture.current) void stop()
        else if (capture.current || request.current === setup) interrupt('The microphone stopped.')
      })
      if (request.current === setup) request.current = null
      if (!allowed(run)) return opened.cancel()
      if (box !== latest.current.textarea.current || (target === 'deepgram' && hostedDraft.current !== latest.current.textarea)) {
        opened.cancel()
        return cancel()
      }
      if (target === 'deepgram' && box && !sameSelection(box)) {
        opened.cancel()
        return interrupt(uncertain)
      }
      capture.current = { mic: opened, provider: target }
      setMeter({ elapsed: 0, levels: [] })
      show({ kind: 'recording', since: performance.now() })
      setStatus('Recording. Press again to stop, Escape to cancel.')
      if (box && (pinned.current?.streaming || (taskField && target === 'local'))) {
        // Typing during the microphone prompt moved the text and the caret.
        selection.current = { value: box.value, start: box.selectionStart, end: box.selectionEnd }
        if (taskField && target === 'local' && pinned.current && (pinned.current.composedDraft !== undefined || composing.current || settling.current)) {
          pinned.current.streaming = false
          pinned.current.composedDraft = box.value
        }
        if (pinned.current?.streaming) beginLive(box, opened, target)
      }
    } catch (err) {
      if (run !== generation.current || identity !== useStore.getState().identityKey) return
      discard()
      const { text, hint } = micError(err)
      fail(text, true, hint)
    }
  }

  const transcribe = async (mic: Capture, target: DictationProvider) => {
    const controller = new AbortController()
    request.current = controller
    const timer = setTimeout(() => controller.abort(new DOMException(`dictation.transcribe got no answer within ${transcribeTimeout / 1000} seconds`, 'TimeoutError')), transcribeTimeout)
    try {
      const audio_base64 = base64(encodeWav(resampler(mic.rate)(mic.take('clip'))))
      const { text } = await api.dictationTranscribe(target === 'deepgram'
        ? { audio_base64, provider: target, ...acceptedTarget(), session: crypto.randomUUID() }
        : { audio_base64, hints: hintsNow() }, controller.signal)
      return text.trim()
    } finally {
      clearTimeout(timer)
      if (request.current === controller) request.current = null
    }
  }

  const stop = async () => {
    const recording = capture.current
    if (!recording) return
    capture.current = null
    const run = generation.current
    const session = stream.current
    const original = latest.current.textarea.current
    show({ kind: session ? 'finishing' : 'transcribing' })
    setStatus(session ? 'Finishing' : 'Transcribing')
    try {
      await recording.mic.stop()
      if (!allowed(run)) return
      if (original !== latest.current.textarea.current) return endRecording()
      const pin = pinned.current
      let words: string | null = null
      if (session && pin?.streaming) {
        if (recording.provider === 'local') {
          const fallback = new Promise<null>((resolve) => { pin.fallback = () => resolve(null) })
          words = await Promise.race([session.finish(), fallback])
        } else words = await session.finish()
      }
      if (!allowed(run)) return
      if (original !== latest.current.textarea.current) return endRecording()
      if (recording.provider === 'local' && !pin?.streaming) words = null
      if (session && recording.provider === 'deepgram' && words) {
        stream.current = null
        dropLive(words, (box, body) => { pending.current = { box, body } })
        if (!pending.current) return fail(uncertain)
        show({ kind: 'idle' })
        setStatus('')
        return
      }
      if (!taskField || recording.provider === 'deepgram') stream.current = null
      if (words === null && recording.provider === 'deepgram' && pinned.current?.streaming) {
        return interrupt(uncertain, session?.confirmed)
      }
      if (words === null) {
        if (recording.provider === 'deepgram' && (!original || !sameSelection(original))) return interrupt(uncertain)
        show({ kind: 'transcribing' })
        setStatus('Transcribing')
        words = await transcribe(recording.mic, recording.provider)
        if (!allowed(run)) return
      }
      if (recording.provider === 'local' && taskField && pin) {
        while (composing.current || settling.current) {
          if (words && composing.current) setStatus(finishWord)
          await new Promise<void>((resolve) => { pin.resume = resolve })
          pin.resume = undefined
          if (!allowed(run)) return
        }
        if (pin.composedDraft !== undefined && original && words) {
          if (original.value !== pin.composedDraft) return interrupt(uncertain)
          let value = original.value
          let caret = original.selectionEnd
          if (pin.preliminary) {
            const { value: draft, start, end } = selection.current
            const under = { value: draft.slice(0, start) + draft.slice(end), start, end: start }
            const clean = withoutTranscript(pin.preliminary, under, value)
            if (clean.value === value) return interrupt(uncertain)
            const removed = value.length - clean.value.length
            if (caret > clean.start) caret = Math.max(clean.start, caret - removed)
            value = clean.value
          }
          selection.current = { value, start: caret, end: caret }
        }
      }
      if (recording.provider === 'deepgram' && !session && (!original || !sameSelection(original))) return interrupt(uncertain)
      stream.current = null
      if (!words) {
        dropLive(taskField ? pin?.confirmed ?? session?.confirmed : undefined)
        return fail('No speech was recognized.', false)
      }
      if (taskField && live.current && live.current.box.value !== live.current.body) return interrupt(uncertain)
      rebase()
      const box = latest.current.textarea.current
      const value = live.current || pin?.composedDraft !== undefined ? selection.current.value : box?.value ?? ''
      // Text edited while recording moves the words: the caret the member left wins, else the end.
      const at = value === selection.current.value
        ? selection.current
        : box && document.activeElement === box ? { start: box.selectionStart, end: box.selectionEnd } : { start: value.length, end: value.length }
      const next = insertTranscript(value, words, at.start, at.end)
      const alreadySaved = taskField && live.current && savedTask.current === next.body
      putLive(null)
      if (!alreadySaved) latest.current.onInsert(next.body)
      show({ kind: 'idle' })
      if (recording.provider === 'deepgram' && box) {
        pending.current = { box, body: next.body }
        setStatus('')
      } else setStatus('Dictation inserted')
      place(next.caret, next.caret, next.body)
    } catch (err) {
      if (run !== generation.current || identity !== useStore.getState().identityKey) return
      if (recording.provider === 'deepgram' && !allowed(run)) return
      interrupt(message(err), pinned.current?.confirmed ?? session?.confirmed)
    }
  }

  const endRecording = () => {
    discard(confirmedWords())
    show({ kind: 'idle' })
    setStatus('')
  }
  useEffect(() => {
    if (identity !== useStore.getState().identityKey) return
    if (taskField && pinned.current?.target === 'local') allowed(generation.current)
    if (pinned.current?.target === 'deepgram') {
      if (hostedDraft.current && hostedDraft.current !== textarea) setDictationState(hostedDraft.current, { active: false, notice: null })
      allowed(generation.current)
    }
  })

  const cancel = () => {
    const pin = pinned.current
    const shown = pin?.preliminary
    discard()
    if (shown) {
      const field = latest.current.textarea.current
      if (identity !== useStore.getState().identityKey || !field || field !== shown.box ||
          field.readOnly || field.value !== pin?.composedDraft) return fail(uncertain)
      const now = field.value
      const left = now.startsWith(shown.body.slice(0, shown.end))
      const right = now.endsWith(shown.body.slice(shown.start))
      if ((!left && !right) || (left && right && now.length !== shown.body.length)) return fail(uncertain)
      const restored = withoutTranscript(shown, selection.current, now)
      latest.current.onInsert(restored.value)
      place(restored.start, restored.end, restored.value)
    }
    show({ kind: 'idle' })
    setStatus('Dictation cancelled')
  }
  const latestActions = useRef({ stop, cancel, dropLive })
  latestActions.current = { stop, cancel, dropLive }

  useEffect(() => {
    if (pinned.current) allowed(generation.current)
  }, [local, hosted, streams, localLive, clips])
  useLayoutEffect(() => useStore.subscribe((state, previous) => {
    const changed = currentRead(state) !== currentRead(previous) ||
      state.info?.dictation_server_id !== previous.info?.dictation_server_id || state.info?.member?.id !== previous.info?.member?.id
    if (changed) setDialog(null)
    if (!pinned.current) return
    if (state.identityKey !== identity) {
      putLive(null)
      endRecording()
    } else if (pinned.current.target === 'local' && (state.info !== previous.info || state.capabilities !== previous.capabilities)) allowed(generation.current)
    else if (pinned.current.target === 'deepgram' && (changed || state.info !== previous.info)) allowed(generation.current)
  }), [identity])
  useEffect(() => { setDialog(null) }, [local, hosted])
  useEffect(() => {
    if (!identity) return
    setSelection(readSelection())
    const refresh = (external: boolean) => {
      if (external) setDialog(null)
      setSelection(readSelection())
      if (external && pinned.current?.target === 'deepgram') interrupt('Your dictation choice changed.')
      else if (pinned.current) allowed(generation.current)
    }
    return watchChoice(identity, scope, refresh)
  }, [identity, scope, local, hosted])

  const busy = phase.kind !== 'idle'
  useEffect(() => {
    if (!busy) return
    // Only an Escape meant for this box: one in a dialog, menu or another composer goes on to its owner.
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as Element | null
      if (event.isComposing || event.keyCode === 229 || event.key !== 'Escape' || (target !== latest.current.textarea.current && target?.closest('[data-dictation]') !== mine.current)) return
      event.preventDefault()
      event.stopPropagation()
      latestActions.current.cancel()
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [busy])

  // Live words are the server's until dictation ends: an edit would be overwritten by the next answer.
  const locked = veil?.box
  useEffect(() => {
    if (!locked) return
    const refuse = (event: Event) => {
      if (!(event as InputEvent).isComposing) event.preventDefault()
    }
    locked.addEventListener('beforeinput', refuse)
    return () => locked.removeEventListener('beforeinput', refuse)
  }, [locked])

  useEffect(() => {
    const field = textarea.current
    if (!field) return
    const begin = () => {
      composing.current = true
      if (pinned.current?.target === 'deepgram') interrupt(typing)
      const pin = pinned.current
      if (!taskField || pin?.target !== 'local') return
      pin.composedDraft = taskValue
      const shown = live.current
      if (!shown) return
      if (shown.box !== field || field.value !== shown.body) return interrupt(uncertain)
      const confirmed = confirmedWords() ?? ''
      if (confirmed) {
        const { value, start, end } = selection.current
        const next = insertTranscript(value, confirmed, start, end)
        pin.preliminary = { box: field, body: next.body, start: next.caret - confirmed.length, end: next.caret }
      }
      // Keep a finish already in flight. A running recording still has its full local clip.
      if (capture.current) {
        pin.streaming = false
        stream.current?.cancel()
        stream.current = null
      }
      putLive(null)
      setDictationState(textarea, { preview: undefined })
    }
    const end = () => {
      composing.current = false
      if (!taskField) return
      if (settling.current !== null) clearTimeout(settling.current)
      settling.current = setTimeout(() => {
        settling.current = null
        pinned.current?.resume?.()
      }, 0)
    }
    const edited = () => {
      const pin = pinned.current
      if (pin?.composedDraft !== undefined) pin.composedDraft = field.value
    }
    field.addEventListener('input', edited)
    field.addEventListener('change', edited)
    field.addEventListener('compositionstart', begin)
    field.addEventListener('compositionend', end)
    return () => {
      field.removeEventListener('input', edited)
      field.removeEventListener('change', edited)
      field.removeEventListener('compositionstart', begin)
      field.removeEventListener('compositionend', end)
      if (field !== textarea.current) end()
    }
  })

  const since = phase.kind === 'recording' ? phase.since : null
  useEffect(() => {
    if (since === null) return
    const tick = setInterval(() => {
      const elapsed = performance.now() - since
      if (elapsed >= maxSeconds * 1000) {
        void latestActions.current.stop()
        return
      }
      const level = capture.current?.mic.level() ?? 0
      setMeter((current) => ({ elapsed, levels: [...current.levels, level].slice(-meterBars) }))
    }, meterMs)
    return () => clearInterval(tick)
  }, [since])

  useEffect(() => () => {
    if (settling.current !== null) clearTimeout(settling.current)
    pinned.current?.resume?.()
    pinned.current?.fallback?.()
    generation.current++
    capture.current?.mic.cancel()
    request.current?.abort()
    if (identity !== useStore.getState().identityKey) {
      preview.current?.show()
      stream.current?.cancel()
    } else if (!taskField && pinned.current?.target === 'local') {
      if (latestActions.current.dropLive()) place(selection.current.start, selection.current.end, selection.current.value)
    } else latestActions.current.dropLive(confirmedWords())
    setDictationState(latest.current.textarea, { active: false, notice: null })
  }, [])

  const clearChoiceNotice = () => {
    if (notice?.text === choiceError || notice?.text === localChoiceWarning) setDictationState(textarea, { notice: null })
  }
  const openOptions = (from: 'mic' | 'options', button: HTMLElement) => {
    opener.current = button
    setSelection(readSelection())
    setDialog(from)
  }
  const currentProvider = () => {
    const target = providerFor(selectedChoice(identity, scope, local && !hosted), local, hosted)
    return target === provider ? target : null
  }
  const toggle = (button: HTMLElement) => {
    if (dialog) return
    if (phase.kind === 'recording') void stop()
    else if (phase.kind === 'idle') {
      const target = currentProvider()
      if (!target) openOptions('mic', button)
      else void start(target)
    }
  }
  const release = () => {
    const held = press.current
    // A press that outlasted the permission prompt is a tap: the hold counts from when recording began.
    if (!held?.started || phase.kind !== 'recording') return
    if (performance.now() - Math.max(held.at, phase.since) >= holdMs) {
      press.current = { ...held, started: false, held: true }
      void stop()
    }
  }
  const handlers = {
    onKeyDown: (event: React.KeyboardEvent) => {
      if (event.repeat && (event.key === 'Enter' || event.key === ' ')) event.preventDefault()
    },
    onPointerDown: (event: React.PointerEvent) => {
      if (event.button !== 0 || dialog) return
      // Captured, so a hold released off the button still stops.
      event.currentTarget.setPointerCapture(event.pointerId)
      const target = phase.kind === 'idle' && currentProvider()
      press.current = { at: performance.now(), started: !!target, held: false }
      if (target) void start(target)
    },
    onPointerUp: release,
    onPointerCancel: release,
    onLostPointerCapture: release,
    onClick: (event: React.MouseEvent) => {
      const pointer = press.current
      press.current = null
      // A keyboard click has no detail and no press before it.
      if (event.detail === 0 || !(pointer?.started || pointer?.held)) toggle(event.currentTarget as HTMLElement)
    },
    // Focus stays in the box, so a phone keeps its keyboard up while recording.
    onMouseDown: (event: React.MouseEvent) => event.preventDefault(),
    onContextMenu: (event: React.MouseEvent) => event.preventDefault(),
  }

  const pill = 'min-w-28 justify-center gap-2 px-3 tabular-nums pointer-fine:mr-2'
  if (!hosted && !local && pinned.current?.target !== 'local') return null
  const hint = provider === 'deepgram' ? 'Dictate with Deepgram (US)' : hosted && local && !ask ? 'Dictate on your server' : 'Dictate'
  return (
    <span ref={mine} data-dictation data-dictation-word={status === finishWord ? '' : undefined} className="inline-flex shrink-0">
      {phase.kind !== 'idle' && (
        // On a touch screen the 44 px box is its own room in the row, with the cross at the pill's side.
        <Button
          type="button"
          size="icon-sm"
          variant="ghost"
          label="Cancel dictation"
          hint="Cancel dictation / Esc"
          className="self-center pointer-fine:mr-0.5 coarse:justify-end coarse:pr-px coarse:after:inset-0"
          onMouseDown={(event) => event.preventDefault()}
          onClick={cancel}
        >
          <X className="size-4" />
        </Button>
      )}
      {phase.kind === 'recording' ? (
        <Button type="button" size="sm" variant="secondary" aria-label="Dictate" aria-pressed hint={`Stop dictation, Escape cancels. Stops by itself at ${clock(maxSeconds * 1000)}.`} className={cn(pill, 'touch-none select-none')} {...handlers}>
          <Square className="size-3 fill-current" aria-hidden />
          <span aria-hidden className="flex h-4 items-center gap-0.5">
            {Array.from({ length: meterBars }, (_, i) => (
              <span
                key={i}
                data-slot="dictation-meter"
                className="h-full w-0.75 rounded-full bg-current transition-transform duration-100 motion-reduce:transition-none"
                style={{ transform: `scaleY(${0.35 + 0.65 * (meter.levels[i] ?? 0)})` }}
              />
            ))}
          </span>
          <span aria-hidden>{clock(meter.elapsed)}</span>
        </Button>
      ) : status === finishWord ? null : phase.kind !== 'idle' ? (
        <Button type="button" size="sm" variant="secondary" aria-label="Dictate" aria-pressed={phase.kind === 'starting'} aria-disabled hint="Escape cancels" className={cn(pill, 'aria-disabled:cursor-default aria-disabled:not-aria-busy:opacity-100')} {...handlers}>
          <Spinner className="text-current" />
          <span aria-hidden>{waiting[phase.kind]}</span>
        </Button>
      ) : (
        <Button type="button" size="icon-sm" variant="ghost" label="Dictate" aria-pressed={false} aria-haspopup={ask ? 'dialog' : undefined} hint={ask ? hint : `${hint}. Tap to start and stop, or hold to talk`} className={cn('touch-none select-none', className)} {...handlers}>
          <Mic />
        </Button>
      )}
      {!busy && (hosted || unsaved || saved?.provider === 'deepgram') && (
        <Button type="button" size="icon-sm" variant="ghost" label="Dictation options" aria-haspopup="dialog" hint="Dictation options" className={className} onClick={(event) => openOptions('options', event.currentTarget)}>
          <ChevronDown />
        </Button>
      )}
      {identity && dialog && (
        <DictationOptions
          local={local}
          hosted={hosted}
          saved={saved}
          unsaved={unsaved}
          starting={dialog === 'mic'}
          restore={(started) => {
            if (identity !== useStore.getState().identityKey) return
            if (started) textarea.current?.focus()
            else if (opener.current?.isConnected) opener.current.focus()
            else mine.current?.querySelector('button')?.focus()
          }}
          onClose={() => setDialog(null)}
          onReset={() => {
            const state = useStore.getState()
            if (identity === state.identityKey && scope === destination(identity, state.info?.dictation_server_id, state.info?.member?.id)) {
              if (!selectChoice(identity, scope, null)) return 'unsaved'
              clearChoiceNotice()
              return 'saved'
            }
            return 'not-applied'
          }}
          onConfirm={(target) => {
            setDialog(null)
            if (identity !== useStore.getState().identityKey) return false
            const state = useStore.getState()
            if (scope !== destination(identity, state.info?.dictation_server_id, state.info?.member?.id)) return false
            if (target === 'deepgram' && !sameDestination()) return false
            const persisted = selectChoice(identity, scope, target === 'local' ? { provider: target } : { provider: target, terms: hostedTerms })
            if (!persisted) {
              fail(target === 'local' ? localChoiceWarning : choiceError)
              return false
            }
            clearChoiceNotice()
            if (dialog === 'mic') void start(target)
            return true
          }}
        />
      )}
      <span role="status" className={status === finishWord ? 'max-w-48 self-center text-ui-sm' : 'sr-only'}>{status}</span>
      {veil && <DictationVeil {...veil} />}
    </span>
  )
}
