import { useState, type RefObject } from 'react'
import { GitCommitHorizontal, Maximize2, Monitor, Smartphone, ZoomIn, ZoomOut } from '@/components/icons'
import type { Choice, Viewport } from '@/components/focus/decisions'
import { usePicture } from '@/components/focus/picture'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { useElementSize } from '@/lib/hooks'
import type { QuestionPicture } from '@/lib/types'

const steps = [1, 1.5, 2, 3]
const panBy = 48

/** A picture at full size: zoom by steps or fit, pan by keyboard, and switch to the option's other size. Escape closes it and returns focus to the control that opened it. */
export function Zoom({ runID, choice, start, open, onOpenChange, opener }: {
  runID: string
  choice: Choice
  start: { viewport: Viewport; picture: QuestionPicture }
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Takes focus back on close: the dialog has no trigger of its own to return it to. */
  opener: RefObject<HTMLButtonElement | null>
}) {
  const [viewport, setViewport] = useState(start.viewport)
  const shown = (size: Viewport) => choice.pictures[size].filter((picture) => !picture.expired)
  const picture: QuestionPicture | undefined = viewport === start.viewport
    ? shown(viewport).find((p) => p.packet_id === start.picture.packet_id && p.artifact_id === start.picture.artifact_id) ?? shown(viewport)[0]
    : shown(viewport)[0]
  const { loaded, retry } = usePicture(runID, open ? picture : undefined)
  const [scale, setScale] = useState<number | null>(null)
  const key = picture && `${picture.packet_id}/${picture.artifact_id}`
  // Kept per capture: another one's size until this one loads would give Fit and its steps the wrong scale.
  const [natural, setNatural] = useState<{ key: string; width: number; height: number }>()
  const own = natural?.key === key ? natural : undefined
  const other: Viewport = viewport === 'desktop' ? 'phone' : 'desktop'
  const OtherIcon = other === 'desktop' ? Monitor : Smartphone
  const width = picture?.width ?? own?.width
  const height = picture?.height ?? own?.height
  const at = scale === null ? -1 : steps.indexOf(scale)
  const [area, room] = useElementSize<HTMLDivElement>()
  const fit = width && height && room.width && room.height ? Math.round(Math.min(room.width / width, room.height / height) * 100) : undefined
  // From Fit, the steps go on from the size Fit shows, so they wait until it is known.
  const larger = scale === null ? (fit === undefined ? undefined : steps.find((step) => step * 100 > fit)) : steps[at + 1]
  const smaller = scale === null ? (fit === undefined ? undefined : steps.filter((step) => step * 100 < fit).at(-1)) : steps[at - 1]
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        onCloseAutoFocus={(event) => {
          event.preventDefault()
          opener.current?.focus()
        }}
        className="flex h-dvh w-screen max-w-none flex-col gap-0 overflow-hidden p-0 md:h-[90dvh] md:w-[min(90rem,94vw)]">
        <div className="border-b border-seam px-4 py-3 pr-12">
          <DialogTitle className="text-ui font-medium">{`${choice.letter} · ${choice.label}`}</DialogTitle>
          <p className="flex flex-wrap items-center gap-x-2 text-ui-sm text-muted">
            <span>{[viewport === 'desktop' ? 'Desktop' : 'Phone', width && height ? `${width} × ${height}` : undefined, picture && !(picture.verified && picture.revision) ? 'Revision unknown' : undefined].filter(Boolean).join(' · ')}</span>
            {picture?.verified && picture.revision && <span className="flex items-center gap-1 font-mono"><span aria-hidden className="font-sans">·</span><GitCommitHorizontal aria-hidden className="size-3.5" />{picture.revision.slice(0, 7)}</span>}
          </p>
          <DialogDescription className="sr-only">Use the arrow keys to pan.</DialogDescription>
        </div>
        <div
          ref={area}
          tabIndex={0}
          aria-label={`${choice.letter}, ${choice.label}, ${viewport === 'desktop' ? 'Desktop' : 'Phone'} picture, zoomed`}
          className="min-h-0 flex-1 overflow-auto bg-canvas outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:ring-inset"
          onKeyDown={(event) => {
            const delta = { ArrowLeft: [-panBy, 0], ArrowRight: [panBy, 0], ArrowUp: [0, -panBy], ArrowDown: [0, panBy] }[event.key]
            if (!delta) return
            event.preventDefault()
            event.currentTarget.scrollBy({ left: delta[0], top: delta[1] })
          }}
        >
          {!picture ? (
            <p role="status" className="grid size-full place-items-center p-4 text-center text-ui-sm text-muted">This picture has expired.</p>
          ) : loaded && 'url' in loaded ? (
            <img
              src={loaded.url}
              alt={picture.alt}
              onLoad={(event) => setNatural({ key: key!, width: event.currentTarget.naturalWidth, height: event.currentTarget.naturalHeight })}
              className={scale === null ? 'size-full object-contain' : 'max-w-none'}
              style={scale !== null && width ? { width: width * scale } : undefined}
            />
          ) : loaded ? (
            <div role="alert" className="flex size-full flex-col items-center justify-center gap-2 p-4 text-center text-ui-sm text-muted">
              <p className="text-text">{loaded.denied ? 'You can’t view this picture.' : 'Could not load this picture'}</p>
              <p className="break-words">{loaded.error}</p>
              {!loaded.denied && <Button size="sm" variant="secondary" className="h-11 px-3" onClick={retry}>Retry</Button>}
            </div>
          ) : (
            <p role="status" className="grid size-full place-items-center text-ui-sm text-muted">Loading picture…</p>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2 border-t border-seam px-4 py-2">
          <p className="min-w-0 basis-full text-ui-sm text-muted md:basis-0 md:flex-1">{picture?.caption}</p>
          <Button variant="secondary" size="icon" label="Zoom out" className="size-11" disabled={smaller === undefined} onClick={() => smaller !== undefined && setScale(smaller)}><ZoomOut /></Button>
          <span aria-live="polite" className="w-12 text-center text-ui-sm text-text tabular-nums">{scale === null ? (fit ? `${fit}%` : 'Fit') : `${scale * 100}%`}</span>
          <Button variant="secondary" size="icon" label="Zoom in" className="size-11" disabled={larger === undefined} onClick={() => larger !== undefined && setScale(larger)}><ZoomIn /></Button>
          <Button variant="secondary" className="h-11 px-3" disabled={scale === null} onClick={() => setScale(null)}><Maximize2 aria-hidden className="size-4" />Fit</Button>
          {shown(other).length > 0 && (
            <Button variant="secondary" className="ml-auto h-11 px-3" onClick={() => setViewport(other)}>
              <OtherIcon aria-hidden className="size-4" />
              {other === 'desktop' ? 'Desktop' : 'Phone'}
            </Button>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}
