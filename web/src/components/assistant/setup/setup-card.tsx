import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { savedLine, setupApi, type SetupForm } from '@/lib/assistant-setup'
import { clockTime, errorSentence } from '@/lib/format'
import { useStore } from '@/store'

/** The card a member who used the Assistant before gets once in place of the setup questions: nothing changes until they save. */
export function SetupCard({ form, onReview, onDone, onForm }: {
  form: SetupForm
  onReview: () => void
  onDone: (notice: string) => void
  /** Opens the form with the server's newer one, and the line saying why, when the card's save no longer fits it. */
  onForm: (form: SetupForm, notice: string) => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const keep = () => {
    const identity = useStore.getState().identityKey
    setBusy(true)
    setError(null)
    setupApi.save(form, 'kept').then((res) => {
      if (useStore.getState().identityKey !== identity) return
      if (res.state === 'saved') onDone('Kept your current settings. Change them in Settings → Assistant → How I work.')
      else if (res.form) {
        onForm(res.form, res.state === 'conflict'
          ? `Saved on your other device at ${clockTime(res.record.changed_at)}: ${savedLine(res.form, res.form.prefill)}`
          : 'What your team allows here changed since this opened. Check the answers and save again.')
      }
    }, (err: unknown) => {
      if (useStore.getState().identityKey === identity) setError(`Not saved · ${errorSentence(err)}. Nothing changed.`)
    }).finally(() => setBusy(false))
  }
  return (
    <Callout tone="neutral" role="group" aria-label="How I work" className="border border-seam"
      title="New: I can answer your sessions’ routine questions while you are away.">
      <div className="flex flex-col gap-3 text-ui-sm">
        <p>Nothing changes until you save.</p>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="primary" disabled={busy} onClick={onReview}>Review how I work</Button>
          <Button size="sm" variant="secondary" disabled={busy} onClick={keep}>{busy ? 'Saving…' : 'Keep current settings'}</Button>
        </div>
        {error && <p role="alert" className="text-state-failed">{error}</p>}
      </div>
    </Callout>
  )
}
