import { call } from '@/lib/api'

/** The server feature that turns on the setup questions in place of the approval card. */
export const carryAnswersFeature = 'assistant-carry-answers'

export type SetupCap = { disabled: boolean; reason: string; workspaces: string[]; admins: string[]; request?: string }
export type SetupOption = { id: string; label: string; line?: string; tag?: string; cap?: SetupCap }
export type SetupQuestion = {
  id: string
  kind: string
  text: string
  tag?: string
  note?: string
  placeholder?: string
  optional?: boolean
  typed?: boolean
  options: SetupOption[]
}
export type SetupLine = { id: string; text: string; action?: { label: string; target: string } }
/** An agent whose sessions start as ordinary sessions, and the sentence saying why. */
export type SetupAgentLine = { agent: string; reason?: string; line: string; detail?: string }
export type SetupAnswers = { level: string; chips: string[]; typed?: string }
export type SetupOutcome = 'shown' | 'defaults' | 'answered' | 'card_shown' | 'kept'
export type SetupRecord = {
  version: number
  form_version: number
  path: 'new' | 'existing'
  outcome: SetupOutcome
  level?: string
  chips: string[]
  offers: number
  via: string
  device?: string
  shown_at: string
  answered_at?: string
  changed_at: string
}
export type SetupForm = {
  form_version: number
  digest: string
  offer: 'form' | 'card' | 'none'
  opening: string[]
  questions: SetupQuestion[]
  summary: SetupLine[]
  prefill: SetupAnswers
  steps: number[]
  level_version: number
  record?: SetupRecord
  assistant_off: boolean
  ordinary: SetupAgentLine[]
  kept: Record<string, string>
}
export type SetupSaveResult = { state: 'saved' | 'conflict' | 'form_changed'; record: SetupRecord; form?: SetupForm }

export const setupApi = {
  get: () => call<SetupForm>('assistant.setup.get'),
  save: (form: SetupForm, outcome: SetupOutcome, answers?: SetupAnswers) =>
    call<SetupSaveResult>('assistant.setup.save', {
      form_version: form.form_version,
      digest: form.digest,
      base_version: form.record?.version ?? 0,
      level_version: form.level_version,
      outcome,
      ...(answers && { answers }),
    }),
}

/** The name a person reads for a level id, from the form's own options. */
export function levelName(form: SetupForm, level: string | undefined): string {
  return form.questions.find((q) => q.kind === 'level')?.options.find((o) => o.id === level)?.label ?? level ?? ''
}

/** One line on what a saved setup holds: its level and the chips it asks first about. */
export function savedLine(form: SetupForm, record: Pick<SetupRecord, 'level' | 'chips'>): string {
  const chips = form.questions.find((q) => q.kind === 'ask_first')?.options.filter((o) => record.chips.includes(o.id)).map((o) => o.label) ?? []
  return `${levelName(form, record.level)}.${chips.length > 0 ? ` Ask me first about ${chips.join(', ')}.` : ''}`
}
