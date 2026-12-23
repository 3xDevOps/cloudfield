import { addMention, completeAtEnd, completeTyped, type DraftMention, draftOf, moveMentions, peopleAt, sentMessage } from '@/lib/mentions'
import type { Member } from '@/lib/types'

const person = (id: string, display_name: string): Member => ({ id, display_name, color: '#000', role: 'collaborator' })
const hugo = person('m1', 'Hugo Huang')
const jean = person('m2', "Jean-Luc O'Brien")
const zoe = person('m3', 'Zoë Ångström')
const sam = person('m4', 'Sam')
const samLee = person('m5', 'Sam Lee')
const team = [zoe, samLee, hugo, sam, jean]

/** A draft written as text in which `[name]` is a picked person; `ids` name them in order. */
function draft(text: string, ...ids: string[]): { body: string; mentions: DraftMention[] } {
  let body = ''
  const mentions: DraftMention[] = []
  for (const part of text.split(/(\[[^\]]*\])/)) {
    if (!part.startsWith('[')) {
      body += part
      continue
    }
    const picked = `@${part.slice(1, -1)}`
    mentions.push({ member_id: ids[mentions.length] ?? 'm1', start: body.length, length: picked.length })
    body += picked
  }
  return { body, mentions }
}

describe('moveMentions', () => {
  const cases: [name: string, before: string, after: string][] = [
    ['typing before it', 'ask [Hugo Huang] now', 'please ask [Hugo Huang] now'],
    ['typing after it', 'ask [Hugo Huang] now', 'ask [Hugo Huang] right now'],
    ['a space typed onto its end', '[Hugo Huang]', '[Hugo Huang] '],
    ['punctuation typed onto its end', '[Hugo Huang]', "[Hugo Huang]'s"],
    ['deleting the space after it', '[Hugo Huang] and', '[Hugo Huang]and'],
    ['deleting before it', 'ask [Hugo Huang]', '[Hugo Huang]'],
    ['a letter typed before its "@"', 'ask [Hugo Huang]', 'ask x[Hugo Huang]'],
    ['an "@" typed before its "@"', '[Hugo Huang]', '@[Hugo Huang]'],
    ['deleting one of two "@"', '@[Hugo Huang]', '[Hugo Huang]'],
    ['a repeated full stop after a name that ends in one', '[Sam Jr.]', '[Sam Jr.].'],
    ['an emoji before it', '😀[Hugo Huang]', '😀😁[Hugo Huang]'],
    ['swapping one emoji for another before it', '😀[Hugo Huang]', '😁[Hugo Huang]'],
    ['a repeated emoji after a name that ends in one', '[Sam 😀]', '[Sam 😀]😀'],
    ['the same text pasted over it with more after', '[Hugo Huang]', '[Hugo Huang], look'],
  ]
  it.each(cases)('keeps a mention through %s', (_, before, after) => {
    const from = draft(before)
    const to = draft(after)
    expect(moveMentions(from.body, to.body, from.mentions)).toEqual(to.mentions)
  })

  it.each([
    ['typing inside it', 'ask [Hugo Huang] now', 'ask @Hugo xHuang now'],
    ['deleting its last letter', 'ask [Hugo Huang]', 'ask @Hugo Huan'],
    ['deleting its "@"', 'ask [Hugo Huang]', 'ask Hugo Huang'],
    ['a letter typed onto its end', 'ask [Hugo Huang]', 'ask @Hugo Huangs'],
    ['its own last letter typed again', '[Anna]', '@Annaa'],
    ['an accented letter typed onto its end', '[Hugo Huang]', '@Hugo Huangé'],
    ['an edit across its start', 'ask [Hugo Huang] now', 'Huang now'],
    ['an edit across its end', 'ask [Hugo Huang] now', 'ask @Hugo!'],
    ['pasting over it', 'ask [Hugo Huang] now', 'ask everyone now'],
    ['clearing the box', 'ask [Hugo Huang] now', ''],
  ])('drops a mention through %s', (_, before, after) => {
    const from = draft(before)
    expect(moveMentions(from.body, after, from.mentions)).toEqual([])
  })

  it('drops only the mention an edit touched', () => {
    const from = draft('[Sam] and [Hugo Huang] and [Sam]', 'm4', 'm1', 'm4')
    const to = draft('[Sam] and @Hugo and [Sam]', 'm4', 'm4')
    expect(moveMentions(from.body, to.body, from.mentions)).toEqual(to.mentions)
  })

  it('knows by the caret which of two people with one name was deleted', () => {
    const { body, mentions } = draft('[Sam] [Sam] ', 'm4', 'm9')
    expect(moveMentions(body, '@Sam ', mentions, 0)).toEqual([{ member_id: 'm9', start: 0, length: 4 }])
    expect(moveMentions(body, '@Sam ', mentions, 5)).toEqual([{ member_id: 'm4', start: 0, length: 4 }])
  })
})

