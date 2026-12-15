import { useState } from 'react'
import { exampleLines, primaryLabel } from '@/components/assistant/setup/examples'
import { SetupQuestions } from '@/components/assistant/setup/questions'
import { Button } from '@/components/ui/button'
import { levelName, setupApi, type SetupAnswers, type SetupForm, type SetupRecord } from '@/lib/assistant-setup'
import { clockTime, errorSentence } from '@/lib/format'
import { useStore } from '@/store'
import { showSetupForm } from '@/store/assistant-setup'

/** One line on what a saved setup holds: its level and the chips it asks first about. */
export function savedLine(form: SetupForm, record: Pick<SetupRecord, 'level' | 'chips'>): string {
  const chips = form.questions.find((q) => q.kind === 'ask_first')?.options.filter((o) => record.chips.includes(o.id)).map((o) => o.label) ?? []
  return `${levelName(form, record.level)}.${chips.length > 0 ? ` Ask me first about ${chips.join(', ')}.` : ''}`
}

/**
 * The setup questions as the server wrote them. `onDone` hears a save that stored the answers, and Use defaults for now.
 * A conflict or a changed form shows the server's newer form in place; an error shows the server's own sentence.
 */
export function SetupScreen({ form, onDone, onBack }: { form: SetupForm; onDone: (notice: string) => void; onBack?: () => void }) {
  const [answers, setAnswers] = useState<SetupAnswers>(form.prefill)
  const [busy, setBusy] = useState<'save' | 'defaults' | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  const [conflict, setConflict] = useState<string | null>(null)
  const steps = form.steps
  const level = form.questions.find((q) => q.kind === 'level')?.options.find((o) => o.id === answers.level)
  const blocked = !level || level.cap?.disabled === true

  const save = (outcome: 'answered' | 'defaults') => {
    const identity = useStore.getState().identityKey
    setBusy(outcome === 'answered' ? 'save' : 'defaults')
    setProblem(null)
    setupApi.save(form, outcome, outcome === 'answered' ? answers : undefined).then((res) => {
      if (useStore.getState().identityKey !== identity) return
      if (res.state === 'saved') {
        onDone(outcome === 'answered'
          ? `Saved: ${savedLine(form, { level: answers.level, chips: answers.chips })}`
          : `Using the defaults: ${levelName(form, form.prefill.level)}. I’ll show these questions once more next time.`)
        return
      }
      if (res.form) {
        showSetupForm(res.form)
        setAnswers(res.form.prefill)
      }
      if (res.state === 'conflict') {
        setConflict(`Saved on your other device at ${clockTime(res.record.changed_at)}: ${res.form ? savedLine(res.form, res.record) : ''}`)
      } else {
        setProblem('What your team allows here changed since this opened. Check the answers and save again.')
      }
    }, (err: unknown) => {
      if (useStore.getState().identityKey === identity) setProblem(`Not saved · ${errorSentence(err)}. Nothing changed.`)
    }).finally(() => setBusy(null))
  }

  return (
    <section aria-label="How I work" className="flex flex-col gap-4 text-ui-sm">
      <div className="flex items-center gap-2">
        <h2 className="flex-1 text-ui font-semibold">How I work</h2>
        {onBack && <Button className="sm:hidden" variant="link" size="sm" aria-label="Back to the conversation" onClick={onBack}>Back</Button>}
      </div>
      {form.offer === 'form' && (form.record?.outcome === 'defaults' || (form.record?.offers ?? 0) >= 2) && (
        <p>You took the defaults last time. Want to choose?</p>
      )}
      {form.opening.map((line) => <p key={line}>{line}</p>)}
      {conflict && <p role="status" className="text-muted">{conflict}</p>}
      <SetupQuestions questions={form.questions} answers={answers} onChange={setAnswers} disabled={busy !== null} />
      <div className="flex flex-col gap-1">
        <p className="font-medium">With these answers</p>
        <ul className="flex flex-col gap-0.5 text-muted">
          {exampleLines(answers, steps).map((line) => <li key={line}>{line}</li>)}
        </ul>
      </div>
      {form.summary.length > 0 && (
        <ul className="flex flex-col gap-1">
          {form.summary.map((line) => <li key={line.id} className="text-muted">{line.text}</li>)}
        </ul>
      )}
      {problem && <p role="alert" className="text-state-failed">{problem}</p>}
      <div className="sticky bottom-0 flex flex-col gap-2 bg-canvas pt-2 pb-[env(safe-area-inset-bottom)]">
        <div className="flex flex-wrap gap-2">
          <Button variant="primary" disabled={busy !== null || blocked} onClick={() => save('answered')}>
            {busy === 'save' ? 'Saving…' : primaryLabel(answers.level)}
          </Button>
          {form.offer === 'form' && (
            <Button variant="secondary" disabled={busy !== null} onClick={() => save('defaults')}>
              {busy === 'defaults' ? 'Saving…' : 'Use defaults for now'}
            </Button>
          )}
        </div>
        {form.offer === 'form' && (
          <p className="text-muted">Until you choose, I work as {levelName(form, form.prefill.level)}. Change this any time in Settings → Assistant → How I work.</p>
        )}
      </div>
    </section>
  )
}
