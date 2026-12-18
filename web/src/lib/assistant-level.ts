import { call } from '@/lib/api'

export type ScopePause = { server?: boolean; workspace_id?: string; paused_at: string; paused_by: string; via: string }
export type AssistantLevel = { level: string; accept: number[]; version: number; updated_at: string }
export type LevelWorkspace = {
  workspace_id: string
  name: string
  effective?: string
  max: string
  pending?: boolean
  revoked?: boolean
  pause?: ScopePause
}
export type LevelChange = { version: number; from: string; to: string; words: string; source_ref: string; via: string; at: string }
export type LevelGetResult = {
  level: AssistantLevel | null
  steps_on: number[]
  workspaces: LevelWorkspace[]
  pause?: { paused_at: string; via: string }
  server_pause?: ScopePause
  changes: LevelChange[]
  before?: string
}

export const levelApi = {
  get: (limit = 20) => call<LevelGetResult>('assistant.level.get', { limit }),
  set: (level: string, baseVersion: number) => call<{ level: AssistantLevel }>('assistant.level.set', { level, base_version: baseVersion }),
}

/** The levels, from the most the Assistant does alone to the least, with the names a person reads. */
export const levels: { id: string; name: string }[] = [
  { id: 'carry', name: 'Carry it end to end' },
  { id: 'keep_moving', name: 'Keep work moving' },
  { id: 'answer_routine', name: 'Answer the routine' },
  { id: 'ask_everything', name: 'Ask me everything' },
]

export function levelLabel(id: string | undefined): string {
  return levels.find((l) => l.id === id)?.name ?? id ?? ''
}

/** Whether level `a` does more alone than level `b`. */
export function above(a: string, b: string): boolean {
  const rank = (id: string) => levels.length - levels.findIndex((l) => l.id === id)
  return rank(a) > rank(b)
}