describe('addMention', () => {
  it('replaces what was typed and puts the caret after the space', () => {
    expect(addMention('ask @hu', 4, 7, 'm1', 'Hugo Huang', [])).toEqual({ ...draft('ask [Hugo Huang] '), caret: 16 })
  })

  it('moves the mentions after it, keeps the list in body order and reuses a space already there', () => {
    const { mentions } = draft('[Sam] @hu or [Zoë]', 'm4', 'm3')
    const next = draft('[Sam] [Hugo Huang] or [Zoë]', 'm4', 'm1', 'm3')
    expect(addMention('@Sam @hu or @Zoë', 5, 8, 'm1', 'Hugo Huang', mentions)).toEqual({ ...next, caret: 17 })
  })
})

describe('sentMessage and draftOf', () => {
  it('trims, and drops the "@" of each mention but no other', () => {
    const { body, mentions } = draft('\n [Hugo Huang] mail a@b.c or @src and [Zoë Ångström]  \n', 'm1', 'm3')
    const sent = sentMessage(body, mentions)
    expect(sent.body).toBe('Hugo Huang mail a@b.c or @src and Zoë Ångström')
    expect(sent.mentions).toEqual([{ member_id: 'm1', start: 0, length: 10 }, { member_id: 'm3', start: 34, length: 12 }])
    expect(sent.mentions.map(({ start, length }) => sent.body.slice(start, start + length))).toEqual(['Hugo Huang', 'Zoë Ångström'])
  })

  it.each([
    ['no mention', ' plain text '],
    ['a mention alone', '[Hugo Huang]'],
    ['a mention at either end', '  [Hugo Huang] and [Sam]\n'],
    ['mentions side by side', '[Sam][Sam] [Sam]'],
    ['emoji around and in names', '😀 [Sam 😀] 👩‍💻 [Zoë]😁'],
    ['hyphens and apostrophes', "for [Jean-Luc O'Brien]'s review"],
    ['odd spaces within a name', '[Zoë\u00a0 Ång]'],
  ])('comes back as it was written, trimmed: %s', (_, text) => {
    const { body, mentions } = draft(text)
    const { body: trimmed, mentions: moved } = draft(text.trim())
    expect(draftOf(sentMessage(body, mentions))).toEqual({ body: trimmed, mentions: moved })
  })

  it('sends a name whole that ends in a space, at the end of the text too', () => {
    const { body, mentions } = draft('ask [Bob ] ', 'b1')
    expect(sentMessage(body, mentions)).toEqual({ body: 'ask Bob ', mentions: [{ member_id: 'b1', start: 4, length: 4 }] })
  })

  it('reads a message from a server that sends no mentions', () => {
    expect(draftOf({ body: 'Hugo Huang' })).toEqual({ body: 'Hugo Huang', mentions: [] })
  })
})

