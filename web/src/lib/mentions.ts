import type { Member, RoomMention, RoomMessage } from '@/lib/types'

/** A picked person in a box: `length` UTF-16 units from `start` read "@Hugo Huang". A list of them is in body order. */
export interface DraftMention {
  member_id: string
  start: number
  length: number
}

/**
 * The mentions left after one edit turned `before` into `after`. A mention whose own characters changed is dropped, and
 * so is one a letter is typed straight onto. Typing or deleting a repeated letter can be read as an edit at several
 * places: the reading that keeps most mentions wins, then the one that ends at `caret`, the caret after the edit.
 */
export function moveMentions(before: string, after: string, mentions: DraftMention[], caret = after.length): DraftMention[] {
  if (before === after || mentions.length === 0) return mentions
  const shorter = Math.min(before.length, after.length)
  let prefix = 0
  while (prefix < shorter && before[prefix] === after[prefix]) prefix++
  let suffix = 0
  while (suffix < shorter && before[before.length - 1 - suffix] === after[after.length - 1 - suffix]) suffix++
  const slack = Math.max(0, prefix + suffix - shorter)
  const removed = before.length - prefix - suffix + slack
  const shift = after.length - before.length
  const inserted = removed + shift

  const left = (start: number) => mentions.flatMap((mention) => {
    const end = mention.start + mention.length
    if (start + removed <= mention.start) return [{ ...mention, start: mention.start + shift }]
    if (start < end || (start === end && /^[\p{L}\p{N}\p{M}_]/u.test(after.slice(start, start + inserted)))) return []
    return [mention]
  })
  let best = left(prefix)
  let distance = Math.abs(prefix + inserted - caret)
  for (let start = prefix - 1; start >= prefix - slack; start--) {
    const kept = left(start)
    const away = Math.abs(start + inserted - caret)
    if (kept.length > best.length || (kept.length === best.length && away < distance)) {
      best = kept
      distance = away
    }
  }
  return best
}

/** Puts "@Name " in place of the typed "@que", which runs from `trigger` to `caret`. */
export function addMention(body: string, trigger: number, caret: number, member: string, name: string, mentions: DraftMention[]): { body: string; mentions: DraftMention[]; caret: number } {
  const picked = `@${name}`
  const next = `${body.slice(0, trigger)}${picked} ${body.slice(caret).replace(/^ /, '')}`
  const shift = next.length - body.length
  return {
    body: next,
    mentions: [
      ...mentions.filter((mention) => mention.start < trigger),
      { member_id: member, start: trigger, length: picked.length },
      ...mentions.filter((mention) => mention.start >= caret).map((mention) => ({ ...mention, start: mention.start + shift })),
    ],
    caret: trigger + picked.length + 1,
  }
}

/**
 * The draft without the rest of a name typed again right after its mention, else undefined. A space after "@Bob" already
 * picked Bob Tran, so "Tran" typed on is the name typed out, not a word of its own.
 */
export function withoutTypedRest(body: string, caret: number, mentions: DraftMention[]): { body: string; mentions: DraftMention[]; caret: number } | undefined {
  for (const { start, length } of mentions) {
    const end = start + length
    const rest = body.slice(start, end).replace(/^\S+/, '')
    if (rest === '' || body.slice(end, caret).toLowerCase() !== rest.toLowerCase()) continue
    const next = body.slice(0, end) + body.slice(caret)
    return { body: next, mentions: moveMentions(body, next, mentions, end), caret: end }
  }
}

/** What a draft sends: the trimmed text without the "@" of each mention, whose ranges then cover the name alone. */
export function sentMessage(body: string, mentions: DraftMention[]): { body: string; mentions: RoomMention[] } {
  let text = ''
  let from = body.length - body.trimStart().length
  const sent = mentions.map((mention) => {
    text += body.slice(from, mention.start)
    from = mention.start + 1
    return { member_id: mention.member_id, start: text.length, length: mention.length - 1 }
  })
  return { body: text + body.slice(from).trimEnd(), mentions: sent }
}

/** The draft a stored message came from. */
export function draftOf(message: Pick<RoomMessage, 'body' | 'mentions'>): { body: string; mentions: DraftMention[] } {
  let body = ''
  let from = 0
  const mentions = (message.mentions ?? []).map((mention) => {
    body += message.body.slice(from, mention.start)
    from = mention.start
    const start = body.length
    body += '@'
    return { member_id: mention.member_id, start, length: mention.length + 1 }
  })
  return { body: body + message.body.slice(from), mentions }
}

/** Whether the query begins the name or any later word of it. Both are lower case. */
const begins = (name: string, query: string) => [' ', '-', '_'].some((gap) => ` ${name}`.includes(gap + query))

/**
 * The "@word" the caret is in or right after, with the people it matches. It runs over a space only while someone
 * matches, and an "@" that already names one of `mentions` is not one.
 */
export function peopleAt(text: string, caret: number, people: Member[], mentions: DraftMention[] = []): { start: number; query: string; people: Member[] } | null {
  const query = /(?:^|[\s\p{Ps}\p{Pi}"'])@([^@\n]*)$/u.exec(text.slice(0, caret))?.[1]
  if (query === undefined) return null
  const start = caret - query.length - 1
  if (mentions.some((mention) => mention.start === start)) return null
  const matches = people
    .filter((person) => begins(person.display_name.toLowerCase(), query.toLowerCase()))
    .sort((a, b) => a.display_name.localeCompare(b.display_name))
  return matches.length === 0 && /\s/.test(query) ? null : { start, query, people: matches }
}

/** The one person whose first or whole name `query` is. */
export function exactPerson(query: string, people: Member[]): Member | undefined {
  const typed = query.toLowerCase()
  const named = people.filter((person) => {
    const name = person.display_name.toLowerCase()
    return name === typed || name.split(/\s/, 1)[0] === typed
  })
  return named.length === 1 ? named[0] : undefined
}
