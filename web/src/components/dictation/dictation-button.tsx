import { useEffect, useRef, useState, type RefObject } from 'react'
import type * as React from 'react'
import { startCapture, type Capture } from '@/components/dictation/capture'
import { startLive, type LiveDictation } from '@/components/dictation/live'
import { setDictationState, type DictationState } from '@/components/dictation/state'
import { dictationHints, insertTranscript, withoutTranscript } from '@/components/dictation/text'
import { DictationVeil } from '@/components/dictation/veil'
import { base64, encodeWav, maxSeconds, resampler } from '@/components/dictation/wav'
import { LoaderCircle, Mic, Square } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { useKeybindings } from '@/lib/keybindings'
import { message } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

/** The `server.info` features of a server with dictation installed, and of one that also streams it while the person speaks. */
const dictationFeature = 'dictation'
type DictationAction = () => void
const dictationActions = new Map<HTMLTextAreaElement, DictationAction>()

/** Runs the action registered by the focused text box, if it has dictation. */
function triggerFocusedDictation(): boolean {
  const box = document.activeElement
  if (!(box instanceof HTMLTextAreaElement)) return false
  const action = dictationActions.get(box)
  if (!action) return false
  action()
  return true
}

const liveFeature = 'dictation.live'

/** Whether the server has dictation installed and this gateway forwards it; `live`, whether both stream it too. */
function useDictation(): { offered: boolean; live: boolean } {
  const features = useStore((s) => s.info?.features)
  const cap = useCapability()
  const offered = (features?.includes(dictationFeature) ?? false) && cap.hasMethod('dictation.transcribe')
  return { offered, live: offered && (features?.includes(liveFeature) ?? false) && cap.hasMethod('dictation.stream') }
}

/** A press held at least this long stops on release: hold-to-talk. Shorter is a tap that toggles. */
const holdMs = 300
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

/**
 * Records speech and puts the text at the caret the box had when recording started. It never sends. Where the server
 * streams dictation, the words appear greyed in the box while the person speaks; otherwise, and whenever streaming
 * fails, `dictation.transcribe` turns the whole recording into text after it stops.
 */
