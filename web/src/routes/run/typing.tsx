import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { ChevronUp, Eye, EyeOff } from '@/components/icons'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Popover, PopoverAnchor, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Shimmer } from '@/components/ui/shimmer'
import { api } from '@/lib/api'
import { prefersReducedMotion } from '@/lib/hooks'
import { memberName, resolveMember } from '@/lib/member-name'
import { play } from '@/lib/motion'
import { agentNotRunning } from '@/lib/needs-you'
import type { Member } from '@/lib/types'
import { chevronTurn, cn, focusRingInset } from '@/lib/utils'
import { useSharingDrafts } from '@/routes/run/typing-signal'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'
import { activeTypers, nextTypingExpiry, typingLabel } from '@/store/typing'

export function DraftNotice({ runID, side }: { runID: string; side: boolean }) {
  const sharing = useSharingDrafts(runID)
  if (!sharing || side) return null
  return (
    <p className="flex items-center gap-1.5 px-3 text-ui-sm text-muted">
      <Eye aria-hidden className="size-3.5 shrink-0" /> People watching can see your draft
    </p>
  )
}

/**
 * The sleep or sandbox release that typing wakes the session from or starts a sandbox after, once each; during a release
 * the new sandbox starts once it is done. A paused session, one whose last start failed, or one whose sandbox is removed
 * at its disk limit starts only from a person's Resume; one whose end is under way, never. `shell`: typed into the
 * session's terminal, which comes back to its shell when the agent is not running.
 */
export function typingWakes(run: RunRecord, paused: boolean, shell = false): string | undefined {
  const { sandbox } = run
  const since = sandbox?.state === 'none' ? (paused || sandbox.error ? undefined : sandbox.released_at)
    : sandbox?.state === 'releasing' ? (paused ? undefined : sandbox.state) : run.asleep_since
  // A message to an agent that is not running waits without a wake.
  return run.waking || isTerminal(run.status) || (agentNotRunning(run) && !shell) || sandbox?.state === 'ending' || sandbox?.released_for === 'disk' ? undefined : since
}

/**
 * What a composer calls when its own field changes, and the Terminal view at a key: for a member who may steer the
 * session, wakes it once per sleep, or starts the sandbox of one that has none once per release, so it runs while they
 * write.
 */
export function useWakeOnTyping(run: RunRecord, maySteer: boolean, shell = false): (body: string) => void {
  const woke = useRef<string | undefined>(undefined)
  const paused = useStore((s) => s.pausedRuns[run.id] ?? run.paused ?? false)
  return (body) => {
    const since = typingWakes(run, paused, shell)
    if (!maySteer || since === undefined || !body.trim() || woke.current === since) return
    woke.current = since
    // Only a head start: Send wakes the session too, and shows its error.
    void api.runWake(run.id).catch(() => {})
  }
}

interface Draft {
  id: string
  name: string
  member?: Member
  text: string
  active: boolean
}

function DraftPreview({ draft, hidden, onToggle }: { draft: Draft; hidden?: boolean; onToggle: () => void }) {
  const { name, member, text, active } = draft
  const [expanded, setExpanded] = useState(false)
  const [lines, setLines] = useState(1)
  const viewport = useRef<HTMLSpanElement>(null)
  const previous = useRef(text)
  const description = useId()

  useLayoutEffect(() => {
    const node = viewport.current!
    const observer = new ResizeObserver(([entry]) => {
      setLines(Math.round(entry.contentRect.height / parseFloat(getComputedStyle(node).lineHeight)))
    })
    observer.observe(node.firstElementChild!)
    return () => observer.disconnect()
  }, [active])

  // Reverse flow pins the last line through wraps and resizes. An edit in the
  // middle should show the edited line instead, without scrolling the chat.
  useLayoutEffect(() => {
    const node = viewport.current!
    const before = previous.current
    previous.current = text
    if (expanded) return
    node.scrollTop = 0
    if (text.startsWith(before) || before.startsWith(text) || node.scrollHeight <= node.clientHeight) return
    let end = text.length
    let oldEnd = before.length
    while (end && oldEnd && text[end - 1] === before[oldEnd - 1]) {
      end--
      oldEnd--
    }
    if (end === text.length) return
    const range = document.createRange()
    range.setStart(node.firstElementChild!.firstChild!, end)
    range.collapse(true)
    // A caret's rectangle excludes leading. Snap to a full line, not the glyph edge.
    const line = parseFloat(getComputedStyle(node).lineHeight)
    const offset = range.getBoundingClientRect().bottom - node.getBoundingClientRect().bottom
    node.scrollTop = Math.round(offset / line) * line
  }, [text, expanded])

  const toggle = () => {
    const node = viewport.current!
    if (!prefersReducedMotion()) {
      const short = 3 * parseFloat(getComputedStyle(node).lineHeight)
      const full = node.scrollHeight
      if (full > short) play(node, [node.clientHeight, expanded ? short : full].map((h) => ({ maxHeight: `${h}px` })), {
        duration: expanded ? '--duration-200' : '--duration-expand', easing: expanded ? '--ease-standard' : '--ease-enter',
      })
    }
    setExpanded(!expanded)
  }

  return (
    <div className="flex min-w-0 shrink-0 items-center gap-2 motion-safe:animate-fade-in">
      <Avatar name={name} member={member} size="header" className={lines > 1 || expanded ? 'self-end' : undefined} />
      <div className="flex min-w-0 flex-1 items-center rounded-composer border border-seam bg-chrome transition-colors hover:bg-hover-chrome motion-reduce:transition-none">
        <Button
          variant="ghost"
          aria-label={`${name}’s draft`}
          aria-describedby={description}
          aria-expanded={expanded}
          onClick={toggle}
          className={cn(focusRingInset, 'h-auto min-h-9 min-w-0 flex-1 gap-2 rounded-composer py-1.5 text-left font-normal hover:not-aria-disabled:bg-transparent coarse:h-auto coarse:min-h-11 coarse:pr-4')}
        >
          <span className="min-w-0 flex-1">
            {expanded && <span className="block truncate text-ui-sm font-medium text-muted motion-safe:animate-fade-in">{name}</span>}
            <span id={description} ref={viewport} className={cn('flex flex-col-reverse overflow-hidden whitespace-pre-wrap text-recede [overflow-wrap:anywhere]', !expanded && 'max-h-[3lh]')}>
              {active ? <Shimmer text={text} className="shrink-0 text-recede" /> : <span className="shrink-0">{text}</span>}
            </span>
          </span>
          {(lines > 3 || expanded) && <ChevronUp aria-hidden className={cn('size-3.5 text-muted', chevronTurn, expanded && 'rotate-180')} />}
        </Button>
        <Button variant="ghost" size="icon-sm" className="mr-1.5 rounded-full coarse:mr-0" label={hidden ? `Show ${name}’s draft in chat` : `Hide ${name}’s draft`} onClick={onToggle}>
          {hidden ? <Eye /> : <EyeOff />}
        </Button>
      </div>
    </div>
  )
}

