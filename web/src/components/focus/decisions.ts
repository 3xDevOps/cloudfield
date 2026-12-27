import { ApiError } from '@/lib/api'
import type { AttentionItem, AttentionQuestion, QuestionOption, QuestionPicture } from '@/lib/types'

export type Viewport = QuestionPicture['viewport']

export interface Choice {
  id: string
  letter: string
  label: string
  pictures: Record<Viewport, QuestionPicture[]>
}

/** Questions of one session under one group id, or one question with pictures alone. */
export interface DecisionGroup {
  key: string
  item: AttentionItem
  name?: string
  /** Blockers first, then the server's order. */
  items: AttentionItem[]
  /** Full membership when the group is split across inbox tabs. */
  batch?: AttentionItem[]
}

const hasPictures = (q: AttentionQuestion) => (q.options ?? []).some((option) => (option.pictures?.length ?? 0) > 0)

/** Focus shows a question with pictures or in a group; any other question keeps its plain card. */
export const isDecision = (q: AttentionQuestion | undefined): q is AttentionQuestion => q !== undefined && (q.group !== undefined || hasPictures(q))

export const blocks = (q: AttentionQuestion) => q.urgency === 'blocking' || (q.source === 'needs-input' && !q.ended)

/** Options keep the asker's order; the letter is the position, so it never moves. */
export function choices(q: Pick<AttentionQuestion, 'options'>): Choice[] {
  return (q.options ?? []).map((option: QuestionOption, index) => ({
    id: option.id,
    letter: String.fromCharCode(65 + index),
    label: option.label,
    pictures: {
      desktop: (option.pictures ?? []).filter((picture) => picture.viewport === 'desktop'),
      phone: (option.pictures ?? []).filter((picture) => picture.viewport === 'phone'),
    },
  }))
}

export const choiceOf = (q: Pick<AttentionQuestion, 'options'>, id: string | undefined) => choices(q).find((choice) => choice.id === id)

export const pictureCount = (q: AttentionQuestion) => (q.options ?? []).reduce((sum, option) => sum + (option.pictures?.length ?? 0), 0)

export function decisionGroups(items: AttentionItem[]): DecisionGroup[] {
  const groups = new Map<string, DecisionGroup>()
  for (const item of items) {
    const q = item.question
    if (item.kind !== 'ask' || !isDecision(q)) continue
    const key = `${item.run_id}:${q.group ? `group:${q.group.id}` : q.id}`
    const group = groups.get(key) ?? { key, item, name: q.group?.name, items: [] }
    group.items.push(item)
    groups.set(key, group)
  }
  for (const group of groups.values()) group.items.sort((a, b) => Number(blocks(b.question!)) - Number(blocks(a.question!)))
  return [...groups.values()]
}

/** The group a question belongs to, also for a plain question the group holds. */
export const decisionGroupOf = (groups: DecisionGroup[], questionID: string | undefined) =>
  questionID === undefined ? undefined : groups.find((group) => group.items.some((item) => item.question!.id === questionID))

/**
 * What a refused answer means for the person: the question moved to a new version, another answer won, the option's
 * pictures expired, or any other refusal, whose server words are shown. Only the conflict's data.reason tells them
 * apart, never its message; `pictures_out_of_date` is the server's earlier name for the expired refusal.
 */
export function refusalOf(err: unknown): 'changed' | 'answered' | 'expired' | 'failed' {
  return reasons[reasonOf(err) ?? ''] ?? 'failed'
}

/** The reason the server gave for refusing a question action, if it refused one. */
export function reasonOf(err: unknown): string | undefined {
  return err instanceof ApiError && err.code === codeConflict ? String(err.data?.reason) : undefined
}

const codeConflict = -32003
const reasons: Record<string, 'changed' | 'answered' | 'expired'> = {
  version_changed: 'changed',
  already_answered: 'answered',
  pictures_expired: 'expired',
  pictures_out_of_date: 'expired',
}

/** `mixed`: some counted pictures were taken at the current commit, so only some predate the move. */
export type Proof = { kind: 'outdated'; before: string; after: string; dirty: boolean; mixed: boolean } | { kind: 'expired' }

/**
 * Whether an option's own pictures still show what it would ship, by the rule the server records an answer with: out of
 * date once a verified, kept picture was taken at another checkout than the session's current one or the checkout has
 * uncommitted changes, which warns, and expired once the session kept none of them, which refuses the option. A picture
 * whose revision is unknown never makes them out of date.
 */
export function proofOf(q: AttentionQuestion, optionID: string): Proof | undefined {
  const pictures = q.options?.find((option) => option.id === optionID)?.pictures ?? []
  if (pictures.length > 0 && pictures.every((picture) => picture.expired)) return { kind: 'expired' }
  const now = q.current_revision
  const dirty = q.current_dirty === true
  const kept = pictures.filter((picture) => picture.verified && !picture.expired && picture.revision)
  const moved = now ? (kept.find((picture) => picture.revision !== now) ?? (dirty ? kept[0] : undefined)) : undefined
  const mixed = kept.some((picture) => picture.revision === now)
  return moved && now ? { kind: 'outdated', before: moved.revision!.slice(0, 7), after: now.slice(0, 7), dirty, mixed } : undefined
}

export const plural = (count: number, noun: string) => `${count} ${noun}${count === 1 ? '' : 's'}`