describe('peopleAt', () => {
  const at = (text: string, people = team, mentions?: DraftMention[]) => {
    const found = peopleAt(text, text.length, people, mentions)
    return found && [found.start, found.query, ...found.people.map((p) => p.id)]
  }

  it('lists everyone by name for a bare "@"', () => {
    expect(at('ask @')).toEqual([4, '', 'm1', 'm2', 'm4', 'm5', 'm3'])
  })

  it.each([
    ['@hu', [0, 'hu', 'm1']],
    ['@HUANG', [0, 'HUANG', 'm1']],
    ['@uang', [0, 'uang']],
    ["@o'b", [0, "o'b", 'm2']],
    ['@luc', [0, 'luc', 'm2']],
    ['@jean-l', [0, 'jean-l', 'm2']],
    ['@zoë å', [0, 'zoë å', 'm3']],
    ['@hugo ', [0, 'hugo ', 'm1']],
    ['@hugo is', null],
    ['@src/lib', [0, 'src/lib']],
    ['@src lib', null],
    ['one\n@sam', [4, 'sam', 'm4', 'm5']],
    ['@sam ', [0, 'sam ', 'm4', 'm5']],
    ['@sam\n', null],
    ['(@sam', [1, 'sam', 'm4', 'm5']],
    ['"@sam', [1, 'sam', 'm4', 'm5']],
    ['“@sam', [1, 'sam', 'm4', 'm5']],
    ['a@sam', null],
    ['mail a@b.c', null],
    ['😀 @sam l', [3, 'sam l', 'm5']],
  ])('reads %j', (text, expected) => {
    expect(at(text)).toEqual(expected)
  })

  it('puts the person whose whole name it is first', () => {
    expect(at('@sam', [person('a', 'Ali Sam'), samLee, sam])).toEqual([0, 'sam', 'm4', 'a', 'm5'])
  })

  it('reads only up to the caret', () => {
    expect(peopleAt('@hugo', 3, team)).toMatchObject({ start: 0, query: 'hu' })
  })

  it('is closed on a person already picked, also when a longer name begins the same', () => {
    const { body, mentions } = draft('[Sam]', 'm4')
    expect(at(body, team, mentions)).toBeNull()
    expect(at(`${body} `, team, mentions)).toBeNull()
    expect(at(`${body} @hu`, team, mentions)).toEqual([5, 'hu', 'm1'])
  })
})

interface Box { body: string; mentions: DraftMention[]; caret: number }

const bob = person('b1', 'Bob Tran')
const mary = person('b2', 'Mary Ann Smith')

/** Types `text` key by key at the box's caret, as a box does. */
function type(text: string, people: Member[], box: Box = { body: '', mentions: [], caret: 0 }, taken?: (words: string) => boolean): Box {
  for (const key of text) {
    const caret = box.caret + key.length
    const after = box.body.slice(0, box.caret) + key + box.body.slice(box.caret)
    box = completeTyped(box.body, after, caret, people, box.mentions, taken) ?? { body: after, mentions: moveMentions(box.body, after, box.mentions, caret), caret }
  }
  return box
}

