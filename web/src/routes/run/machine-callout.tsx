import { CloudOff } from '@/components/icons'
import { usePlacement } from '@/components/machine-label'
import { Button } from '@/components/ui/button'
import { CalloutRow } from '@/components/ui/callout'
import { useIsMobile } from '@/lib/breakpoints'
import { useClock } from '@/lib/clock'
import { clockTime } from '@/lib/format'
import { useResumeAction } from '@/routes/run/resume-action'
import type { RunRecord } from '@/store/runs'

/** What no save holds, which goes with the machine. */
export const lostWithMachine = 'files Git ignores such as .env and node_modules, installed packages, /tmp and running processes'

/** Whether the session's machine does not answer, which its other notices about a sandbox cannot know. */
export const machineAway = (run: RunRecord) => run.machine?.state === 'unreachable' || run.machine?.state === 'lost'

/**
 * Why a session on a joined machine stands still: the machine is unreachable, or a person removed it. Start again is in
 * the message box's place; `noComposer`: no such box is on screen, so the row holds it.
 */
export function MachineCallout({ run, opensUp = false, noComposer = false }: { run: RunRecord; opensUp?: boolean; noComposer?: boolean }) {
  const now = useClock()
  const mobile = useIsMobile()
  const placement = usePlacement(run)
  const { action } = useResumeAction(run)
  if (!placement || !machineAway(run)) return null
  const at = (iso: string) => <time dateTime={iso}>{clockTime(iso, now)}</time>
  const saved = run.machine?.saved_at
  const saveError = run.machine?.save_error && <p className="mt-1 font-code break-words">{run.machine.save_error}</p>
  if (placement.state === 'unreachable') {
    return (
      <CalloutRow
        mark={<CloudOff />}
        tone="warning"
        title={mobile ? `${placement.name} unreachable` : <>{placement.name} is unreachable{placement.since && <> since {at(placement.since)}</>}</>}
        inline={mobile ? 'Paused' : 'The session is paused there'}
        opensUp={opensUp}
        actions={null}
      >
        <p>This session is paused on {placement.name} and goes on when the machine is back. A message sent now waits.</p>
        <p className="mt-1 text-muted">{saved ? <>Last saved to the main machine at {at(saved)}.</> : 'Not saved to the main machine yet.'}</p>
        {saveError}
      </CalloutRow>
    )
  }
  return (
    <CalloutRow
      mark={<CloudOff />}
      tone="failed"
      title={`${placement.name} is gone`}
      inline={saved ? <>Last saved at {at(saved)}</> : 'No files saved'}
      opensUp={opensUp}
      actions={noComposer && action && <Button size="sm" busy={action.disabled} onClick={action.act}>{action.label}</Button>}
    >
      {saved ? (
        <>
          <p>The main machine saved the files at {at(saved)}. If the branch moved, the saved commit may be on a separate Git ref.</p>
          <p className="mt-1">Lost: later file changes, {lostWithMachine}.</p>
        </>
      ) : (
        <p>Starts again on the main machine from the last commit there{run.last_commit && <> (<span className="font-code">{run.last_commit.slice(0, 9)}</span>)</>}. No files were saved from {placement.name}.</p>
      )}
      <p className="mt-1">The agent may start a new conversation. After restarting, check the timeline for any separate Git ref, omitted work or new conversation.</p>
      {saveError}
    </CalloutRow>
  )
}
