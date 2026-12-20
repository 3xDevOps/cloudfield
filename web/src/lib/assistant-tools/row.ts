import type { ActionNames, ActionTarget, AssistantAction } from '@/lib/assistant-actions'

type Verb = [imperative: string, past: string, present: string]

export interface Phrase {
  verb: Verb | ((action: AssistantAction) => Verb)
  object: (action: AssistantAction, names: ActionNames) => string
}

/** What the dashboard knows of one assistant tool. */
export interface ToolRow {
  /** The RPC methods an acting tool may call, by its input where it says which: what a pending card and an action record name. */
  methods?: string | string[] | ((input: Record<string, unknown>) => string | undefined)
  /** A read tool's noun, singular and plural, by its input where that tells what it reads. */
  read?: [string, string] | ((input: Record<string, unknown>) => [string, string])
  phrase?: Phrase
  /** The target the call's own result names, ahead of any link: `null` for none, `undefined` to look further. */
  target?: (input: Record<string, unknown>, result: Record<string, unknown>) => ActionTarget | null | undefined
  /** The target when the result names no link, ahead of the session and workspace the call names. */
  unlinked?: ActionTarget
}

export function record(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}

export function text(value: unknown): string | undefined {
  return typeof value === 'string' && value !== '' ? value : typeof value === 'number' ? String(value) : undefined
}

export const words = (verb: string): Verb => {
  const stem = verb.replace(/e$/, '')
  return [verb.charAt(0).toUpperCase() + verb.slice(1), `${verb.charAt(0).toUpperCase() + verb.slice(1)}${verb.endsWith('e') ? 'd' : 'ed'}`, `${stem.charAt(0).toUpperCase() + stem.slice(1)}ing`]
}

export const runVerb = (verb: Verb, suffix = ''): Phrase => ({ verb, object: (a: AssistantAction, n: ActionNames) => `session ${runName(a, n)}${suffix}` })

export function runName(action: AssistantAction, names: ActionNames): string {
  const id = text(action.input.run_id) ?? (action.target?.kind === 'run' ? action.target.id : undefined)
  return id ? names.run(id) ?? id : ''
}

export function launchObject(kind: string) {
  return (action: AssistantAction, names: ActionNames) => {
    const workspace = text(action.input.workspace_id)
    const agent = text(action.input.harness)
    return [kind, workspace && `on ${names.workspace(workspace) ?? workspace}`, agent && `with ${names.agent(agent) ?? agent}`].filter(Boolean).join(' ')
  }
}

export function prName(action: AssistantAction, names: ActionNames): string {
  const result = record(action.result)
  const number = text(result.number) ?? text(record(result.pull_request).number) ?? text(record(result.pr).number) ?? text(action.input.number) ?? text(action.input.pr_number)
  return number ? `PR #${number}` : `the pull request of session ${runName(action, names)}`
}

export function alreadyGone(action: AssistantAction): boolean {
  return action.state === 'done' && record(action.result).state === 'not_found'
}
