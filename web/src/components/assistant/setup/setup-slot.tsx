import { useEffect, useRef, useState } from 'react'
import { SetupCard } from '@/components/assistant/setup/setup-card'
import { SetupScreen } from '@/components/assistant/setup/setup-screen'
import { Button } from '@/components/ui/button'
import { carryAnswersFeature, setupApi } from '@/lib/assistant-setup'
import { errorSentence } from '@/lib/format'
import { useStore } from '@/store'
import { finishSetup, loadSetup, openSetupVisit, useSetupStore } from '@/store/assistant-setup'
import { useSignInDialog } from '@/store/sign-in-dialog'

const settled = new Set(['idle', 'starting', 'running'])

/** Whether the panel may ask for the setup now: the feature is on, the Assistant is signed in, and nothing else is in the way. */
function useSetupEligible(hold: boolean): boolean {
  const on = useStore((s) => !!s.info?.features?.includes(carryAnswersFeature))
  const state = useStore((s) => s.assistantStatus?.state)
  const card = useStore((s) => s.assistantCard)
  const signIn = useSignInDialog((s) => s.target)
  return on && !!state && settled.has(state) && !card && !signIn && !hold
}

/** Whether the setup screen or card holds the panel body, as the approval card did before. */
export function useSetupClaims(hold: boolean): boolean {
  const eligible = useSetupEligible(hold)
  const identity = useStore((s) => s.identityKey)
  const { form, dismissed, reviewing, identity: readFor } = useSetupStore()
  return eligible && !!form && readFor === identity && !dismissed && (reviewing || form.offer !== 'none')
}

/**
 * The setup questions or the existing-member card, read once per opening of the panel. The first show is recorded at once,
 * which applies the default level; closing the panel or sending a prompt leaves it.
 */
export function SetupSlot({ hold }: { hold: boolean }) {
  const eligible = useSetupEligible(hold)
  const claims = useSetupClaims(hold)
  const { form, notice, reviewing } = useSetupStore()
  const recorded = useRef(false)
  const [firstError, setFirstError] = useState<string | null>(null)

  useEffect(() => {
    if (!eligible) return
    openSetupVisit()
    void loadSetup()
    const refresh = () => void loadSetup()
    window.addEventListener('focus', refresh)
    return () => window.removeEventListener('focus', refresh)
  }, [eligible])

  useEffect(() => {
    if (!claims || !form || recorded.current || reviewing) return
    const first = form.offer === 'form' && (!form.record || form.record.outcome === 'shown' || form.record.outcome === 'defaults')
    const card = form.offer === 'card' && !form.record
    if (!first && !card) return
    recorded.current = true
    setupApi.save(form, card ? 'card_shown' : 'shown').then(() => loadSetup(), (err: unknown) => {
      setFirstError(`${errorSentence(err)}. Nothing changed: I prepare a pick for each question and bring it to you.`)
    })
  }, [claims, form, reviewing])

  if (!eligible) return null
  if (!claims || !form) {
    return notice ? <p role="status" className="mx-3 mt-3 shrink-0 text-ui-sm text-muted">{notice}</p> : null
  }
  const close = () => useStore.getState().setAssistantOpen(false)
  return (
    <div className="mx-3 mt-3 flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto">
      {firstError && (
        <p role="alert" className="text-ui-sm text-state-failed">
          {firstError} <Button variant="link" size="sm" onClick={() => { recorded.current = false; setFirstError(null); void loadSetup() }}>Try again</Button>
        </p>
      )}
      {form.offer === 'card' && !reviewing
        ? <SetupCard form={form} onReview={() => useSetupStore.setState({ reviewing: true })} onDone={finishSetup} />
        : <SetupScreen key={form.digest} form={form} onDone={finishSetup} onBack={close} />}
    </div>
  )
}
