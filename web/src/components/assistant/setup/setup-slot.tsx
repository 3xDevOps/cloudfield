import { useEffect, useRef } from 'react'
import { SetupCard } from '@/components/assistant/setup/setup-card'
import { SetupScreen } from '@/components/assistant/setup/setup-screen'
import { Button } from '@/components/ui/button'
import { carryAnswersFeature } from '@/lib/assistant-setup'
import { useStore } from '@/store'
import { disarmSetup, dismissSetup, finishSetup, loadSetup, openSetupVisit, readFirstShow, recordFirstShow, showSetupForm, useSetupStore } from '@/store/assistant-setup'
import { useSignInDialog } from '@/store/sign-in-dialog'

const settled = new Set(['idle', 'starting', 'running'])

/** Whether something else holds the panel: a card, a sign-in, or the option being off. */
function useSetupBlocked(hold: boolean): boolean {
  const off = useStore((s) => !!s.info && !s.info.features?.includes(carryAnswersFeature))
  const card = useStore((s) => s.assistantCard)
  const signIn = useSignInDialog((s) => s.target)
  return off || !!card || !!signIn || hold
}

/** Whether the panel may ask for the setup now: the feature is on, the Assistant is signed in, and nothing else is in the way. */
function useSetupEligible(hold: boolean): boolean {
  const blocked = useSetupBlocked(hold)
  const on = useStore((s) => !!s.info?.features?.includes(carryAnswersFeature))
  const state = useStore((s) => s.assistantStatus?.state)
  return on && !blocked && !!state && settled.has(state)
}

/** Whether the setup screen or card holds the panel body, as the approval card did before. */
export function useSetupClaims(hold: boolean): boolean {
  const eligible = useSetupEligible(hold)
  const identity = useStore((s) => s.identityKey)
  const { armed, visit, dismissed, identity: readFor } = useSetupStore()
  return eligible && armed && !!visit && readFor === identity && !dismissed
}

/**
 * The setup questions or the existing-member card, read once per opening of the panel. An opening offers them only when
 * nothing else was in the way: one that starts with a card waiting, or before the option was on, waits for the next. The first show is recorded before the screen appears, which applies the default level; closing
 * the panel or sending a prompt leaves it.
 */
export function SetupSlot({ hold }: { hold: boolean }) {
  const blocked = useSetupBlocked(hold)
  const eligible = useSetupEligible(hold)
  const claims = useSetupClaims(hold)
  const { armed, visit, notice, reviewing, first, firstError, readError } = useSetupStore()

  const armedAtOpen = useRef(!blocked)
  useEffect(() => openSetupVisit(armedAtOpen.current), [])

  useEffect(() => {
    if (blocked && first !== 'done') disarmSetup()
  }, [blocked, first])

  useEffect(() => {
    if (!eligible || !armed) return
    void loadSetup()
    const refresh = () => void loadSetup()
    window.addEventListener('focus', refresh)
    return () => window.removeEventListener('focus', refresh)
  }, [eligible, armed])

  useEffect(() => {
    if (claims && first === 'idle') recordFirstShow()
  }, [claims, first])

  if (!eligible) return null
  if (!claims || !visit) {
    if (armed && readError && !visit) {
      return (
        <p role="alert" className="mx-3 mt-3 shrink-0 text-ui-sm text-state-failed">
          The setup questions did not load · {readError}{' '}
          <Button variant="link" size="sm" onClick={() => void loadSetup()}>Try again</Button>
        </p>
      )
    }
    return notice ? <p role="status" className="mx-3 mt-3 shrink-0 text-ui-sm text-muted">{notice}</p> : null
  }
  if (first !== 'done') {
    return (
      <div className="mx-3 mt-3 flex flex-col gap-2 text-ui-sm">
        {first === 'failed' ? (
          <>
            <p role="alert" className="text-state-failed">Not saved · {firstError}. Nothing changed.</p>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="secondary" onClick={recordFirstShow}>Try again</Button>
              <Button size="sm" variant="secondary" onClick={dismissSetup}>Back to the conversation</Button>
            </div>
          </>
        ) : first === 'reading' && readError ? (
          <p role="alert" className="text-state-failed">
            The setup questions did not load · {readError}{' '}
            <Button variant="link" size="sm" onClick={readFirstShow}>Try again</Button>
          </p>
        ) : (
          <p role="status" className="text-muted">Opening How I work…</p>
        )}
      </div>
    )
  }
  const close = () => useStore.getState().setAssistantOpen(false)
  return (
    <div className="mx-3 mt-3 flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto">
      {notice && <p role="status" className="text-ui-sm text-muted">{notice}</p>}
      {visit.offer === 'card' && !reviewing
        ? <SetupCard form={visit} onReview={() => useSetupStore.setState({ reviewing: true })} onDone={finishSetup} onForm={showSetupForm} />
        : <SetupScreen form={visit} onDone={finishSetup} onBack={close} />}
    </div>
  )
}