function DraftStack({ drafts }: { drafts: Draft[] }) {
  const [hidden, setHidden] = useState<string[]>([])
  const [priority, setPriority] = useState<string[]>([])
  // Hiding a preview makes room for the conversation, not for another draft.
  const first = priority.flatMap((id) => drafts.find((draft) => draft.id === id) ?? [])
  const pinned = [...first, ...drafts.filter((draft) => !priority.includes(draft.id))].slice(0, 3)
  const visible = pinned.filter(({ id }) => !hidden.includes(id))
  const more = drafts.filter((draft) => !visible.includes(draft))
  const show = (id: string) => {
    setHidden(hidden.filter((other) => other !== id))
    if (!pinned.some((draft) => draft.id === id)) setPriority([id, ...visible.slice(0, 2).map((draft) => draft.id)])
  }
  return (
    <div className="ml-auto flex min-h-0 w-full flex-col gap-1.5 md:max-w-[85%]">
      {visible.length > 0 && (
        <div className="flex max-h-[42dvh] min-h-0 flex-col gap-1.5 overflow-y-auto overscroll-contain">
          {visible.map((draft) => <DraftPreview key={draft.id} draft={draft} onToggle={() => setHidden([...hidden, draft.id])} />)}
        </div>
      )}
      {more.length > 0 && (
        <Popover>
          <PopoverAnchor className="flex justify-end">
            <PopoverTrigger asChild>
              <Button variant="ghost" size="sm" className="group">
                <span className="flex -space-x-1" aria-hidden>
                  {more.slice(0, 3).map(({ id, name, member }) => <Avatar key={id} name={name} member={member} size="header" />)}
                </span>
                {more.length} {visible.length > 0 && 'more '}{more.length === 1 ? 'draft' : 'drafts'}
                <ChevronUp aria-hidden className={cn(chevronTurn, 'group-data-[state=open]:rotate-180')} />
              </Button>
            </PopoverTrigger>
          </PopoverAnchor>
          <PopoverContent side="top" align="end" aria-label="More drafts" className="flex w-(--radix-popover-trigger-width) flex-col gap-2 overscroll-contain">
            {more.map((draft) => <DraftPreview key={draft.id} draft={draft} hidden onToggle={() => show(draft.id)} />)}
          </PopoverContent>
        </Popover>
      )}
    </div>
  )
}

export function TypingIndicator({ runID, className }: { runID: string; className?: string }) {
  const self = useSelf()
  const entries = useStore((s) => s.typing[runID])
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const [, tick] = useState(0)
  const now = Date.now()
  const at = nextTypingExpiry(entries, now)
  useEffect(() => {
    if (at === undefined) return
    const timer = window.setTimeout(() => tick((n) => n + 1), at - Date.now() + 1)
    return () => window.clearTimeout(timer)
  }, [at])
  const drafts: Draft[] = []
  const typing: string[] = []
  const legacy: string[] = []
  for (const id of activeTypers(entries, now, self.id ?? '')) {
    const { text, activeUntil } = entries[id]!
    const name = memberName({ members, mergedInto }, id)
    const active = activeUntil > now
    if (active) typing.push(name)
    if (!text) legacy.push(name)
    else drafts.push({ id, name, member: resolveMember({ members, mergedInto }, id).member, text, active })
  }
  return (
    <>
      <p role="status" aria-live="polite" className="sr-only">{typingLabel(typing)}</p>
      {(legacy.length > 0 || drafts.length > 0) && (
        <div className={cn('flex min-h-0 flex-col gap-1', className)}>
          {legacy.length > 0 && <p aria-hidden className="truncate px-4 text-ui-sm text-muted">{typingLabel(legacy)}…</p>}
          {drafts.length > 0 && <DraftStack key={runID} drafts={drafts} />}
        </div>
      )}
    </>
  )
}
