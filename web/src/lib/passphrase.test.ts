import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { makePassphrase } from '@/lib/passphrase'

const goList = /strings\.Split\(`([^`]*)`/.exec(readFileSync(path.join(path.dirname(fileURLToPath(import.meta.url)), '../../../internal/signinfile/words.go'), 'utf8'))![1]!.split(/\s+/)

afterEach(() => vi.restoreAllMocks())

it('makes ten words from the list the CLI makes them from, each word by its own 11 bits', () => {
  expect(goList).toHaveLength(2048)
  let next = 0
  vi.spyOn(crypto, 'getRandomValues').mockImplementation(<T extends ArrayBufferView | null>(array: T): T => {
    const out = array as unknown as Uint16Array
    for (let i = 0; i < out.length; i++) out[i] = (next++ % 2048) + 2048 * (i % 2)
    return array
  })
  const words: string[] = []
  while (words.length < 2048) words.push(...makePassphrase().split('-'))
  expect(words.slice(0, 2048)).toEqual(goList)
})

it('makes a new passphrase each time', () => {
  const made = makePassphrase()
  expect(made.split('-')).toHaveLength(10)
  expect(makePassphrase()).not.toBe(made)
})
