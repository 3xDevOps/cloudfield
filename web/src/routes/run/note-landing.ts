import { useCallback, useEffect, useRef, useState, type RefObject } from 'react'
import { flash } from '@/lib/motion'
import { markMentionsSeen } from '@/routes/needs-you/attention'
import type { RunRoom } from '@/routes/run/room'
import { useStore } from '@/store'
import type { MessageLanding } from '@/store/collaboration'

const presses = ['wheel', 'touchstart', 'pointerdown', 'keydown']

/** Centres `el` in the scroller it is in and focuses it. `scrollIntoView` would also move every clipped ancestor. */
export function bringIntoView(el: HTMLElement) {
  let scroller = el.parentElement
  while (scroller && !/auto|scroll/.test(getComputedStyle(scroller).overflowY)) scroller = scroller.parentElement
  if (scroller) {
    const own = el.getBoundingClientRect()
    scroller.scrollTop += own.top - scroller.getBoundingClientRect().top - Math.max(0, (scroller.clientHeight - own.height) / 2)
  }
  el.focus({ preventScroll: true })
}

/** Calls `land`, set while a jump ends at this row, once the row is laid out. */
export function useLandOn(row: RefObject<HTMLElement | null>, land: ((row: HTMLElement) => void) | undefined) {
  useEffect(() => {
    if (!land) return
    // Before the next paint: rows that mount with this one clamp their text in a second pass, which moves it.
    const frame = requestAnimationFrame(() => land(row.current!))
    return () => cancelAnimationFrame(frame)
  }, [land])
}

/**
 * The message a link or a mention opened the session at, while it is still to be brought into view: `id` names it,
 * `land` is for the note that draws it, `settle` ends a jump made another way, `here` says the store holds it, and `gone`
 * that it is no longer in the session.
 * Notes serve the notes and Chat (`chat`) the messages to the agent. Only an `active` one serves it, so of several
 * mounted ones the one the route opened. A message the store does not hold yet is looked for in a fresh read of the
 * newest messages, then page by page in the older ones; a failed read stops there until its Retry.
 */
export function useMessageLanding(runID: string, active: boolean, room: RunRoom, showOlder: () => unknown, chat = false) {
  const landing = useStore((s) => (active && (s.messageLandings[runID]?.kind === 'steer_request') === chat ? s.messageLandings[runID] : undefined))
  const id = landing?.messageID
  const here = useStore((s) => {
    const messages = s.roomMessages[runID] ?? []
    const message = messages.find((m) => m.id === id)
    // A reply is drawn under its question.
    return message !== undefined && (message.kind !== 'reply' || messages.some((m) => m.id === message.correlation_id))
  })
  /** Deleted, or taken back by its author; a message the server cancelled says why and stays. Or shown in the other place, when a link did not say which. */
  const deleted = useStore((s) => id !== undefined && (s.deletedRoomIDs[runID]?.has(id) === true ||
    s.roomMessages[runID]?.some((m) => m.id === id && ((m.kind === 'steer_request') !== chat || (m.state === 'cancelled' && !m.failure))) === true))
  const pagination = useStore((s) => s.roomPagination[runID])
  const loading = useStore((s) => s.roomLoading[runID] === true)
  const error = useStore((s) => s.roomError[runID])
  const [gone, setGone] = useState(false)
  /** The landing the newest messages were read again for. */
  const [reread, setReread] = useState<MessageLanding>()
  const reading = useRef(false)
  /** The cursors read for this landing, so a server that repeats one cannot loop. */
  const walked = useRef(new Set<string>())

  const settle = useCallback(() => {
    useStore.getState().landOnMessage(runID, undefined)
    if (id !== undefined) void markMentionsSeen([id])
  }, [runID, id])

  // Not seen: a link can name a message of another session, whose mention nobody read.
  const miss = useCallback(() => {
    setGone(true)
    useStore.getState().landOnMessage(runID, undefined)
  }, [runID])

  useEffect(() => {
    if (id === undefined) return
    setGone(false)
    walked.current.clear()
    const cancel = (event: Event) => {
      // Retry goes on with the landing; a press on it, or a key on the way to it, does not give that up.
      if ((event as KeyboardEvent).repeat || (event.target instanceof Element && event.target.closest('[data-landing-retry]'))) return
      useStore.getState().landOnMessage(runID, undefined)
    }
    for (const press of presses) window.addEventListener(press, cancel, { capture: true, passive: true })
    return () => {
      for (const press of presses) window.removeEventListener(press, cancel, { capture: true })
    }
  }, [runID, landing])

  useEffect(() => {
    if (id === undefined) return
    if (deleted) return miss()
    if (here) return
    if (error !== undefined) return walked.current.clear()
    const { roomLoading, roomNextBefore } = useStore.getState()
    if (roomLoading[runID] || !pagination?.initialized) return
    if (reread !== landing) {
      if (reading.current) return
      reading.current = true
      void room.refresh().then(() => {
        reading.current = false
        if (useStore.getState().roomError[runID] === undefined) setReread(landing)
      })
      return
    }
    const cursor = roomNextBefore[runID]
    if (pagination.exhausted || cursor === undefined || walked.current.has(cursor)) return miss()
    walked.current.add(cursor)
    void showOlder()
  }, [runID, landing, here, deleted, error, loading, pagination, reread])

  const land = useCallback((row: HTMLElement) => {
    bringIntoView(row)
    flash(row)
    settle()
  }, [settle])

  return { id, here: here && !deleted, land, settle, miss, gone, dismiss: () => setGone(false) }
}

export type NoteLanding = ReturnType<typeof useMessageLanding>
