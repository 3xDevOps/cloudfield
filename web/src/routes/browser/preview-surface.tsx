import { useEffect, useImperativeHandle, useLayoutEffect, useRef } from 'react'
import type { Ref, RefObject } from 'react'
import { message } from '@/lib/format'
import { useElementSize } from '@/lib/hooks'
import type { DevBrowserFrameMetadata, DevBrowserPage, DevControlFence } from '@/lib/types'
import { framePoint } from './frames'
import { disableGuest, type PreviewHost } from './preview-host'
import type { BrowserPick, BrowserSurfaceHandle } from './surface'

const lineHeight = 16
/** A wheel can take this long to start moving the page. */
const restAfter = 100

/**
 * The page itself, on this computer. While nobody else drives, its own
 * Chromium takes every click, key and wheel directly; using it takes the
 * lease behind the input rather than before it, so the first one lands.
 */
export function PreviewSurface({ ref, host, runID, page, free, acquire, pick, onBlocked, onError }: {
  ref: Ref<BrowserSurfaceHandle>
  host: PreviewHost
  runID: string
  page: DevBrowserPage
  /** Nobody else holds the lease, or is about to. */
  free: boolean
  acquire: () => Promise<DevControlFence | null>
  pick?: RefObject<BrowserPick | null>
  onBlocked: () => void
  onError: (text: string) => void
}) {
  const [pane, size] = useElementSize<HTMLDivElement>()
  const guest = host.selectedTab(page)?.guest
  const interactive = Boolean(free && !pick && guest)
  const latest = useRef({ acquire, onError, page })
  latest.current = { acquire, onError, page }
  const wheeled = useRef(0)
  const scrolling = useRef<Promise<void> | null>(null)
  const frame = (): DevBrowserFrameMetadata | null => {
    const shown = host.selectedTab(page)?.page
    if (!shown || shown.page_revision !== page.page_revision) return null
    return { ...shown, run_id: runID, timestamp: new Date().toISOString(), mime_type: 'image/png', sequence: page.page_revision }
  }
  const show = () => {
    const current = frame()
    if (current) pick?.current?.frame(current)
  }
  useImperativeHandle(ref, () => ({
    focus: () => { if (interactive) guest?.focus() },
    idle: () => true,
    lift: async () => {},
    frame,
    snapshot: () => host.snapshot(page),
    inspect: (point) => host.inspect(page, point),
  }))
  useLayoutEffect(() => {
    if (!guest) return
    const scale = Math.min(1, size.width / page.width, size.height / page.height)
    Object.assign(guest.style, {
      visibility: 'visible', left: '50%', top: '50%', width: `${page.width}px`, height: `${page.height}px`,
      transform: `translate(-50%, -50%) scale(${scale})`,
    })
    return () => { guest.style.visibility = 'hidden' }
  }, [guest, size.width, size.height, page.width, page.height])
  useLayoutEffect(() => {
    if (!guest || !interactive) return
    guest.inert = false
    guest.style.pointerEvents = 'auto'
    const use = () => void latest.current.acquire().catch((cause: unknown) => latest.current.onError(message(cause)))
    guest.addEventListener('focus', use)
    return () => {
      guest.removeEventListener('focus', use)
      disableGuest(guest)
    }
  }, [guest, interactive])
  // The page may have scrolled under the pointer since it was last read.
  const picking = Boolean(pick)
  useEffect(() => {
    if (picking) void host.sync(latest.current.page).then(show, () => {})
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [host, picking, page.page_id, page.page_revision, page.viewport_id])

  const point = (event: React.MouseEvent<HTMLDivElement>) => {
    const current = frame()
    return current && framePoint(current, event.currentTarget.getBoundingClientRect(), event.clientX, event.clientY)
  }
  /** Keeps the marks on their elements until the page comes to rest. */
  const follow = async () => {
    for (let last = ''; ;) {
      const { page: now } = await host.sync(latest.current.page)
      show()
      const place = `${now.scroll_x} ${now.scroll_y}`
      if (place === last && performance.now() - wheeled.current > restAfter) return
      last = place
      await new Promise((resolve) => requestAnimationFrame(resolve))
    }
  }
  return <div ref={pane} className={`absolute inset-0 ${interactive ? 'pointer-events-none' : pick ? 'cursor-crosshair' : ''}`}
    onPointerMove={(event) => pick?.current?.hover(point(event))}
    onPointerLeave={() => pick?.current?.hover(null)}
    onWheel={(event) => {
      const at = free && pick ? point(event) : null
      if (!at) return
      const unit = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? lineHeight : event.deltaMode === WheelEvent.DOM_DELTA_PAGE ? page.height : 1
      pick?.current?.hover(null)
      wheeled.current = performance.now()
      const failed = (cause: unknown) => onError(message(cause))
      void host.wheel(page, at, { x: event.deltaX * unit, y: event.deltaY * unit })?.catch(failed)
      // A page that moved on or closed has no marks left to follow.
      scrolling.current ??= follow().catch(() => {}).finally(() => { scrolling.current = null })
    }}
    onClick={(event) => {
      const at = point(event)
      if (!guest || !at) return
      if (!pick) return onBlocked()
      void (scrolling.current ?? host.sync(page).then(show)).then(() => pick.current?.select(at), (cause: unknown) => onError(message(cause)))
    }} />
}
