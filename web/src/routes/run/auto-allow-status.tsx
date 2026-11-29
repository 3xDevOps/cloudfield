import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { RelativeTime } from '@/components/ui/relative-time'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { Run } from '@/lib/types'
import { autoAllowFeature, autoAllowLive, autoAllowSource, followOffer, memberAlwaysNote, ownChoice, sessionAlwaysNote } from '@/routes/run/auto-allow'
import { useStore } from '@/store'
import { refreshLaunchDefaults, useLaunchDefaults, useLaunchDefaultsRead } from '@/store/launch-defaults'

export function useAutoAllowSupported(): boolean {
  return useStore((s) => !!s.info?.features?.includes(autoAllowFeature))
}

/** The line under "Always allow in this session". */
export function SessionAlwaysNote() {
  return <p className="text-ui-xs text-muted">{sessionAlwaysNote}</p>
}

/** The line under "Always allow in all my sessions", with the real count of running sessions it covers. */
export function MemberAlwaysNote() {
  useLaunchDefaultsRead()
  const sessions = useLaunchDefaults((s) => s.result?.permission_prompts?.sessions)
  return <p className="text-ui-xs text-muted">{memberAlwaysNote(sessions)}</p>
}

/** Whether the session's details show its permission prompts: while Always allow covers it, or while it is a running Enhanced session that may ask. */
export function autoAllowShown(run: Run, supported: boolean): boolean {
  return supported && (!!run.auto_allow || autoAllowLive(run))
}

function useSetBy(run: Run): string {
  return useStore((s) => (run.auto_allow ? memberName(s, run.auto_allow.set_by) : ''))
}

/** "Always allow on" with who chose it, when and where it comes from, and the control that turns it off. */
export function AutoAllowStatus({ run }: { run: Run }) {
  useLaunchDefaultsRead()
  const viewer = useStore((s) => s.info?.member.id)
  const upsertRun = useStore((s) => s.upsertRun)
  const setting = useLaunchDefaults((s) => s.result?.permission_prompts?.state)
  const setBy = useSetBy(run)
  const source = useStore((s) => (run.auto_allow ? autoAllowSource(run.auto_allow, viewer, (id) => memberName(s, id)) : ''))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  // A painted snapshot is not what the server holds now: its controls wait for the live read.
  const stale = useStore((s) => s.staleSince !== null)
  const auto = run.auto_allow
  const set = async (state: 'off' | 'inherit') => {
    setBusy(true)
    setError(undefined)
    try {
      upsertRun(await api.runAutoAllowSet(run.id, state, ownChoice(run)))
    } catch (err) {
      setError(message(err))
      // A refusal can mean this page is behind: read the session and the setting again, so the next try replaces what is there.
      await api.runGet(run.id).then(upsertRun, () => {})
      await refreshLaunchDefaults()
    } finally {
      setBusy(false)
    }
  }
  const parent = useStore((s) => (run.parent_run_id ? s.runs[run.parent_run_id] : undefined))
  const follow = followOffer(run, parent, viewer, setting)
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      {auto ? (
        <p>
          <span className="font-medium">{auto.suspended ? 'Always allow on, waiting' : 'Always allow on'}</span>
          <span className="text-muted"> · {source} · turned on by {auto.set_by === viewer ? 'you' : setBy} <RelativeTime at={auto.set_at} /></span>
        </p>
      ) : (
        <p>
          Asks you
          {follow && <span className="text-muted"> · this session has its own choice to ask</span>}
        </p>
      )}
      {(auto || follow) && (
        <div className="flex flex-wrap gap-2">
          {auto && <Button size="sm" variant="secondary" disabled={busy || stale} onClick={() => void set('off')}>{busy ? 'Turning off…' : 'Turn off in this session'}</Button>}
          {follow && <Button size="sm" variant="secondary" disabled={busy || stale} onClick={() => void set('inherit')}>{busy ? 'Sending…' : follow}</Button>}
        </div>
      )}
      {auto?.suspended && <p className="text-ui-xs text-muted">{auto.set_by === viewer ? 'You' : setBy} may not steer this session now, so its requests wait for a person. They are answered again as soon as that changes, unless it is turned off here.</p>}
      {auto?.from === 'member' && auto.set_by === viewer && <p className="text-ui-xs text-muted">Your setting stays on for your other sessions; turn it off for all of them in Settings &gt; Launch.</p>}
      {auto?.from === 'parent' && <p className="text-ui-xs text-muted">Its parent session stays on; turn it off there to stop it for every session under it.</p>}
      {error && <p role="alert" className="text-ui-sm break-words text-state-failed">{error}</p>}
    </div>
  )
}

/** Beside the permission tier in the session header. */
export function AutoAllowBadge({ run }: { run: Run }) {
  const supported = useAutoAllowSupported()
  const viewer = useStore((s) => s.info?.member.id)
  const setBy = useSetBy(run)
  const auto = run.auto_allow
  if (!supported || !auto) return null
  const who = auto.set_by === viewer ? 'you' : setBy
  return (
    <Badge tone="needs-you" className="shrink-0" title={`Cloudfield answers this session's permission requests${auto.suspended ? `, once ${who} may steer it again` : ''}. Turned on by ${who} on ${new Date(auto.set_at).toLocaleString()}; turn it off in Details.`}>
      {auto.suspended ? 'Always allow waiting' : 'Always allow on'}
    </Badge>
  )
}
