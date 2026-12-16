import { useRef, useState, type PointerEvent } from 'react'
import { Maximize2, Plus, ZoomIn, ZoomOut } from '@/components/icons'
import { usePicture } from '@/components/focus/picture'
import { deliveryLabel } from '@/components/palette/inject-dialog'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { Textarea } from '@/components/ui/textarea'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { useIsMobile } from '@/lib/breakpoints'
import { useElementSize } from '@/lib/hooks'
import type { DevArtifact } from '@/lib/types'

const steps = [1, 1.5, 2, 3]
/** How far, in CSS pixels, a press may move and still be a tap. */
const slop = 8

export interface Pin {
  x: number
  y: number
  note: string
}

/** Half a pin's 28 px, the size-7 of its mark. */
const pinRadius = 14
/** Centre to centre, in screen pixels at the current zoom, Add pin keeps a new pin this far from the others, with room for rounding to a pixel of the picture. */
const pinGap = 2 * pinRadius + 4

/** The capture pixel under a point of the picture as drawn in `box`, whatever its zoom; the edges clamp to the last pixel. */
export function pixelAt(clientX: number, clientY: number, box: { left: number; top: number; width: number; height: number }, width: number, height: number): { x: number; y: number } {
  const clamp = (n: number, size: number) => Math.min(size - 1, Math.max(0, Math.floor(n)))
  return { x: clamp(((clientX - box.left) / box.width) * width, width), y: clamp(((clientY - box.top) / box.height) * height, height) }
}

