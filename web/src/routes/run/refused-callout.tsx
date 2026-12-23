import { useLayoutEffect, useRef, useState } from 'react'
import { MessageSquarePlus, Play } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { well } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Clamped } from '@/components/ui/request-card'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { isPaused, refusedTurns } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import { cn } from '@/lib/utils'
import { noSandbox } from '@/routes/run/agent-callout'
import { noSandboxHint } from '@/routes/run/composer-state'
import { useResumeAction } from '@/routes/run/resume-action'
import { ConfirmNewConversation } from '@/routes/run/sleep-callout'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import { useParks } from '@/store/parks'
import { isTerminal, type RunRecord } from '@/store/runs'
import { rowsOfTurn } from '@/store/session-rows'
import type { AcpSession } from '@/store/sessions'

/** The provider's own words: the agent's last message in the newest refused turn. */
function providerWords(session: AcpSession | undefined): string | undefined {
  const refused = [...(session?.turns ?? [])].reverse().find((turn) => turn.items.some((item) => item.kind === 'turn_end' && item.stop_reason === 'refusal'))
  return refused && [...rowsOfTurn(refused)].reverse().find((row) => row.kind === 'assistant')?.text.trim()
}

/** A session Cloudfield stopped waking because its model provider kept refusing: the provider's words and the ways out. */
export function RefusedCallout({ run, session }: { run: RunRecord; session: AcpSession | undefined }) {
  const paused = useStore((s) => isPaused(run, s))
  const turns = refusedTurns(run)
  if (turns === undefined || paused || run.conversation_error || run.sandbox?.state === 'ending' || isTerminal(run.status)) return null
  // The sandbox line says how a start goes, or why it failed with Retry; this notice returns once a sandbox is up.
  if (run.sandbox?.state === 'starting' || (run.sandbox?.state === 'none' && run.sandbox.error)) return null
  return <Refused run={run} turns={turns} words={providerWords(session)} />
}

function Refused({ run, turns, words }: { run: RunRecord; turns: number; words?: string }) {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const target = { owner: run.member_id, protected: run.protected, steerOthers }
  const maySteer = allowed('steer', self, target)
  const mayClose = allowed('kill', self, target)
  // The server starts a conversation only in a sandbox, so Resume comes first without one.
  const sandboxGone = noSandbox(run)
  const { action: resume } = useResumeAction(run)
  const parks = useParks(run)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [confirm, setConfirm] = useState(false)
  const notice = useRef<HTMLDivElement>(null)
  const source = useRef<HTMLParagraphElement>(null)
  // The strip above the composer rests at its foot, so a notice taller than it would hide its title.
  useLayoutEffect(() => {
    const el = notice.current!
    const strip = el.parentElement!
    const observer = new ResizeObserver(() => {
      strip.scrollTop += el.getBoundingClientRect().top - strip.getBoundingClientRect().top
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [])
  const start = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api.runConversation(run.id, 'new')
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }
  const title = `The model provider refused this conversation ${turns} times in a row`
  return (
    <>
      <Callout
        ref={notice}
        role="status"
        aria-label={title}
        tone={maySteer ? 'needs-you' : 'neutral'}
        title={title}
        actionsBelow
        actions={(maySteer || mayClose) && (
          <>
            {sandboxGone && resume && (
              <Button size="sm" variant="secondary" disabled={resume.disabled} hint={run.resume_waiting ? undefined : noSandboxHint(run, false, parks)} onClick={resume.act}>
                <Play aria-hidden />{resume.label}
              </Button>
            )}
            {maySteer && !sandboxGone && (
              <Button size="sm" variant="secondary" busy={busy} onClick={() => setConfirm(true)}>
                <MessageSquarePlus aria-hidden />Start a new conversation
              </Button>
            )}
            {mayClose && (
              <Button size="sm" variant="quiet" onClick={() => useStore.getState().openPaletteDialog('close', run.id)}>Close session…</Button>
            )}
          </>
        )}
      >
        <span className="block">This is the provider's decision, not Cloudfield's.</span>
        {error && <span role="alert" className="mt-1 block text-state-failed">New conversation failed: {error}</span>}
        {words && (
          <div className={cn(well, 'relative my-2 py-2 pr-10 pl-3 leading-5 text-text')}>
            <Clamped className="max-h-[1lh]"><p ref={source} className="font-code wrap-anywhere whitespace-pre-wrap">{words}</p></Clamped>
            <CopyButton text={words} label="Copy the provider's message" source={source} className="absolute top-1.75 right-1.75 coarse:-top-0.75 coarse:-right-0.75" />
          </div>
        )}
        <span className="block">Cloudfield no longer wakes this session for mail or report reminders. {sandboxGone ? 'Resume the session to start a new conversation or change the model.' : 'Start a new conversation, change the model, or close the session.'}</span>
      </Callout>
      <ConfirmNewConversation open={confirm} onOpenChange={setConfirm} onConfirm={() => void start()} />
    </>
  )
}
