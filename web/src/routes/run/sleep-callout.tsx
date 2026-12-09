import { useEffect, useId, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Spinner } from '@/components/ui/spinner'
import { toneClasses } from '@/components/ui/status-dot'
import { WorkGroup } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { clockTime, errorSentence } from '@/lib/format'
import { allowed } from '@/lib/permissions'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

/** An idle session whose container Aether stopped or whose VM it paused in memory or saved, and the wake that brings it back. */
export function SleepCallout({ run, opensUp = false }: { run: RunRecord; opensUp?: boolean }) {
  const now = useClock()
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [open, setOpen] = useState(false)
  const aboutID = useId()
  const since = run.asleep_since
  // A failure belongs to one sleep; the next one starts clean.
  useEffect(() => setError(undefined), [since])
  // A closed session reopens through Relaunch, which its composer offers.
  if (!since || isTerminal(run.status)) return null
  const waking = run.waking === true || busy
  const failure = error ?? run.wake_error
  const wake = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api.runWake(run.id)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }
  const failed = failure !== undefined && !waking
  const saved = run.asleep_saved === true
  const inMemory = run.asleep_in_memory === true
  const at = <time dateTime={since}>{clockTime(since, now)}</time>
  const kept = ' Its processes, terminals, files and conversation come back where they were; connections to outside the session may not.'
  const about = (inMemory
    ? 'Cloudfield kept the idle session in memory, so it wakes at once. If it sleeps much longer or the server needs the memory, Cloudfield saves it to disk.' + kept
    : saved
      ? 'Cloudfield saved the idle session to disk.' + kept
      : 'Cloudfield stopped the idle container. The conversation, files and checkout are kept; running processes are not.')
    + (maySteer ? (inMemory ? ' Send a message or press Wake to wake it.' : saved ? ' Send a message or press Wake to restore it.' : ' Send a message or press Wake to start it.') : '')
  const wakeButton = (variant: 'link' | 'secondary') => maySteer && (
    <Button size="sm" variant={variant} hint={inMemory ? 'Wakes the session from memory' : saved ? 'Restores the saved session' : 'Starts the container and restores the conversation'} onClick={() => void wake()}>
      Wake
    </Button>
  )
  if (failed) {
    return (
      <Callout tone="failed" className="rounded-control border border-transparent px-2 py-0 coarse:py-1">
        <div className="flex items-center gap-3">
          <div className="min-w-0 flex-1">
            <WorkGroup
              summary={<span className="line-clamp-2"><span className={cn('font-medium', toneClasses('failed').text)}>Wake failed</span>{!open && <> · {failure}</>}</span>}
              expanded={open}
              controls={aboutID}
              wrap
              onToggle={() => setOpen(!open)}
            />
          </div>
          {wakeButton('secondary')}
        </div>
        <div id={aboutID} hidden={!open} className="pb-1 pl-5.5 text-ui-sm">
          <p>{failure}</p>
          <p className="mt-1 text-muted">Asleep since {at}. {about}</p>
        </div>
      </Callout>
    )
  }
  return (
    <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
      {waking ? (
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label="Waking" />
          <span className="min-w-0 flex-1 break-words">Waking… {inMemory ? 'Bringing the session back from memory.' : saved ? 'Restoring the saved session.' : 'Starting the container and restoring the agent’s conversation.'}</span>
        </p>
      ) : (
        <>
          {opensUp && <p id={aboutID} hidden={!open} className="pt-1 pl-5.5 text-ui-sm text-muted">{about}</p>}
          <div className="flex items-center gap-3">
            <div className="min-w-0 flex-1">
              <WorkGroup
                summary={<>Asleep since {at}{!saved && ' · processes stopped'}</>}
                expanded={open}
                controls={aboutID}
                wrap
                opensUp={opensUp}
                onToggle={() => setOpen(!open)}
              />
            </div>
            {wakeButton('link')}
          </div>
          {!opensUp && <p id={aboutID} hidden={!open} className="pb-1 pl-5.5 text-ui-sm text-muted">{about}</p>}
        </>
      )}
    </Callout>
  )
}
