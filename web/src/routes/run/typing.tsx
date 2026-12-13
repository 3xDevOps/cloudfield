import { useEffect, useRef, useState } from 'react'
import { api } from '@/lib/api'
import { memberName } from '@/lib/member-name'
import { agentNotRunning } from '@/lib/needs-you'
import { useStore } from '@/store'
import { useCapability, useSelf } from '@/store/hooks'
import { runWatchers } from '@/store/presence'
import { isTerminal, type RunRecord } from '@/store/runs'
import { activeTypers, nextTypingExpiry, typingLabel, typingThrottleMs } from '@/store/typing'

/** Tells the run's other watchers this member is typing: at most once per throttle window, and once more when the draft is sent or cleared. */
export function useTypingSignal(runID: string, body: string): void {
  const self = useSelf()
  const cap = useCapability()
  const shared = useStore((s) => runWatchers(s.presence, runID).some((id) => id !== self.id))
  const enabled = shared && cap.hasMethod('presence.typing')
  const sentAt = useRef<number | undefined>(undefined)
  const previous = useRef(body)
  const live = useRef(enabled)
  live.current = enabled

  useEffect(() => {
    const changed = previous.current !== body
    previous.current = body
    if (!changed) return
    if (!body.trim()) {
      if (sentAt.current !== undefined) void api.presenceTyping(runID, true).catch(() => {})
      sentAt.current = undefined
      return
    }
    const now = Date.now()
    if (!live.current || (sentAt.current !== undefined && now - sentAt.current < typingThrottleMs)) return
    sentAt.current = now
    void api.presenceTyping(runID).catch(() => {})
  }, [body, runID])

  useEffect(() => () => {
    if (sentAt.current !== undefined) void api.presenceTyping(runID, true).catch(() => {})
  }, [runID])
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

/** Who else is typing in this run, dropping each name when its entry expires. */
function useTypers(runID: string): string[] {
  const self = useSelf()
  const entries = useStore((s) => s.typing[runID])
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const at = nextTypingExpiry(entries, Date.now())
    if (at === undefined) return
    const timer = window.setTimeout(() => setNow(Date.now()), at - Date.now() + 50)
    return () => window.clearTimeout(timer)
  }, [entries, now])
  return activeTypers(entries, Math.max(now, Date.now()), self.id ?? '')
}

/** The region is always mounted, so a screen reader hears a name arrive; it takes room only while someone types. */
export function TypingIndicator({ runID }: { runID: string }) {
  const typers = useTypers(runID)
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const label = typingLabel(typers.map((id) => memberName({ members, mergedInto }, id)))
  return (
    <p role="status" aria-live="polite" className={label ? 'h-4 truncate px-4 text-ui-sm leading-4 text-muted' : 'sr-only'}>
      {label && (
        <>
          {label}
          <span aria-hidden="true" className="ml-px">
            <span className="typing-dot">.</span>
            <span className="typing-dot">.</span>
            <span className="typing-dot">.</span>
          </span>
        </>
      )}
    </p>
  )
}
