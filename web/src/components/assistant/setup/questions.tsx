import { useId } from 'react'
import { AskAdmin } from '@/components/assistant/setup/ask-admin'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Radio, RadioGroup } from '@/components/ui/radio'
import type { SetupAnswers, SetupCap, SetupLock, SetupQuestion } from '@/lib/assistant-setup'
import { useStore } from '@/store'

/** `locked` holds the answers whose rule only Settings > Rules changes: a restriction the member kept, or a rule they edited there. */
type QuestionProps = { question: SetupQuestion; answers: SetupAnswers; onChange: (a: SetupAnswers) => void; disabled: boolean; locked?: Record<string, SetupLock> }

function Heading({ question, id }: { question: SetupQuestion; id: string }) {
  return (
    <p id={id} className="text-ui font-medium">
      {question.text}
      {question.tag && <span className="ml-2 text-ui-sm font-normal text-muted">{question.tag}</span>}
    </p>
  )
}

function LevelQuestion({ question, answers, onChange, disabled }: QuestionProps) {
  const id = useId()
  const cap = question.options.find((o) => o.id === answers.level)?.cap
  return (
    <fieldset className="flex flex-col gap-2" aria-labelledby={id}>
      <Heading question={question} id={id} />
      <RadioGroup value={answers.level} onValueChange={(level) => onChange({ ...answers, level })} disabled={disabled}>
        {question.options.map((o) => (
          <div key={o.id} className="flex items-start gap-2">
            <Radio id={`${id}-${o.id}`} value={o.id} aria-describedby={`${id}-${o.id}-line`} className="mt-1" />
            <div className="flex min-w-0 flex-col gap-0.5">
              <label htmlFor={`${id}-${o.id}`} className="text-ui-sm">
                {o.label}
                {o.tag && <span className="ml-2 rounded-control bg-chrome px-1.5 py-0.5 text-ui-xs text-muted">{o.tag}</span>}
              </label>
              <p id={`${id}-${o.id}-line`} className="text-ui-sm text-muted">{o.line}</p>
            </div>
          </div>
        ))}
      </RadioGroup>
      {cap && <CapLine cap={cap} />}
      {question.note && <p className="text-ui-sm text-muted">{question.note}</p>}
    </fieldset>
  )
}

/** Why the team's limit applies, with who can change it. */
export function CapLine({ cap }: { cap: SetupCap }) {
  return (
    <div className="flex flex-wrap items-center gap-x-2 text-ui-sm text-muted">
      <span>{cap.reason}</span>
      <AskAdmin cap={cap} />
    </div>
  )
}

/** Why an answer is locked, with the way to Settings > Rules, where a kept restriction's row has Lift; `name` tells one answer's link from another's. */
function LockNote({ lock, name, id }: { lock: SetupLock; name: string; id: string }) {
  const kept = lock.why === 'kept'
  const link = kept ? 'Review or lift in Rules' : 'Open Rules'
  return (
    <span id={id} className="text-ui-sm text-muted">
      {kept ? 'Restriction kept' : 'Edited in Rules'} ·{' '}
      <Button variant="link" aria-label={`${link}: ${name}`}
        onClick={() => useStore.getState().navigate('settings', { section: 'rules' })}>
        {link}
      </Button>
    </span>
  )
}

function AskFirstQuestion({ question, answers, onChange, disabled: busy, locked = {} }: QuestionProps) {
  const id = useId()
  const disabled = busy || question.read_only === true
  const toggle = (chip: string, on: boolean) =>
    onChange({ ...answers, chips: on ? [...answers.chips, chip] : answers.chips.filter((c) => c !== chip) })
  return (
    <fieldset className="flex flex-col gap-2" aria-labelledby={id}>
      <Heading question={question} id={id} />
      <div className="flex flex-wrap gap-x-4 gap-y-2">
        {question.options.map((o) => (
          <div key={o.id} className="flex flex-wrap items-center gap-x-2 text-ui-sm">
            <label className="flex items-center gap-2">
              <Checkbox checked={answers.chips.includes(o.id)} disabled={disabled || o.id in locked} aria-describedby={locked[o.id] && `${id}-${o.id}-lock`}
                onCheckedChange={(on) => toggle(o.id, on === true)} />
              {o.label}
            </label>
            {locked[o.id] && <LockNote lock={locked[o.id]} name={o.label} id={`${id}-${o.id}-lock`} />}
          </div>
        ))}
      </div>
      {question.typed && (
        <Input
          aria-label={question.placeholder}
          placeholder={question.placeholder}
          maxLength={500}
          disabled={disabled || 'typed' in locked}
          aria-describedby={locked.typed && `${id}-typed-lock`}
          value={answers.typed ?? ''}
          onChange={(e) => onChange({ ...answers, typed: e.target.value })}
        />
      )}
      {question.typed && locked.typed && <LockNote lock={locked.typed} name={answers.typed || question.placeholder || ''} id={`${id}-typed-lock`} />}
      {question.note && <p className="text-ui-sm text-muted">{question.note}</p>}
    </fieldset>
  )
}

/** Renders each question by its kind; a later form version adds its kinds here. */
const renderers: Record<string, (p: QuestionProps) => React.ReactNode> = {
  level: (p) => <LevelQuestion {...p} />,
  ask_first: (p) => <AskFirstQuestion {...p} />,
}

/** `after` holds what sits under a question, by its kind. */
export function SetupQuestions({ questions, after, ...rest }: Omit<QuestionProps, 'question'> & {
  questions: SetupQuestion[]
  after?: Record<string, React.ReactNode>
}) {
  return (
    <div className="flex flex-col gap-4">
      {questions.map((question) => {
        const render = renderers[question.kind]
        return render ? <div key={question.id}>{render({ question, ...rest })}{after?.[question.kind]}</div> : null
      })}
    </div>
  )
}
