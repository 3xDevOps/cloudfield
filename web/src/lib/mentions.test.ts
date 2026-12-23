import { addMention, type DraftMention, draftOf, exactPerson, moveMentions, peopleAt, sentMessage, withoutTypedRest } from '@/lib/mentions'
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

describe('withoutTypedRest', () => {
  const picked = [{ member_id: 'm1', start: 3, length: 11 }]

  it('takes a last name typed after its first already picked the person', () => {
    expect(withoutTypedRest('to @Hugo Huang huang ok', 20, picked)).toEqual({ body: 'to @Hugo Huang ok', mentions: picked, caret: 14 })
  })

  it.each([['to @Hugo Huang hua', 18], ['to @Hugo Huang and Huang', 24]])('leaves "%s" alone', (body, caret) => {
    expect(withoutTypedRest(body, caret, picked)).toBeUndefined()
  })

  it('has nothing to take after a name of one word', () => {
    expect(withoutTypedRest('@Sam', 4, [{ member_id: 'm4', start: 0, length: 4 }])).toBeUndefined()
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
  ])('comes back as it was written, trimmed: %s', (_, text) => {
    const { body, mentions } = draft(text)
    const { body: trimmed, mentions: moved } = draft(text.trim())
    expect(draftOf(sentMessage(body, mentions))).toEqual({ body: trimmed, mentions: moved })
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

describe('exactPerson', () => {
  it('names the one person whose first or whole name was typed', () => {
    expect(exactPerson('hugo', team)).toBe(hugo)
    expect(exactPerson('Hugo Huang', team)).toBe(hugo)
    expect(exactPerson('JEAN-LUC', team)).toBe(jean)
    expect(exactPerson('sam lee', team)).toBe(samLee)
  })

  it('names nobody when two could be meant, or for part of a name', () => {
    expect(exactPerson('sam', team)).toBeUndefined()
    expect(exactPerson('hugo huang', [hugo, person('m9', 'Hugo Huang')])).toBeUndefined()
    expect(exactPerson('hug', team)).toBeUndefined()
    expect(exactPerson('huang', team)).toBeUndefined()
    expect(exactPerson('', team)).toBeUndefined()
  })
})
