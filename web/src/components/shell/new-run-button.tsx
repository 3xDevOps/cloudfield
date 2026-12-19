import { useEffect, useId, useRef, useState } from 'react'
import { Plus } from '@/components/icons'
import { type LastLaunch, quickLaunch, savedRefused, useLastLaunch } from '@/components/launch/quick-launch'
import { modeLabel } from '@/components/launch/modes'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { SlideOut, useLingering } from '@/components/ui/slide-out'
import { cn } from '@/lib/utils'

// Joined halves share an edge, so a pressed half changes its fill and never scales.
const half = 'h-(--row-height) pointer-fine:active:not-aria-disabled:scale-100 coarse:h-11 coarse:active:not-aria-disabled:brightness-100'

export function SplitNewRun({ blocked, shortcut, onOpen }: {
  blocked: string | null
  shortcut?: string
  onOpen: () => void
}) {
  const { last, saved } = useLastLaunch()
  const [busy, setBusy] = useState(false)
  const [previewTop, setPreviewTop] = useState<number | null>(null)
  const shownTop = useRef(0)
  if (previewTop !== null) shownTop.current = previewTop
  const quick = useRef<HTMLButtonElement>(null)
  const previewID = useId()
  const lingering = useLingering(previewTop !== null)

  const showPreview = () => {
    const button = quick.current
    if (!button) return
    const sidebar = document.getElementById('sidebar')
    setPreviewTop(button.getBoundingClientRect().top - (sidebar?.getBoundingClientRect().top ?? 0))
  }

  useEffect(() => {
    if (previewTop === null) return
    const onKey = (event: KeyboardEvent) => event.key === 'Escape' && setPreviewTop(null)
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [previewTop])

  const needsTask = last?.mode === 'headless'
  const launchQuick = async () => {
    if (blocked || busy || !last || !saved.fresh) return
    if (needsTask || savedRefused(last, saved.result)) {
      onOpen()
      return
    }
    setPreviewTop(null)
    setBusy(true)
    await quickLaunch(last, saved.result)
    setBusy(false)
  }

  return (
    <div role="group" aria-label="New session" className="flex min-w-0 flex-1 items-center gap-px">
      <Button
        hint={blocked ?? (shortcut ? `New session / ${shortcut}` : 'New session')}
        aria-disabled={blocked ? true : undefined}
        onClick={() => !blocked && onOpen()}
        className={cn(half, 'min-w-0 flex-1 justify-start gap-1.5 px-2.5', last && 'rounded-r-xs')}
      >
        <Plus className="size-3.75" />
        <span className="truncate">New session</span>
        {shortcut && <Kbd aria-hidden className="ml-auto coarse:hidden">{shortcut}</Kbd>}
      </Button>
      {last && (
        <>
          <Button
            ref={quick}
            aria-label={`Launch again: ${last.harness}, ${modeLabel(last.mode)}`}
            aria-disabled={blocked || !saved.fresh ? true : undefined}
            aria-describedby={lingering ? previewID : undefined}
            busy={busy}
            onClick={() => void launchQuick()}
            onPointerEnter={showPreview}
            onPointerLeave={() => setPreviewTop(null)}
            onFocus={(event) => event.currentTarget.matches(':focus-visible') && showPreview()}
            onBlur={() => setPreviewTop(null)}
            className={cn(half, 'w-(--row-height) rounded-l-xs px-0 coarse:w-11')}
          >
            <AgentGlyph agent={last.harness} className="size-3.5 text-on-accent" />
          </Button>
          {lingering && <LaunchPreview id={previewID} open={previewTop !== null} top={shownTop.current} last={last} needsTask={needsTask} />}
        </>
      )}
    </div>
  )
}

function LaunchPreview({ id, open, top, last, needsTask }: { id: string; open: boolean; top: number; last: LastLaunch; needsTask: boolean }) {
  return (
    <SlideOut open={open} top={top} width="16rem">
      <div id={id} role="tooltip" className="rounded-panel rounded-l-none border border-l-0 border-transparent bg-raised p-3 text-ui shadow-overlay">
        <p className="text-ui-sm text-muted">{needsTask ? 'Opens New session with your last launch' : 'Launches again with no task'}</p>
        <dl className="mt-2 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
          <dt className="text-muted">Agent</dt>
          <dd className="flex min-w-0 items-center gap-1.5"><AgentGlyph agent={last.harness} colored /><span className="truncate">{last.harness}</span></dd>
          <dt className="text-muted">Mode</dt>
          <dd>{modeLabel(last.mode)}</dd>
          <dt className="text-muted">Model</dt>
          <dd className="min-w-0 truncate">{last.model ?? 'Agent default'}</dd>
        </dl>
        {needsTask && <p className="mt-2 text-ui-sm text-muted">Background sessions need a task.</p>}
      </div>
    </SlideOut>
  )
}