describe('completeTyped', () => {
  it.each([
    ['@bob can', '@Bob Tran can'],
    ['@bob ta', '@Bob Tran ta'],
    ['@bob, ', '@Bob Tran, '],
    ["@bob's turn", "@Bob Tran's turn"],
    ['@bob\nlook', '@Bob Tran\nlook'],
    ['@Bob Tran ', '@Bob Tran '],
    ['@bob tran can', '@Bob Tran can'],
    ['@mary ann c', '@Mary Ann Smith c'],
    ['@mary ann can you check', '@Mary Ann Smith can you check'],
    ['(@bob) and @mary, look', '(@Bob Tran) and @Mary Ann Smith, look'],
    ['@bob - can', '@Bob Tran - can'],
  ])('completes "%s" as it is typed, and keeps the words after it', (typed, shown) => {
    const { body, mentions, caret } = type(typed, [bob, mary])
    expect([body, caret]).toEqual([shown, shown.length])
    expect(mentions.map(({ start, length }) => body.slice(start, start + length))).toEqual(shown.match(/@Bob Tran|@Mary Ann Smith/g))
  })

  it.each([
    ['still the start of a name', '@bob t', [bob]],
    ['a longer word', '@bobby can', [bob]],
    ['a word nobody has', '@src can', [bob]],
    ['a later word of a name', '@tran can', [bob]],
    ['an address', '@bob@example.test can', [bob]],
    ['a handle', '@bob-tran look', [bob]],
    ['a path', '@sam/ui is broken', [sam]],
    ['two people who share the words', '@bob can', [bob, person('b9', 'Bob Lee')]],
    ['two who share them once the list holds one', '@bob ta', [bob, person('b9', 'Bob Lee')]],
    ['two people of one name', '@bob tran can', [bob, person('b9', 'Bob Tran')]],
  ])('leaves %s as text', (_, typed, people) => {
    expect(type(typed, people)).toEqual({ body: typed, mentions: [], caret: typed.length })
  })

  it('takes a whole name before one that only starts with it', () => {
    expect(type('@sam can', [samLee, sam])).toMatchObject({ body: '@Sam can', mentions: [{ member_id: 'm4', start: 0, length: 4 }] })
    expect(type('@sam lee can', [samLee, sam])).toMatchObject({ body: '@Sam Lee can', mentions: [{ member_id: 'm5' }] })
    expect(type('@sam can', [samLee, sam, person('m9', 'Sam')]).mentions).toEqual([])
  })

  it('works in the middle of a text, between other mentions', () => {
    const { body, mentions } = draft('[Zoë] ask  and [Sam]', 'm3', 'm4')
    const done = type('@bob c', [bob], { body, mentions, caret: 9 })
    expect([done.body, done.caret]).toEqual(['@Zoë ask @Bob Tran c and @Sam', 20])
    expect(done.mentions.map(({ member_id, start, length }) => [member_id, done.body.slice(start, start + length)])).toEqual([['m3', '@Zoë'], ['b1', '@Bob Tran'], ['m4', '@Sam']])
  })

  it('takes a paste, a replaced selection or a finished composition as one edit after a typed name, and completes nothing inside one', () => {
    expect(completeTyped('@bob ', '@bob can you', 12, [bob], [])).toMatchObject({ body: '@Bob Tran can you', caret: 17 })
    expect(completeTyped('', '@bob can you', 12, [bob], [])).toBeUndefined()
    expect(completeTyped('@bob xx now', '@bob can now', 8, [bob], [])).toMatchObject({ body: '@Bob Tran can now', caret: 13 })
  })

  it('completes nothing on a deletion, or when the words name a file too', () => {
    expect(completeTyped('@bob  can', '@bob can', 5, [bob], [])).toBeUndefined()
    expect(type('@bob can', [bob], undefined, (words) => words === 'bob').mentions).toEqual([])
  })

  it.each([
    ['Wei Li', 'like this?'],
    ['Bob T', 'take a look'],
    ['Sam W', 'what about it'],
    ['Mary Ann Smith', 'ann can you check'],
    ['Jo An', 'and then'],
    ['Kim I', 'I think so'],
  ])('leaves what follows a picked %s alone: "%s"', (name, text) => {
    const someone = person('p1', name)
    const picked = addMention('@', 0, 1, someone.id, name, [])
    expect(type(text, [someone], picked)).toMatchObject({ body: `@${name} ${text}`, mentions: picked.mentions })
  })

  it('never changes a sentence typed after a picked mention', () => {
    // A fixed seed, so a failure repeats.
    let seed = 732
    const next = (below: number) => (seed = (seed * 48271) % 2147483647) % below
    const parts = ['b', 'bob', 'Bob Tran', 'tran', 't', 'tr', 'ann', 'mary ann', 'smith', 'li', "'s", ', ', ' ', '  ', '.', '\n', '-', '😀', 'é', '7']
    for (let round = 0; round < 500; round++) {
      const someone = [bob, mary, sam, samLee][next(4)]!
      const picked = addMention('ask @', 4, 5, someone.id, someone.display_name, [])
      const sentence = Array.from({ length: 1 + next(8) }, () => parts[next(parts.length)]).join('')
      expect(type(sentence, [bob, mary, sam, samLee], picked)).toEqual({ body: picked.body + sentence, mentions: picked.mentions, caret: picked.body.length + sentence.length })
    }
  })
})

describe('completeAtEnd', () => {
  it.each([
    ['can you check @bob', 'can you check @Bob Tran', 'b1'],
    ['@Bob Tran', '@Bob Tran', 'b1'],
    ['cc @sam', 'cc @Sam', 'm4'],
    ['cc @sam ', 'cc @Sam ', 'm4'],
  ])('ends the name "%s" ends in', (body, shown, member) => {
    const done = completeAtEnd(body, [bob, samLee, sam], [])!
    expect([done.body, done.caret]).toEqual([shown, shown.length])
    expect(done.mentions.map(({ member_id, start, length }) => [member_id, start + length])).toEqual([[member, shown.trimEnd().length]])
  })

  it.each([
    ['part of a name', '@bo', [bob]],
    ['a word nobody has', '@src', [bob]],
    ['two people who share the words', '@bob', [bob, person('b9', 'Bob Lee')]],
    ['no name', 'done', [bob]],
  ])('leaves %s as text', (_, body, people) => {
    expect(completeAtEnd(body, people, [])).toBeUndefined()
  })

  it('leaves a picked person, and words that name something else', () => {
    const { body, mentions } = draft('[Sam]', 'm4')
    expect(completeAtEnd(body, [sam, samLee], mentions)).toBeUndefined()
    expect(completeAtEnd('@bob', [bob], [], () => true)).toBeUndefined()
  })
})
