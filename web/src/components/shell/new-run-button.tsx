import { useEffect, useId, useRef, useState } from 'react'
import { FilePen, Plus } from '@/components/icons'
import { type LastLaunch, quickLaunch, savedRefused, useLastLaunch } from '@/components/launch/quick-launch'
import { modeLabel } from '@/components/launch/modes'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { SlideOut, useLingering } from '@/components/ui/slide-out'
import { canLaunch, launchBlocked } from '@/lib/commands'
import { shortcutLabel } from '@/lib/keybindings'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useCapability, useSelfRole } from '@/store/hooks'

// Joined halves share an edge, so a pressed half changes its fill and never scales.
const half = 'pointer-fine:active:not-aria-disabled:scale-100 coarse:h-11 coarse:active:not-aria-disabled:brightness-100'
// The page's own Launch is its one ink button, so the frame's New session shows where you are instead.
const here = 'bg-selection text-text hover:not-aria-disabled:bg-selection active:not-aria-disabled:bg-selection [&_[data-slot=kbd]]:text-muted'

export function NewSessionButton({ compact = false }: { compact?: boolean }) {
  const cap = useCapability()
  const role = useSelfRole()
  const blocked = useStore((s) => launchBlocked(s.linkStatus))
  const openLaunch = useStore((s) => s.openLaunch)
  const current = useStore((s) => s.route.name === 'launch')
  const singleKeys = useStore((s) => s.singleKeyShortcuts)
  if (!canLaunch({ cap, role })) return null
  return (
    <>
      <SplitNewRun blocked={blocked ?? null} shortcut={singleKeys ? shortcutLabel('launch') : undefined} onOpen={openLaunch} current={current} compact={compact} />
      {compact && <ResumeDraftButton compact />}
    </>
  )
}

/** In the sidebar it takes a line of its own, so New session keeps its label down to the narrowest sidebar. */
export function ResumeDraftButton({ compact = false, className }: { compact?: boolean; className?: string }) {
  const kept = useStore((s) => s.launchDraft !== null && s.route.name !== 'launch')
  const openLaunch = useStore((s) => s.openLaunch)
  if (!kept) return null
  return compact ? (
    <Button variant="secondary" size="icon" label="Resume new session draft" className="size-7" data-launch-opener="resume-draft-compact" onClick={openLaunch}>
      <FilePen />
    </Button>
  ) : (
    <Button variant="secondary" className={cn('h-(--row-height) w-full justify-start gap-2 pr-1.5 pl-2.25 text-ui-sm', className)} data-launch-opener="resume-draft" onClick={openLaunch}>
      <FilePen className="size-3.75" />
      <span className="truncate">Resume new session draft</span>
    </Button>
  )
}

export function SplitNewRun({ blocked, shortcut, onOpen, current = false, compact = false }: {
  blocked: string | null
  shortcut?: string
  onOpen: () => void
  /** The New session page is open: the group shows the current place instead of the frame's ink action. */
  current?: boolean
  compact?: boolean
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
    <div role="group" aria-label="New session" className={cn('flex min-w-0 items-center gap-px', !compact && 'flex-1')}>
      <Button
        hint={blocked ?? (shortcut ? `New session / ${shortcut}` : 'New session')}
        aria-disabled={blocked ? true : undefined}
        aria-current={current ? 'page' : undefined}
        onClick={() => !blocked && onOpen()}
        className={cn(half, compact ? 'h-7 gap-1.5 px-2.5' : 'h-(--row-height) min-w-0 flex-1 justify-start gap-1.5 pr-1.5 pl-2.25', last && 'rounded-r-xs', current && here)}
      >
        <Plus className="size-3.75" />
        <span className="truncate">New session</span>
        {shortcut && !compact && <Kbd aria-hidden className="ml-auto coarse:hidden">{shortcut}</Kbd>}
      </Button>
      {last && (
        <>
          <Button
            ref={quick}
            aria-label={`Launch again: ${last.harness}, ${modeLabel(last.mode)}`}
            aria-disabled={blocked || !saved.fresh ? true : undefined}
            aria-describedby={lingering ? previewID : undefined}
            // The preview slides out of the sidebar, so in the top bar the tooltip says what it launches.
            hint={compact ? `Launch again: ${last.harness} / ${modeLabel(last.mode)}` : undefined}
            busy={busy}
            onClick={() => void launchQuick()}
            onPointerEnter={compact ? undefined : showPreview}
            onPointerLeave={() => setPreviewTop(null)}
            onFocus={(event) => !compact && event.currentTarget.matches(':focus-visible') && showPreview()}
            onBlur={() => setPreviewTop(null)}
            className={cn(half, 'rounded-l-xs px-0', compact ? 'size-7 coarse:w-11' : 'size-(--row-height) coarse:w-11', current && here)}
          >
            <AgentGlyph agent={last.harness} className={cn('size-3.5', current ? 'text-text' : 'text-on-accent')} />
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