/** Numbered pins with a note each, and a note for the session, on a retained capture, sent to the session as one message from the person. */
export function Annotate({ runID, packetID, capture, session, open, onOpenChange, onOpenSession, client = api }: {
  runID: string
  packetID: string
  capture: DevArtifact
  /** The session's name, as the sent line says it. */
  session: string
  open: boolean
  onOpenChange: (open: boolean) => void
  onOpenSession: () => void
  client?: Api
}) {
  const { width, height } = capture
  const { loaded, retry } = usePicture(runID, open ? { packet_id: packetID, artifact_id: capture.id } : undefined)
  const [pins, setPins] = useState<Pin[]>([])
  const [note, setNote] = useState('')
  const [scale, setScale] = useState<number | null>(null)
  const [sending, setSending] = useState(false)
  const [error, setError] = useState<string>()
  // The pin whose mark or note has the focus, or was last pressed; both are marked.
  const [active, setActive] = useState<number | null>(null)
  // The notes as they would be sent. Each keeps its key and what reached the session, so the same notes post once
  // whatever edits came between, and other notes are a new message.
  const payload = JSON.stringify([pins, note])
  const keys = useRef(new Map<string, string>())
  const [outcomes, setOutcomes] = useState(new Map<string, { text: string; reached: boolean }>())
  const sent = outcomes.get(payload)
  // Notes that reached the session are done: they stay as sent, and the dialog only closes or opens the session.
  const done = sent?.reached === true
  const marked = done ? null : active
  const picture = useRef<HTMLDivElement>(null)
  // The pin one pointer drags; any other pointer moves nothing.
  const dragging = useRef<{ pointer: number; index: number } | null>(null)
  // Where one pointer's press on the picture began, and the capture pixel under it then; it places a pin on that pixel
  // only if it ends there, so a pan places none, and a second pointer, as in a pinch, ends it.
  const pressed = useRef<{ pointer: number; x: number; y: number; pixel: { x: number; y: number } } | null>(null)
  // The pin a touch or pen tap just placed. The mousedown the browser makes from that tap comes after it, on the
  // new pin under the finger, and would take the focus from its note.
  const tapped = useRef<number | null>(null)
  const notes = useRef<(HTMLTextAreaElement | null)[]>([])
  const marks = useRef<(HTMLButtonElement | null)[]>([])
  const phone = useIsMobile()
  const [area, room] = useElementSize<HTMLDivElement>()
  const fit = room.width && room.height ? Math.min(room.width / width, room.height / height) : undefined
  const shown = scale ?? fit
  const at = scale === null ? -1 : steps.indexOf(scale)
  const larger = scale === null ? (fit === undefined ? undefined : steps.find((step) => step > fit)) : steps[at + 1]
  const smaller = scale === null ? (fit === undefined ? undefined : steps.filter((step) => step < fit).at(-1)) : steps[at - 1]

  const edit = (next: Pin[], nextNote = note) => {
    // The notes being sent, or that reached the session, are the ones the result is about.
    if (sending || done) return
    setPins(next)
    setNote(nextNote)
    setError(undefined)
  }
  const pixel = (event: PointerEvent) => pixelAt(event.clientX, event.clientY, picture.current!.getBoundingClientRect(), width, height)
  const move = (index: number, x: number, y: number) =>
    edit(pins.map((pin, i) => (i === index ? { ...pin, x: Math.min(width - 1, Math.max(0, x)), y: Math.min(height - 1, Math.max(0, y)) } : pin)))
  const remove = (index: number) => {
    setActive(null)
    edit(pins.filter((_, i) => i !== index))
  }
  // A new pin's note takes the focus, scrolled into the list below the picture on a phone; Add pin on a wider
  // screen focuses the pin itself, for the arrow keys.
  const place = (pin: Pin, focusPin: boolean) => {
    const index = pins.length
    edit([...pins, pin])
    requestAnimationFrame(() => {
      if (focusPin && !phone) return marks.current[index]?.focus()
      const field = notes.current[index]
      if (phone) field?.closest('li')?.scrollIntoView({ block: 'nearest' })
      field?.focus({ preventScroll: phone })
    })
  }
  // For the keyboard: a pin at the centre of the part of the picture in view.
  const addPin = () => {
    const view = picture.current!.parentElement!.getBoundingClientRect()
    const drawn = picture.current!.getBoundingClientRect()
    const left = Math.max(view.left, drawn.left)
    const top = Math.max(view.top, drawn.top)
    const right = Math.min(view.right, drawn.right)
    const bottom = Math.min(view.bottom, drawn.bottom)
    const cx = (left + right) / 2
    const cy = (top + bottom) / 2
    const onScreen = pins.map((p) => ({ x: drawn.left + ((p.x + 0.5) / width) * drawn.width, y: drawn.top + ((p.y + 0.5) / height) * drawn.height }))
    const free = (sx: number, sy: number) =>
      sx - pinRadius >= left && sx + pinRadius <= right && sy - pinRadius >= top && sy + pinRadius <= bottom &&
      onScreen.every((p) => Math.hypot(p.x - sx, p.y - sy) >= pinGap)
    const rings = [[0, 0], ...Array.from({ length: 8 }, (_, k) => k + 1).flatMap((k) => [[k, 0], [0, k], [-k, 0], [0, -k], [k, k], [-k, k], [k, -k], [-k, -k]])]
    const [dx, dy] = rings.find(([dx, dy]) => free(cx + dx * pinGap, cy + dy * pinGap)) ?? [0, 0]
    const { x, y } = pixelAt(cx + dx * pinGap, cy + dy * pinGap, drawn, width, height)
    place({ x, y, note: '' }, true)
  }
  const send = async () => {
    const drafted = payload
    const key = keys.current.get(drafted) ?? crypto.randomUUID()
    keys.current.set(drafted, key)
    const setSent = (text: string, reached = true) => setOutcomes((was) => new Map(was).set(drafted, { text, reached }))
    setSending(true)
    setError(undefined)
    try {
      const result = await client.runCaptureFeedback({ run_id: runID, evidence_packet_id: packetID, artifact_id: capture.id, pins, note: note || undefined, idempotency_key: key })
      const label = deliveryLabel(result)
      const reason = result.message.failure?.message
      if (result.receipt === 'not_sent' || result.message.state === 'not_sent') {
        // Surely not delivered: the draft stays, and a new try is a new message.
        keys.current.delete(drafted)
        setError(reason ? `${label}: ${reason}` : label)
      } else if (result.receipt === 'uncertain' || result.message.state === 'uncertain') {
        setSent(`${label}${reason ? `: ${reason}` : ''}. Check ${session} before sending again.`, false)
      } else if (label === 'Sent') {
        setSent(`Sent to ${session}`)
      } else if (label === 'queued') {
        setSent(`Queued for ${session}`)
      } else {
        setSent(`${session}: ${label}`)
      }
    } catch (err) {
      setError(message(err))
    } finally {
      setSending(false)
    }
  }

  // The result of a send always shows: while it runs, the dialog neither closes nor zooms.
  return (
    <Dialog open={open} onOpenChange={(next) => !sending && onOpenChange(next)}>
      <DialogContent className="flex h-dvh w-screen max-w-none flex-col gap-0 overflow-hidden p-0 md:h-[90dvh] md:w-[min(90rem,94vw)]">
        <div className="border-b border-seam px-4 py-3 pr-12">
          <DialogTitle className="text-ui font-medium">Notes on this capture</DialogTitle>
          <DialogDescription className="text-ui-sm text-muted">
            <span className="md:hidden">Tap the picture to place a pin.</span>
            <span className="hidden md:inline">Click the picture to place a pin.</span>
          </DialogDescription>
        </div>
        <div className="flex min-h-0 flex-1 flex-col md:flex-row">
          <div className="flex min-h-0 flex-1 flex-col">
            <div ref={area} className="min-h-0 flex-1 overflow-auto bg-canvas">
              {loaded && 'url' in loaded && shown ? (
                <div
                  ref={picture}
                  data-testid="annotate-picture"
                  className="relative cursor-crosshair"
                  style={{ width: width * shown, height: height * shown }}
                  onPointerDown={(event) => {
                    tapped.current = null
                    if (event.target !== event.currentTarget && !(event.target instanceof HTMLImageElement)) return
                    if (pressed.current || dragging.current) {
                      pressed.current = null
                      return
                    }
                    pressed.current = { pointer: event.pointerId, x: event.clientX, y: event.clientY, pixel: pixel(event) }
                  }}
                  onPointerMove={(event) => {
                    const start = pressed.current
                    if (start?.pointer === event.pointerId && Math.hypot(event.clientX - start.x, event.clientY - start.y) > slop) pressed.current = null
                    if (dragging.current?.pointer !== event.pointerId) return
                    const { x, y } = pixel(event)
                    move(dragging.current.index, x, y)
                  }}
                  onPointerUp={(event) => {
                    if (dragging.current?.pointer === event.pointerId) dragging.current = null
                    const start = pressed.current
                    if (start?.pointer !== event.pointerId) return
                    pressed.current = null
                    if (Math.hypot(event.clientX - start.x, event.clientY - start.y) > slop) return
                    if (event.pointerType !== 'mouse') tapped.current = pins.length
                    place({ ...start.pixel, note: '' }, false)
                  }}
                  onPointerCancel={(event) => {
                    pressed.current = null
                    if (dragging.current?.pointer === event.pointerId) dragging.current = null
                  }}
                >
                  <img src={loaded.url} alt="The capture" draggable={false} className="size-full select-none" />
                  {pins.map((pin, i) => (
                    <Button
                      key={i}
                      ref={(node) => { marks.current[i] = node }}
                      type="button"
                      aria-label={`Pin ${i + 1}: ${pin.note}`}
                      data-active={marked === i || undefined}
                      onFocus={() => setActive(i)}
                      className="absolute size-7 data-active:ring-2 data-active:ring-text -translate-x-1/2 touch-none -translate-y-1/2 rounded-full border-2 border-canvas bg-accent px-0 text-ui-sm text-on-accent hover:not-aria-disabled:bg-accent coarse:size-7 coarse:px-0"
                      style={{ left: `${((pin.x + 0.5) / width) * 100}%`, top: `${((pin.y + 0.5) / height) * 100}%` }}
                      onPointerDown={(event) => {
                        event.stopPropagation()
                        tapped.current = null
                        setActive(i)
                        if (pressed.current || dragging.current) {
                          pressed.current = null
                          return
                        }
                        event.currentTarget.parentElement?.setPointerCapture(event.pointerId)
                        dragging.current = { pointer: event.pointerId, index: i }
                      }}
                      onMouseDown={(event) => {
                        if (tapped.current !== i) return
                        tapped.current = null
                        event.preventDefault()
                      }}
                      onKeyDown={(event) => {
                        const by = event.shiftKey ? 10 : 1
                        const delta = { ArrowLeft: [-by, 0], ArrowRight: [by, 0], ArrowUp: [0, -by], ArrowDown: [0, by] }[event.key]
                        if (delta) {
                          event.preventDefault()
                          move(i, pin.x + delta[0], pin.y + delta[1])
                        } else if (event.key === 'Delete' || event.key === 'Backspace') {
                          event.preventDefault()
                          remove(i)
                        }
                      }}
                    >
                      {i + 1}
                    </Button>
                  ))}
                </div>
              ) : loaded && 'error' in loaded ? (
                <div role="alert" className="flex size-full flex-col items-center justify-center gap-2 p-4 text-center text-ui-sm text-muted">
                  <p className="text-text">{loaded.denied ? 'You can’t view this picture.' : 'Could not load this picture'}</p>
                  <p className="break-words">{loaded.error}</p>
                  {!loaded.denied && <Button size="sm" variant="secondary" className="h-11 px-3" onClick={retry}>Retry</Button>}
                </div>
              ) : (
                <p role="status" className="grid size-full place-items-center text-ui-sm text-muted">Loading picture…</p>
              )}
            </div>
            <div className="flex items-center gap-2 border-t border-seam px-4 py-2">
              <Button variant="secondary" size="icon" label="Zoom out" className="size-11" disabled={sending || smaller === undefined} onClick={() => smaller !== undefined && setScale(smaller)}><ZoomOut /></Button>
              <span aria-live="polite" className="w-12 text-center text-ui-sm text-text tabular-nums">{shown ? `${Math.round(shown * 100)}%` : 'Fit'}</span>
              <Button variant="secondary" size="icon" label="Zoom in" className="size-11" disabled={sending || larger === undefined} onClick={() => larger !== undefined && setScale(larger)}><ZoomIn /></Button>
              <Button variant="secondary" aria-pressed={scale === null} className="h-11 px-3 aria-pressed:border-accent aria-pressed:bg-accent-soft aria-pressed:hover:not-aria-disabled:bg-accent-soft" disabled={sending} onClick={() => setScale(null)}><Maximize2 aria-hidden className="size-4" />Fit</Button>
              <Button variant="secondary" className="ml-auto h-11 px-3" disabled={sending || done || !(loaded && 'url' in loaded && shown)} onClick={addPin}><Plus aria-hidden className="size-4" />Add pin</Button>
            </div>
          </div>
          <div className="flex max-h-[45dvh] flex-col border-t border-seam md:max-h-none md:w-80 md:border-t-0 md:border-l">
            <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-4">
              <ol className="space-y-3">
                {pins.map((pin, i) => (
                  <li key={i} data-active={marked === i || undefined} className="space-y-1 rounded-control data-active:bg-accent-soft data-active:outline-4 data-active:outline-accent-soft data-active:outline-solid">
                    <div className="flex items-center justify-between gap-2">
                      <label htmlFor={`pin-note-${i}`} className="text-ui-sm font-medium">{`Pin ${i + 1}`}</label>
                      <span className="flex items-center gap-1">
                        {!done && (
                          <>
                            <Button size="sm" variant="ghost" className="h-11 px-3 md:hidden" onClick={() => notes.current[i]?.blur()}>Done</Button>
                            <Button size="sm" variant="ghost" className="h-11 px-3" disabled={sending} onClick={() => remove(i)}>Remove</Button>
                          </>
                        )}
                      </span>
                    </div>
                    <Textarea
                      id={`pin-note-${i}`}
                      ref={(node) => { notes.current[i] = node }}
                      rows={2}
                      placeholder="What is wrong here?"
                      disabled={sending}
                      readOnly={done}
                      value={pin.note}
                      onFocus={() => setActive(i)}
                      onChange={(event) => edit(pins.map((p, j) => (j === i ? { ...p, note: event.target.value } : p)))}
                    />
                  </li>
                ))}
              </ol>
              <div className="space-y-1">
                <label htmlFor="capture-note" className="text-ui-sm font-medium">Note for the session</label>
                <Textarea id="capture-note" rows={3} disabled={sending} readOnly={done} value={note} onChange={(event) => edit(pins, event.target.value)} />
              </div>
              {error && <p role="alert" className="break-words text-ui-sm text-state-failed">{error}</p>}
              {sent && !done && (
                <p role="status" className="flex flex-wrap items-center gap-2 text-ui-sm">
                  {sent.text}
                  <Button size="sm" variant="secondary" className="h-11 px-3" onClick={onOpenSession}>Open session</Button>
                </p>
              )}
            </div>
            <div data-slot="annotate-footer" className="flex flex-wrap items-center justify-end gap-2 border-t border-seam p-4">
              {done ? (
                <>
                  <p role="status" className="w-full min-w-0 break-words text-ui-sm font-medium text-state-done">{sent.text}</p>
                  <div className="flex gap-2">
                    <Button variant="secondary" className="h-11 px-3" onClick={onOpenSession}>Open session</Button>
                    <Button className="h-11 px-3" onClick={() => onOpenChange(false)}>Close</Button>
                  </div>
                </>
              ) : (
                <>
                  <Button variant="secondary" className="h-11 px-3" disabled={sending} onClick={() => onOpenChange(false)}>Cancel</Button>
                  <Button className="h-11 px-3" disabled={sending || sent !== undefined} onClick={() => void send()}>Send to session</Button>
                </>
              )}
            </div>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}
