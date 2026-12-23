import { useState } from 'react'
import { CloudOff, Play } from '@/components/icons'
import { usePlacement } from '@/components/machine-label'
import { Button } from '@/components/ui/button'
import { CalloutRow } from '@/components/ui/callout'
import { noticeFold } from '@/components/ui/notice-actions'
import { api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { clockTime, errorSentence } from '@/lib/format'
import { allowed } from '@/lib/permissions'
import { sameIdentity, useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

/** Whether the session's machine does not answer, which its other notices about a sandbox cannot know. */
export const machineAway = (run: RunRecord) => run.machine?.state === 'unreachable' || run.machine?.state === 'lost'

/** Why a session on a joined machine stands still: the machine is unreachable, or a person removed it, with Start again on the main server. */
export function MachineCallout({ run, opensUp = false }: { run: RunRecord; opensUp?: boolean }) {
  const now = useClock()
  const placement = usePlacement(run)
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  if (!placement || !machineAway(run)) return null
  const at = (iso: string) => <time dateTime={iso}>{clockTime(iso, now)}</time>
  const saved = run.machine?.saved_at
  if (placement.state === 'unreachable') {
    return (
      <CalloutRow
        mark={<CloudOff />}
        tone="warning"
        title={<>{placement.name} is unreachable{placement.since && <> since {at(placement.since)}</>}</>}
        inline="The session is paused there"
        opensUp={opensUp}
        actions={null}
      >
        <p>This session is paused on {placement.name} and goes on when the machine is back. A message sent now waits.</p>
        <p className="mt-1 text-muted">{saved ? <>Last saved to the main server at {at(saved)}.</> : 'Not saved to the main server yet.'}</p>
        {run.machine?.save_error && <p className="mt-1 font-code break-words">{run.machine.save_error}</p>}
      </CalloutRow>
    )
  }
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const start = async () => {
    const same = sameIdentity()
    setBusy(true)
    setError(undefined)
    try {
      const started = await api.runStartElsewhere(run.id)
      if (same()) useStore.getState().upsertRun(started)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <CalloutRow
      mark={<CloudOff />}
      tone="failed"
      title={error ? 'Start failed' : `${placement.name} is gone`}
      inline={error ?? (saved ? <>Last saved at {at(saved)}</> : 'Nothing was saved')}
      opensUp={opensUp}
      actions={maySteer && (
        <Button size="sm" variant="secondary" busy={busy} aria-label="Start again on the main server" hint="Starts this session from its last save" onClick={() => void start()}>
          <Play aria-hidden />Start again<span className={noticeFold}> on the main server</span>
        </Button>
      )}
    >
      {error && <p className="font-code break-words">{error}</p>}
      {saved ? (
        <>
          <p>Last saved at {at(saved)}. The session comes back with its files as they were then, changes included as a commit on its branch, and its conversation, which may be newer.</p>
          <p className="mt-1">Lost: later file changes, files Git ignores such as .env and node_modules, installed packages, /tmp and running processes.</p>
        </>
      ) : (
        <p>Nothing was saved from {placement.name}. The session starts again from the last commit the main server has{run.last_commit && <> (<span className="font-code">{run.last_commit.slice(0, 9)}</span>)</>}, with a new conversation.</p>
      )}
      {run.machine?.save_error && <p className="mt-1 font-code break-words">{run.machine.save_error}</p>}
      {!maySteer && <p className="mt-1 text-muted">A member who may steer the session can start it again.</p>}
    </CalloutRow>
  )
}