export function DictationButton({ textarea, onInsert, hints }: {
  textarea: RefObject<HTMLTextAreaElement | null>
  onInsert: (next: string) => void
  hints?: string[]
}) {
  const { offered, live: streams } = useDictation()
  const [phase, setPhase] = useState<Phase>({ kind: 'idle' })
  const [status, setStatus] = useState('')
  const [meter, setMeter] = useState<{ elapsed: number; levels: number[] }>({ elapsed: 0, levels: [] })
  const [veil, setVeil] = useState<Live | null>(null)
  const capture = useRef<Capture | null>(null)
  const stream = useRef<LiveDictation | null>(null)
  const live = useRef<Live | null>(null)
  const request = useRef<AbortController | null>(null)
  const generation = useRef(0)
  const selection = useRef({ value: '', start: 0, end: 0 })
  const press = useRef<{ at: number; started: boolean; held: boolean } | null>(null)
  const mine = useRef<HTMLSpanElement>(null)
  const latest = useRef({ textarea, onInsert, hints })
  latest.current = { textarea, onInsert, hints }
  const toggleRef = useRef<() => void>(() => {})

  const show = (next: Phase, notice: DictationState['notice'] = null) => {
    setPhase(next)
    setDictationState(latest.current.textarea, { active: next.kind !== 'idle', notice })
  }
  const fail = (text: string, error = true, hint?: string) => {
    show({ kind: 'idle' }, { text, error, hint })
    setStatus('')
  }
  const hintsNow = () => latest.current.hints ?? dictationHints(useStore.getState())
  const place = (start: number, end: number) => requestAnimationFrame(() => {
    const field = latest.current.textarea.current
    field?.focus()
    field?.setSelectionRange(start, end)
  })

  const putLive = (next: Live | null) => {
    live.current = next
    setVeil(next)
  }
  // Something else wrote the box while the words were live, such as an inserted template.
  const rebase = () => {
    const shown = live.current
    if (shown && shown.box.value !== shown.body) selection.current = withoutTranscript(shown, selection.current, shown.box.value)
  }
  const showLive = (box: HTMLTextAreaElement, words: string) => {
    rebase()
    const text = words || 'Listening…'
    const { value, start, end } = selection.current
    const next = insertTranscript(value, text, start, end)
    latest.current.onInsert(next.body)
    putLive({ box, body: next.body, start: next.caret - text.length, end: next.caret })
  }
  // Ends the stream and puts back the text the box had before dictation; true when there were live words to take out.
  const dropLive = () => {
    stream.current?.cancel()
    stream.current = null
    if (!live.current) return false
    rebase()
    putLive(null)
    latest.current.onInsert(selection.current.value)
    return true
  }
  const beginLive = (box: HTMLTextAreaElement, opened: Capture) => {
    const step = resampler(opened.rate)
    showLive(box, '')
    stream.current = startLive({
      take: () => step(opened.take()),
      hints: hintsNow(),
      onText: (words) => showLive(box, words),
      onFail: () => {
        stream.current = null
        dropLive()
      },
    })
  }

  const start = async () => {
    const box = latest.current.textarea.current
    // A read-only box is sending; the sent draft would replace whatever dictation put in it.
    if (box?.readOnly) return fail('The message is still sending; dictate again once it is sent.', false)
    const value = box?.value ?? ''
    selection.current = { value, start: box?.selectionStart ?? value.length, end: box?.selectionEnd ?? value.length }
    const run = ++generation.current
    show({ kind: 'starting' })
    setStatus('Starting microphone')
    try {
      const opened = await startCapture()
      if (run !== generation.current) return opened.cancel()
      capture.current = opened
      setMeter({ elapsed: 0, levels: [] })
      show({ kind: 'recording', since: performance.now() })
      setStatus('Recording. Press again to stop, Escape to cancel.')
      if (streams && box) {
        // Typing during the microphone prompt moved the text and the caret.
        selection.current = { value: box.value, start: box.selectionStart, end: box.selectionEnd }
        beginLive(box, opened)
      }
    } catch (err) {
      if (run !== generation.current) return
      const { text, hint } = micError(err)
      fail(text, true, hint)
    }
  }

  const transcribe = async (samples: Float32Array, rate: number) => {
    const controller = new AbortController()
    request.current = controller
    const timer = setTimeout(() => controller.abort(new DOMException(`dictation.transcribe got no answer within ${transcribeTimeout / 1000} seconds`, 'TimeoutError')), transcribeTimeout)
    try {
      const { text } = await api.dictationTranscribe(base64(encodeWav(resampler(rate)(samples))), hintsNow(), controller.signal)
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
    show({ kind: session ? 'finishing' : 'transcribing' })
    setStatus(session ? 'Finishing' : 'Transcribing')
    try {
      const { samples, rate } = await recording.stop()
      if (run !== generation.current) return
      let words = session ? await session.finish() : null
      if (run !== generation.current) return
      stream.current = null
      if (words === null) {
        show({ kind: 'transcribing' })
        setStatus('Transcribing')
        words = await transcribe(samples, rate)
        if (run !== generation.current) return
      }
      if (!words) {
        dropLive()
        return fail('No speech was recognized.', false)
      }
      rebase()
      const box = latest.current.textarea.current
      const value = live.current ? selection.current.value : box?.value ?? ''
      // Text edited while recording moves the words: the caret the member left wins, else the end.
      const at = value === selection.current.value
        ? selection.current
        : box && document.activeElement === box ? { start: box.selectionStart, end: box.selectionEnd } : { start: value.length, end: value.length }
      const next = insertTranscript(value, words, at.start, at.end)
      putLive(null)
      latest.current.onInsert(next.body)
      show({ kind: 'idle' })
      setStatus('Dictation inserted')
      place(next.caret, next.caret)
    } catch (err) {
      if (run !== generation.current) return
      dropLive()
      fail(message(err))
    }
  }

  const cancel = () => {
    generation.current++
    capture.current?.cancel()
    capture.current = null
    request.current?.abort()
    if (dropLive()) place(selection.current.start, selection.current.end)
    show({ kind: 'idle' })
    setStatus('Dictation cancelled')
  }
  const latestActions = useRef({ stop, cancel, dropLive })
  latestActions.current = { stop, cancel, dropLive }

  const busy = phase.kind !== 'idle'
  useEffect(() => {
    if (!busy) return
    // Only an Escape meant for this box: one in a dialog, menu or another composer goes on to its owner.
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as Element | null
      if (event.key !== 'Escape' || (target !== latest.current.textarea.current && target?.closest('[data-dictation]') !== mine.current)) return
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
    const refuse = (event: Event) => event.preventDefault()
    locked.addEventListener('beforeinput', refuse)
    return () => locked.removeEventListener('beforeinput', refuse)
  }, [locked])

  const since = phase.kind === 'recording' ? phase.since : null
  useEffect(() => {
    if (since === null) return
    const tick = setInterval(() => {
      const elapsed = performance.now() - since
      if (elapsed >= maxSeconds * 1000) {
        void latestActions.current.stop()
        return
      }
      const level = capture.current?.level() ?? 0
      setMeter((current) => ({ elapsed, levels: [...current.levels, level].slice(-meterBars) }))
    }, meterMs)
    return () => clearInterval(tick)
  }, [since])

  useEffect(() => () => {
    generation.current++
    capture.current?.cancel()
    request.current?.abort()
    latestActions.current.dropLive()
    setDictationState(latest.current.textarea, { active: false, notice: null })
  }, [])

  const toggle = () => {
    if (phase.kind === 'recording') void stop()
    else if (phase.kind === 'idle') void start()
  }
  toggleRef.current = toggle
  useKeybindings('global', offered ? {
    dictation: (event) => {
      if (triggerFocusedDictation()) event.preventDefault()
    },
  } : {})
  useEffect(() => {
    if (!offered) return
    const box = textarea.current
    if (!box) return
    const action = () => toggleRef.current()
    dictationActions.set(box, action)
    return () => {
      if (dictationActions.get(box) === action) dictationActions.delete(box)
    }
  }, [offered, textarea])
  if (!offered) return null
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
    onPointerDown: (event: React.PointerEvent) => {
      if (event.button !== 0) return
      // Captured, so a hold released off the button still stops.
      event.currentTarget.setPointerCapture(event.pointerId)
      press.current = { at: performance.now(), started: phase.kind === 'idle', held: false }
      if (press.current.started) void start()
    },
    onPointerUp: release,
    onPointerCancel: release,
    onLostPointerCapture: release,
    onClick: (event: React.MouseEvent) => {
      const pointer = press.current
      press.current = null
      // A keyboard click has no detail and no press before it.
      if (event.detail === 0 || !(pointer?.started || pointer?.held)) toggle()
    },
    // Focus stays in the box, so a phone keeps its keyboard up while recording.
    onMouseDown: (event: React.MouseEvent) => event.preventDefault(),
    onContextMenu: (event: React.MouseEvent) => event.preventDefault(),
  }

  const pill = 'mr-2 min-w-28 justify-center gap-2 px-3 tabular-nums coarse:min-w-32'
  return (
    <span ref={mine} data-dictation className="inline-flex shrink-0">
      {phase.kind === 'recording' ? (
        <Button type="button" size="pill" variant="danger" aria-label="Dictate" aria-pressed hint={`Stop dictation, Escape cancels. Stops by itself at ${clock(maxSeconds * 1000)}.`} className={cn(pill, 'touch-none select-none')} {...handlers}>
          <Square className="fill-current" aria-hidden />
          <span aria-hidden className="flex h-4 items-center gap-0.5">
            {Array.from({ length: meterBars }, (_, i) => (
              <span
                key={i}
                data-slot="dictation-meter"
                className="h-full w-[3px] rounded-full bg-current transition-transform duration-75 motion-reduce:transition-none"
                style={{ transform: `scaleY(${0.35 + 0.65 * (meter.levels[i] ?? 0)})` }}
              />
            ))}
          </span>
          <span aria-hidden>{clock(meter.elapsed)}</span>
        </Button>
      ) : phase.kind !== 'idle' ? (
        <Button type="button" size="pill" variant="secondary" aria-label="Dictate" aria-pressed={phase.kind === 'starting'} aria-disabled hint="Escape cancels" className={cn(pill, 'aria-disabled:cursor-default aria-disabled:opacity-100')} {...handlers}>
          <LoaderCircle className="animate-spin motion-reduce:animate-none" aria-hidden />
          <span aria-hidden>{waiting[phase.kind]}</span>
        </Button>
      ) : (
        <Button type="button" size="icon-sm" variant="ghost" label="Dictate" aria-pressed={false} hint="Dictate: tap to start and stop, or hold to talk" className="touch-none text-text select-none" {...handlers}>
          <Mic />
        </Button>
      )}
      <span role="status" aria-live="polite" className="sr-only">{status}</span>
      {veil && <DictationVeil {...veil} />}
    </span>
  )
}
