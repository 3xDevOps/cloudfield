import { useEffect, useRef, useState } from 'react'
import { Info, RefreshCw } from '@/components/icons'
import { exampleLines, primaryLabel } from '@/components/assistant/setup/examples'
import { SetupQuestions } from '@/components/assistant/setup/questions'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { levelName, savedLine, setupApi, type SetupAgentLine, type SetupAnswers, type SetupForm } from '@/lib/assistant-setup'
import { clockTime, errorSentence } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { showSetupForm } from '@/store/assistant-setup'

/**
 * The setup questions as the server wrote them. The answers stay bound to the form they started from, so a newer read
 * elsewhere never re-bases them: their save is a conflict that shows what was saved instead. `onDone` hears a save that
 * stored the answers, and Use defaults for now. A conflict or a changed form shows the server's newer form in place;
 * an error shows the server's own sentence. With `onCancel` it sits inside Settings: no heading or opening, the
 * buttons in flow, and Cancel beside them.
 */
export function SetupScreen({ form: opened, onDone, onBack, onCancel, onForm = showSetupForm }: {
  form: SetupForm
  onDone: (notice: string) => void
  onBack?: () => void
  onCancel?: () => void
  /** Takes the server's newer form after a conflict or a changed form. */
  onForm?: (form: SetupForm) => void
}) {
  const [form, setForm] = useState(opened)
  const [answers, setAnswers] = useState<SetupAnswers>(opened.prefill)
  const [busy, setBusy] = useState<'save' | 'defaults' | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  const [conflict, setConflict] = useState<string | null>(null)
  const conflictRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (conflict) conflictRef.current?.scrollIntoView?.({ block: 'nearest' })
  }, [conflict])
  const steps = form.steps
  // Answers saved anywhere end first use: defaults no longer apply to them.
  const firstUse = form.offer === 'form' && form.record?.outcome !== 'answered' && form.record?.outcome !== 'kept'
  const level = form.questions.find((q) => q.kind === 'level')?.options.find((o) => o.id === answers.level)
  const blocked = !level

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
      if (res.state === 'conflict') {
        const recordMoved = res.record.version !== (form.record?.version ?? 0)
        setConflict(recordMoved
          ? `Saved on your other device at ${clockTime(res.record.changed_at)}: ${res.form ? savedLine(res.form, res.form.prefill) : ''}`
          : res.form && res.form.level_version === form.level_version
            ? 'Your rules changed in Settings > Rules since this opened. Check the answers and save again.'
            : `Your level changed to ${res.form ? levelName(res.form, res.form.prefill.level) : ''} since this opened. Check the answers and save again.`)
      }
      if (res.form) {
        setForm({ ...res.form, offer: form.offer, ordinary: form.ordinary })
        if (res.state === 'conflict') setAnswers(res.form.prefill)
        onForm(res.form)
      }
      if (res.state === 'form_changed') setProblem('What your team allows here changed since this opened. Check the answers and save again.')
    }, (err: unknown) => {
      if (useStore.getState().identityKey === identity) setProblem(`Not saved · ${errorSentence(err)}. Nothing changed.`)
    }).finally(() => setBusy(null))
  }

  return (
    <section aria-label="How I work" className="flex flex-col gap-4 text-ui-sm">
      {!onCancel && (
        <div className="flex items-center gap-2">
          <h2 className="flex-1 text-ui font-semibold">How I work</h2>
          {onBack && <Button className="sm:hidden" variant="link" size="sm" aria-label="Back to the conversation" onClick={onBack}>Back</Button>}
        </div>
      )}
      {conflict && (
        <Callout ref={conflictRef} role="status" tone="review" className="scroll-mt-2 text-ui-sm">
          <div className="flex items-start gap-2">
            <RefreshCw aria-hidden className="mt-0.5 size-4 shrink-0 text-accent" />
            <span>{conflict}</span>
          </div>
        </Callout>
      )}
      {firstUse && (form.record?.outcome === 'defaults' || (form.record?.offers ?? 0) >= 2) && (
        <p>You took the defaults last time. Want to choose?</p>
      )}
      {!onCancel && form.opening.length > 0 && (
        <div className="flex flex-col gap-1 text-muted">{form.opening.map((line) => <p key={line}>{line}</p>)}</div>
      )}
      <SetupQuestions questions={form.questions} answers={answers} onChange={setAnswers} disabled={busy !== null} locked={form.locked}
        after={{ level: <OrdinaryLines lines={form.ordinary} className="mt-2" /> }} />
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
      <div className={cn('flex flex-col gap-2', !onCancel && 'sticky bottom-0 bg-canvas pt-2 pb-[env(safe-area-inset-bottom)]')}>
        <div className="flex gap-2 *:min-w-0 max-sm:*:flex-1">
          <Button variant="primary" disabled={busy !== null || blocked} onClick={() => save('answered')}>
            {busy === 'save' ? 'Saving…' : primaryLabel(answers.level)}
          </Button>
          {firstUse && (
            <Button variant="secondary" disabled={busy !== null} onClick={() => save('defaults')}>
              {busy === 'defaults' ? 'Saving…' : 'Use defaults for now'}
            </Button>
          )}
          {onCancel && <Button variant="secondary" disabled={busy !== null} onClick={onCancel}>Cancel</Button>}
        </div>
        {firstUse && (
          <p className="text-muted">Until you choose, I work as {levelName(form, form.prefill.level)}. Change this any time in Settings → Assistant → How I work.</p>
        )}
      </div>
    </section>
  )
}

/** The member's agents whose sessions start as ordinary sessions, each with why and what the check found. */
export function OrdinaryLines({ lines, className }: { lines: SetupAgentLine[]; className?: string }) {
  if (lines.length === 0) return null
  return (
    <Callout tone="neutral" className={cn('text-ui-sm', className)}>
      <div className="flex items-start gap-2">
        <Info aria-hidden className="mt-0.5 size-4 shrink-0 text-muted" />
        <ul aria-label="Ordinary sessions" className="flex min-w-0 flex-col gap-1">
          {lines.map((l) => (
            <li key={l.agent}>
              {l.line}
              {l.detail && <> <DetailText text={l.detail} /></>}
            </li>
          ))}
        </ul>
      </div>
    </Callout>
  )
}

/** A detail such as "File: ~/.codex/auth.json": its label stays with the path, which is monospace. */
function DetailText({ text }: { text: string }) {
  const at = text.indexOf(': ')
  if (at < 0) return <code className="font-mono [overflow-wrap:anywhere]">{text}</code>
  return (
    <span className="inline-block max-w-full [overflow-wrap:anywhere]">
      {text.slice(0, at + 1)} <code className="font-mono">{text.slice(at + 2)}</code>
    </span>
  )
}
