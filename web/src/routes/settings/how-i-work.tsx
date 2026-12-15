import { useCallback, useEffect, useState } from 'react'
import { SetupScreen } from '@/components/assistant/setup/setup-screen'
import { Button } from '@/components/ui/button'
import { carryAnswersFeature, setupApi, type SetupForm } from '@/lib/assistant-setup'
import { errorSentence } from '@/lib/format'
import { useStore } from '@/store'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'

function setupState(form: SetupForm): string {
  const r = form.record
  if (!r) return 'Not answered'
  if (r.outcome === 'answered') return `Answered · ${new Date(r.answered_at ?? r.changed_at).toLocaleDateString()}`
  if (r.outcome === 'kept') return 'Kept your earlier settings'
  if (r.outcome === 'card_shown') return 'Not answered'
  return 'Using the defaults'
}

/** Settings → Assistant → How I work: the setup answers, and the form to change them, while carried answers are on. */
export function HowIWorkSection() {
  const on = useStore((s) => !!s.info?.features?.includes(carryAnswersFeature))
  const identity = useStore((s) => s.identityKey)
  const [form, setForm] = useState<SetupForm | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [open, setOpen] = useState(false)
  const [notice, setNotice] = useState<string | null>(null)

  const load = useCallback(() => {
    setError(null)
    setupApi.get().then((f) => {
      if (useStore.getState().identityKey === identity) setForm(f)
    }, (err: unknown) => {
      if (useStore.getState().identityKey === identity) setError(errorSentence(err))
    })
  }, [identity])

  useEffect(() => {
    if (!on) return
    load()
    window.addEventListener('focus', load)
    return () => window.removeEventListener('focus', load)
  }, [on, load])

  if (!on) return null
  const answered = form?.record && form.record.outcome !== 'card_shown'
  return (
    <SettingsSection title="How I work" id="how-i-work" scope="Your account">
      <SettingRow
        label="Setup"
        help={error ?? (form ? (answered ? setupState(form) : 'You have not answered the setup questions.') : 'Reading the setup…')}
        control={error
          ? <TryAgain onClick={load} />
          : form && !open && <Button size="sm" variant="secondary" onClick={() => { setNotice(null); setOpen(true) }}>{answered ? 'Review all answers' : 'Answer them now'}</Button>}
      >
        {notice && <p role="status" className="text-ui-sm text-muted">{notice}</p>}
        {form && open && (
          <SetupScreen key={form.digest} form={{ ...form, offer: 'none' }} onDone={(line) => {
            setNotice(line)
            setOpen(false)
            load()
          }} />
        )}
      </SettingRow>
    </SettingsSection>
  )
}
