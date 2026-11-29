import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { RelativeTime } from '@/components/ui/relative-time'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { Run } from '@/lib/types'
import { autoAllowFeature, autoAllowLive, autoAllowSource, memberAlwaysNote, offersFollow, ownChoice } from '@/routes/run/auto-allow'
import { useStore } from '@/store'
import { useLaunchDefaults, useLaunchDefaultsRead } from '@/store/launch-defaults'

export function useAutoAllowSupported(): boolean {
  return useStore((s) => !!s.info?.features?.includes(autoAllowFeature))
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
  const auto = run.auto_allow
  const set = async (state: 'off' | 'inherit') => {
    setBusy(true)
    setError(undefined)
    try {
      upsertRun(await api.runAutoAllowSet(run.id, state, ownChoice(run)))
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  const follow = offersFollow(run, viewer, setting)
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      {auto ? (
        <p>
          <span className="font-medium">Always allow on</span>
          <span className="text-muted"> · from {source} · turned on by {auto.set_by === viewer ? 'you' : setBy} <RelativeTime at={auto.set_at} /></span>
        </p>
      ) : (
        <p>
          Asks you
          {follow && <span className="text-muted"> · this session does not follow your Always allow setting</span>}
        </p>
      )}
      {(auto || follow) && (
        <div className="flex flex-wrap gap-2">
          {auto && <Button size="sm" variant="secondary" disabled={busy} onClick={() => void set('off')}>{busy ? 'Turning off…' : 'Turn off'}</Button>}
          {follow && <Button size="sm" variant="secondary" disabled={busy} onClick={() => void set('inherit')}>{busy ? 'Sending…' : 'Follow my setting'}</Button>}
        </div>
      )}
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
    <Badge tone="needs-you" className="shrink-0" title={`Cloudfield answers this session's permission requests. Turned on by ${who} on ${new Date(auto.set_at).toLocaleString()}; turn it off in Details.`}>
      Always allow on
    </Badge>
  )
}
