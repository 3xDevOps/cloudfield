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

/** What a draft sends: the trimmed text without the "@" of each mention, whose ranges then cover the name alone. */
export function sentMessage(body: string, mentions: DraftMention[]): { body: string; mentions: RoomMention[] } {
  let text = ''
  let from = body.length - body.trimStart().length
  const sent = mentions.map((mention) => {
    text += body.slice(from, mention.start)
    from = mention.start + 1
    return { member_id: mention.member_id, start: text.length, length: mention.length - 1 }
  })
  // A name can end in a space, which is not the text's to lose.
  const last = mentions.at(-1)
  return { body: text + body.slice(from, Math.max(body.trimEnd().length, last ? last.start + last.length : 0)), mentions: sent }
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
 * The "@word" the caret is in or right after, with the people it matches, one whose whole name it is first. It runs over
 * a space only while someone matches, and an "@" that already names one of `mentions` is not one.
 */
export function peopleAt(text: string, caret: number, people: Member[], mentions: DraftMention[] = []): { start: number; query: string; people: Member[] } | null {
  const query = /(?:^|[\s\p{Ps}\p{Pi}"'])@([^@\n]*)$/u.exec(text.slice(0, caret))?.[1]
  if (query === undefined) return null
  const start = caret - query.length - 1
  if (mentions.some((mention) => mention.start === start)) return null
  const typed = query.toLowerCase()
  const whole = (person: Member) => person.display_name.toLowerCase() === typed.trimEnd()
  const matches = people
    .filter((person) => whole(person) || begins(person.display_name.toLowerCase(), typed))
    .sort((a, b) => Number(whole(b)) - Number(whole(a)) || a.display_name.localeCompare(b.display_name))
  return matches.length === 0 && /\s/.test(query) ? null : { start, query, people: matches }
}

/** What a word goes on with; an "@" would make it an address, a "-" or "/" a handle or a path. */
const wordGoesOn = /^[\p{L}\p{N}\p{M}_@/-]/u

/**
 * The draft once a name typed out by hand has ended, else undefined. The "@word" is left open while it still begins
 * someone's name; when the edit from `before` to `after`, made at `caret`, ends that, the whole words typed until then
 * become the one person whose whole name they are, else the one whose name starts with them, and what was typed after
 * them stays as it is. `mentions` are those of `before`. `taken` says that the words also name something else, such as a file.
 */
export function completeTyped(before: string, after: string, caret: number, people: Member[], mentions: DraftMention[], taken?: (words: string) => boolean): { body: string; mentions: DraftMention[]; caret: number } | undefined {
  const replaced = before.length - (after.length - caret)
  if (replaced < 0 || before.slice(replaced) !== after.slice(caret)) return undefined
  let edit = 0
  while (edit < Math.min(replaced, caret) && before[edit] === after[edit]) edit++
  const open = peopleAt(after, edit, people, mentions)
  if (edit === caret || !open?.people.length) return undefined
  const typed = after.slice(open.start + 1, caret)
  if (people.some((person) => begins(person.display_name.toLowerCase(), typed.toLowerCase()))) return undefined
  let words = ''
  let named: Member[] = []
  for (const person of people) {
    const name = person.display_name.split(/\s+/)
    for (let count = 1; count <= name.length; count++) {
      const first = name.slice(0, count).join(' ')
      const rest = typed.slice(first.length)
      if (first === '' || first.length < words.length || rest === '' || wordGoesOn.test(rest)) continue
      if (typed.slice(0, first.length).toLowerCase() !== first.toLowerCase()) continue
      named = first.length > words.length ? [person] : [...named, person]
      words = typed.slice(0, first.length)
    }
  }
  const whole = named.filter((person) => person.display_name.toLowerCase() === words.toLowerCase())
  const [person, another] = whole.length > 0 ? whole : named
  if (!person || another || taken?.(words)) return undefined
  const mention = { member_id: person.id, start: open.start, length: person.display_name.length + 1 }
  const end = mention.start + mention.length
  const body = `${after.slice(0, mention.start)}@${person.display_name}${after.slice(mention.start + 1 + words.length)}`
  const others = moveMentions(after, body, moveMentions(before, after, mentions, caret), end)
  return { body, mentions: [...others, mention].sort((a, b) => a.start - b.start), caret: caret + body.length - after.length }
}

/** `completeTyped` for a draft that is sent: that ends the name its text ends in. */
export function completeAtEnd(body: string, people: Member[], mentions: DraftMention[], taken?: (words: string) => boolean): ReturnType<typeof completeTyped> {
  const done = completeTyped(body, `${body}\n`, body.length + 1, people, mentions, taken)
  return done && { ...done, body: done.body.slice(0, -1), caret: done.caret - 1 }
}
