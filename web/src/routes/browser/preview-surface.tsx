import { useImperativeHandle, useLayoutEffect } from 'react'
import type { Ref, RefObject } from 'react'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { useElementSize } from '@/lib/hooks'
import type { DevBrowserFrameMetadata, DevBrowserPage, DevControlFence } from '@/lib/types'
import { framePoint } from './frames'
import { disableGuest, type PreviewHost } from './preview-host'
import type { BrowserPick, BrowserSurfaceHandle } from './surface'

export function PreviewSurface({ ref, host, runID, page, control, free, paused, acquire, pick, onBlocked, onError }: {
  ref: Ref<BrowserSurfaceHandle>
  host: PreviewHost
  runID: string
  page: DevBrowserPage
  control: DevControlFence | null
  free: boolean
  paused: boolean
  acquire: () => Promise<DevControlFence | null>
  pick?: RefObject<BrowserPick | null>
  onBlocked: () => void
  onError: (text: string) => void
}) {
  const [pane, size] = useElementSize<HTMLDivElement>()
  const tab = host.selectedTab(page)
  const guest = tab?.guest
  const interactive = Boolean(control && !paused && !pick && guest)
  const frame = (): DevBrowserFrameMetadata | null => {
    const shown = host.selectedTab(page)?.page
    if (!shown || shown.page_revision !== page.page_revision || shown.viewport_id !== page.viewport_id) return null
    return { ...shown, run_id: runID, timestamp: new Date().toISOString(), mime_type: 'image/png', sequence: page.page_revision }
  }
  useImperativeHandle(ref, () => ({
    focus: () => { if (interactive) guest?.focus() },
    idle: () => true,
    lift: async () => { guest?.blur() },
    frame,
    snapshot: () => host.snapshot(page),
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
    if (!guest) return
    if (interactive) {
      guest.inert = false
      guest.style.pointerEvents = 'auto'
    } else disableGuest(guest)
    return () => disableGuest(guest)
  }, [guest, interactive, control?.control_generation])
  useLayoutEffect(() => {
    const current = frame()
    if (current) pick?.current?.frame(current)
  }, [page, pick])

  const point = (event: React.MouseEvent<HTMLDivElement>) => {
    const current = frame()
    return current && framePoint(current, event.currentTarget.getBoundingClientRect(), event.clientX, event.clientY)
  }
  return <div ref={pane} className={`absolute inset-0 ${interactive ? 'pointer-events-none' : pick ? 'cursor-crosshair' : ''}`}
    onPointerMove={(event) => pick?.current?.hover(point(event))}
    onPointerLeave={() => pick?.current?.hover(null)}
    onClick={(event) => {
      if (paused || !guest) return
      const at = point(event)
      if (!at) return
      if (pick) { pick.current?.select(at); return }
      if (!free) { onBlocked(); return }
      // The first click takes the lease. Subsequent input goes directly to
      // Chromium, not through SSH. Replay only against that exact viewport.
      void acquire().then(async (lease) => {
        if (!lease || host.selectedTab(page)?.guest !== guest || !frame()) return
        await api.devBrowserAction({ run_id: runID, ...lease, session_id: page.session_id, page_id: page.page_id, page_revision: page.page_revision, viewport_id: page.viewport_id, action: 'pointer', phase: 'click', button: 'left', ...at })
        if (!guest.inert) guest.focus()
      }).catch((cause: unknown) => onError(message(cause)))
    }} />
}
