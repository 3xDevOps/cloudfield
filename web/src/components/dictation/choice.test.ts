import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { destination, unsavedChoice, selectChoice, selectedChoice, choiceKey, disclosure, guides, hostedTerms, providerFor, readChoice, saveChoice, watchChoice } from './choice'

const hosted = { provider: 'deepgram', terms: hostedTerms } as const
const local = { provider: 'local' } as const

describe('dictation choices', () => {
  it('matches the advertised version and every packet in the protocol fixture', () => {
    const file = path.join(path.dirname(fileURLToPath(import.meta.url)), '../../../../internal/protocol/testdata/dictation-v2.json')
    const { gateway_capabilities, server_info, clip, stream } = JSON.parse(readFileSync(file, 'utf8'))
    expect(gateway_capabilities).toMatchObject({ gateway: 'local', dictation_binding: true })
    expect(gateway_capabilities.methods).toEqual(expect.arrayContaining(['dictation.stream', 'dictation.transcribe']))
    expect(server_info.features).toContain('dictation.deepgram.versioned')
    expect(server_info.dictation_terms_version).toBe(hostedTerms)
    const { dictation_server_id: server, member: { id: member } } = server_info
    expect(destination('dashboard', server, member)).not.toBeNull()
    for (const packet of [clip, ...stream]) {
      expect(packet).toMatchObject({
        provider: hosted.provider, terms_version: hostedTerms,
        expected_server_id: server, expected_member_id: member,
      })
    }
  })

  it('pins the disclosure to its version', () => {
    expect({ hostedTerms, disclosure, guides }).toEqual({
      hostedTerms: 2,
      disclosure: [
        'Hosted dictation sends your microphone audio outside your Cloudfield server.',
        'Your server sends the audio and a recording ID to the operator’s relay. The relay checks your numeric GitHub account ID and current membership, and counts your usage.',
        'The relay passes the audio and a fixed public glossary to Deepgram in the US. Cloudfield adds no workspace, repository or session names. Anything you say is in the audio.',
        'Usage is shared across your teams and devices. Hosted dictation stops at your account limit.',
        'Canceling a recording discards the text. It can’t recall audio already sent.',
        'Before recording, check with the server operator about retention, backups and how to request deletion of relay data.',
      ],
      guides: [['How dictation handles data', 'dictation'], ['Dictation retention and deletion', 'dictation-retention-and-deletion']],
    })
  })

  it('uses only a compatible choice and defaults to local', () => {
    const choices = [null, local, hosted, { ...hosted, terms: hostedTerms + 1 }]
    const select = (server: boolean, remote: boolean) => choices.map((choice) => providerFor(choice, server, remote))
    expect(select(true, true)).toEqual(['local', 'local', 'deepgram', null])
    expect(select(true, false)).toEqual(['local', 'local', null, null])
    expect(select(false, true)).toEqual([null, null, 'deepgram', null])
    expect(select(false, false)).toEqual([null, null, null, null])
  })

  it.each([0, 1, 3])('requires a new hosted choice for version %i', (terms) => {
    const earlier = { ...hosted, terms }
    localStorage.setItem(choiceKey('earlier'), JSON.stringify(earlier))
    const saved = readChoice('earlier')
    expect(saved).toEqual(earlier)
    expect(providerFor(saved, true, true)).toBeNull()
    expect(providerFor(saved, false, true)).toBeNull()
  })

  it('keeps separate selections with a shared dashboard address', () => {
    const identity = 'dashboard'
    const first = destination(identity, 'one', 'alice')
    const second = destination(identity, 'two', 'alice')
    const other = destination(identity, 'one', 'bob')
    saveChoice(identity, hosted)
    expect(providerFor(selectedChoice(identity, first), true, true)).toBeNull()
    selectChoice(identity, first, hosted)
    selectChoice(identity, second, local)
    expect(selectedChoice(identity, first)).toEqual(hosted)
    expect(selectedChoice(identity, second)).toEqual(local)
    expect(providerFor(selectedChoice(identity, other), true, true)).toBeNull()
    selectChoice(identity, second, null)
    expect(selectedChoice(identity, second)).toBeNull()
    expect(selectedChoice(identity, first)).toEqual(hosted)
    expect(providerFor(selectedChoice(identity, null), true, false)).toBeNull()
  })

  it('remembers Local when a known destination goes away', async () => {
    const identity = 'temporary'
    const scope = destination(identity, 'one', 'alice')!
    const other = destination(identity, 'two', 'alice')!
    selectChoice(identity, scope, hosted)
    selectChoice(identity, scope, local)
    vi.resetModules()
    const tab = await import('./choice')
    expect(tab.selectedChoice(identity, null)).toEqual(local)
    expect(providerFor(tab.selectedChoice(identity, other), true, true)).toBeNull()
    expect(tab.selectedChoice(identity, scope)).toEqual(local)
    tab.selectChoice(identity, other, hosted)
    expect(providerFor(selectedChoice(identity, null), true, true)).toBeNull()
    tab.selectChoice(identity, scope, local)
    selectChoice(identity, null, null)
    expect(tab.selectedChoice(identity, null)).toBeNull()
    expect(tab.selectedChoice(identity, other)).toBeNull()
  })

  it('keeps the original selection across logout and identity changes', () => {
    const scope = destination('first', 'one', 'alice')
    selectChoice('first', scope, hosted)
    expect(selectedChoice(null, scope)).toBeNull()
    expect(selectedChoice('second', scope)).toBeNull()
    selectChoice('second', scope, local)
    expect(selectedChoice('first', scope)).toEqual(hosted)
  })

  it('keeps local when an unbound hosted result arrives', () => {
    selectChoice('offline', null, local)
    selectChoice('offline', null, hosted)
    expect(selectedChoice('offline', null)).toEqual(local)
    expect(readChoice('offline')).toEqual(local)
  })

  it.each([local, null])('retains %j through a destination refresh', (choice) => {
    const identity = 'refresh'
    const scope = destination(identity, 'one', 'alice')
    selectChoice(identity, scope, hosted)
    expect(providerFor(selectedChoice(identity, null), true, false)).toBeNull()
    selectChoice(identity, scope, choice)
    expect(selectedChoice(identity, destination(identity, 'one', 'alice'))).toEqual(choice)
  })

  it('refreshes only the matching destination after another tab saves', () => {
    const scope = destination('tabs', 'one', 'alice')!
    const refresh = vi.fn()
    const stop = watchChoice('tabs', scope, refresh)
    try {
      const other = destination('tabs', 'two', 'alice')!
      window.dispatchEvent(new StorageEvent('storage', { key: choiceKey(other) }))
      expect(refresh).not.toHaveBeenCalled()
      localStorage.setItem(choiceKey(scope), JSON.stringify(local))
      window.dispatchEvent(new StorageEvent('storage', { key: choiceKey(scope) }))
      expect(refresh).toHaveBeenCalledWith(true)
      expect(selectedChoice('tabs', scope)).toEqual(local)
    } finally {
      stop()
    }
  })

  it('switches to local when storage is full', () => {
    saveChoice('switch', hosted)
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('Storage full') })
    try {
      saveChoice('switch', local)
      expect(readChoice('switch')).toEqual(local)
      expect(localStorage.getItem(choiceKey('switch'))).toBeNull()
    } finally {
      put.mockRestore()
    }
  })

  it('isolates writes and resets by server and member', () => {
    saveChoice('alice@one', hosted)
    saveChoice('alice@two', local)
    saveChoice('bob@one', hosted)
    saveChoice('alice@one', null)
    expect(readChoice('alice@one')).toBeNull()
    expect(readChoice('alice@two')).toEqual(local)
    expect(readChoice('bob@one')).toEqual(hosted)
    expect(readChoice(null)).toBeNull()
  })

  it.each([undefined, '2', 1.5])('asks again for hosted terms %j even with local available', (terms) => {
    localStorage.setItem(choiceKey('member'), JSON.stringify({ provider: 'deepgram', terms }))
    expect(providerFor(readChoice('member'), true, true)).toBeNull()
  })

  it('ignores unrelated records', () => {
    for (const value of ['{', '"deepgram"', '{}', '{"provider":"unknown","terms":1}']) {
      localStorage.setItem(choiceKey('member'), value)
      expect(readChoice('member')).toBeNull()
    }
  })

  it('keeps an explicit choice and reset on this page when storage is blocked', () => {
    const deny = () => { throw new Error('Storage unavailable') }
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(deny)
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(deny)
    const remove = vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(deny)
    try {
      expect(readChoice('blocked')).toBeNull()
      saveChoice('blocked', hosted)
      expect(providerFor(readChoice('blocked'), true, true)).toBeNull()
      saveChoice('blocked', null)
      expect(readChoice('blocked')).toBeNull()
    } finally {
      get.mockRestore()
      put.mockRestore()
      remove.mockRestore()
    }
  })

  it.each([local, null])('keeps %j across tabs and returning destinations', async (choice) => {
    const identity = choice ? 'local-return' : 'reset-return'
    const first = destination(identity, 'one', 'alice')!
    const second = destination(identity, 'two', 'alice')!
    const other = destination('elsewhere', 'one', 'alice')!
    localStorage.setItem(choiceKey(first), JSON.stringify(hosted))
    expect(selectedChoice(identity, first)).toEqual(hosted)
    selectChoice(identity, second, hosted)
    selectChoice('elsewhere', other, hosted)
    const stale = localStorage.getItem(choiceKey(second))!
    vi.resetModules()
    const tab = await import('./choice')
    tab.selectChoice(identity, null, choice)
    expect(selectedChoice(identity, first)).toEqual(choice)
    expect(selectedChoice(identity, second)).toEqual(choice)
    expect(selectedChoice('elsewhere', other)).toEqual(hosted)
    selectChoice(identity, first, hosted)
    expect(tab.selectedChoice(identity, first)).toEqual(hosted)
    expect(providerFor(tab.selectedChoice(identity, null), true, true)).toBeNull()
    localStorage.setItem(choiceKey(second), stale)
    vi.resetModules()
    const reopened = await import('./choice')
    expect(reopened.selectedChoice(identity, second)).toEqual(choice)
    expect(reopened.selectedChoice(identity, first)).toEqual(hosted)
    tab.selectChoice(identity, null, choice)
    expect(reopened.selectedChoice(identity, first)).toEqual(choice)
  })

  it('limits preference notifications to the current destination and identity', () => {
    const scope = destination('events', 'one', 'alice')!
    const refresh = vi.fn()
    const stop = watchChoice('events', scope, refresh)
    const put = vi.spyOn(Storage.prototype, 'setItem')
    try {
      selectChoice('events', destination('events', 'two', 'alice'), hosted)
      selectChoice('different', null, local)
      expect(refresh).not.toHaveBeenCalled()
      put.mockClear()
      selectChoice('events', null, local)
      expect(refresh).toHaveBeenCalledWith(false)
      const [key] = put.mock.calls[0]
      window.dispatchEvent(new StorageEvent('storage', { key }))
      expect(refresh).toHaveBeenCalledWith(true)
    } finally {
      put.mockRestore()
      stop()
    }
  })

  it('uses the Local default only when offered alone', () => {
    const identity = 'defaults'
    const scope = destination(identity, 'one', 'alice')!
    const deny = () => { throw new Error() }
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(deny)
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(deny)
    try {
      expect(providerFor(selectedChoice(identity, scope, true), true, false)).toBe('local')
      expect(providerFor(selectedChoice(identity, scope), true, true)).toBeNull()
      expect(selectChoice(identity, scope, hosted)).toBe(false)
      selectChoice(identity, scope, local)
      expect(selectedChoice(identity, scope)).toEqual(local)
      selectChoice(identity, scope, null)
      expect(selectedChoice(identity, scope)).toBeNull()
    } finally {
      get.mockRestore()
      put.mockRestore()
    }
    selectChoice(identity, scope, hosted)
    expect(providerFor(selectedChoice(identity, scope, true), true, false)).toBeNull()
  })

  it.each([local, null])('renews %j before a destination confirmation', (choice) => {
    const identity = 'renew-' + !!choice
    const scope = destination(identity, 'one', 'alice')!
    const other = destination(identity, 'two', 'alice')!
    selectChoice(identity, null, choice)
    selectChoice(identity, other, hosted)
    const previous = localStorage.getItem(choiceKey(other))!
    const deny = () => { throw new Error() }
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(deny)
    const remove = vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(deny)
    try {
      selectChoice(identity, null, choice)
      expect(selectChoice(identity, scope, hosted)).toBe(false)
      expect(selectedChoice(identity, other)).toEqual(choice)
    } finally {
      put.mockRestore()
      remove.mockRestore()
    }
    expect(selectChoice(identity, scope, hosted)).toBe(true)
    expect(selectedChoice(identity, scope)).toEqual(hosted)
    expect(localStorage.getItem(choiceKey(other))).toBe(previous)
    expect(selectedChoice(identity, other)).toEqual(choice)
  })

  it('checks the saved destination before accepting confirmation', () => {
    const identity = 'readback'
    const scope = destination(identity, 'one', 'alice')!
    const read = Storage.prototype.getItem
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation((key) => {
      const value = read.call(localStorage, key)
      if (key === choiceKey(scope) && value) throw new Error()
      return value
    })
    try {
      expect(selectChoice(identity, scope, hosted)).toBe(false)
    } finally {
      get.mockRestore()
    }
    expect(unsavedChoice(identity, scope)).toBeNull()
    expect(providerFor(selectedChoice(identity, scope), true, true)).toBeNull()
    expect(selectChoice(identity, scope, hosted)).toBe(true)
  })

  it('preserves a later withdrawal on another tab', async () => {
    const identity = 'later'
    const scope = destination(identity, 'one', 'alice')!
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error() })
    try {
      selectChoice(identity, null, local)
    } finally {
      put.mockRestore()
    }
    vi.resetModules()
    const tab = await import('./choice')
    tab.selectChoice(identity, null, null)
    expect(selectChoice(identity, scope, hosted)).toBe(false)
    expect(tab.selectedChoice(identity, scope)).toBeNull()
  })

  it.each(['scope', 'withdrawal'])('observes a concurrent %s selection', (change) => {
    const identity = 'tabs-' + change
    const scope = destination(identity, 'one', 'alice')!
    const set = Storage.prototype.setItem
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation((key, value) => {
      set.call(localStorage, key, value)
      if (key !== choiceKey(scope)) return
      if (change === 'scope') set.call(localStorage, key, JSON.stringify(local))
      else selectChoice(identity, null, local)
    })
    try {
      expect(selectChoice(identity, scope, hosted)).toBe(false)
      expect(selectedChoice(identity, scope)).toEqual(local)
    } finally {
      put.mockRestore()
    }
  })

  it.each([true, false])('retains a page withdrawal with removal available %j', (available) => {
    const identity = 'page-' + available
    const scope = destination(identity, 'one', 'alice')!
    const other = destination(identity + '-other', 'one', 'alice')!
    selectChoice(identity, scope, hosted)
    selectChoice(identity + '-other', other, hosted)
    const deny = () => { throw new Error('Unavailable') }
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(deny)
    const remove = vi.spyOn(Storage.prototype, 'removeItem')
    if (!available) remove.mockImplementation(deny)
    try {
      selectChoice(identity, null, local)
      expect(localStorage.getItem(choiceKey(scope)) === null).toBe(available)
      expect(selectedChoice(identity + '-other', other)).toEqual(hosted)
    } finally {
      put.mockRestore()
      remove.mockRestore()
    }
    expect(selectedChoice(identity, scope)).toEqual(local)
  })

  it.each([local, null])('replaces an unknown version with %j', async (choice) => {
    const identity = 'replace-' + !!choice
    const scope = destination(identity, 'one', 'alice')!
    selectChoice(identity, scope, hosted)
    localStorage.setItem('cloudfield.dictation-withdrawal.' + identity, 'unknown')
    expect(providerFor(selectedChoice(identity, scope), true, true)).toBeNull()
    expect(selectChoice(identity, scope, hosted)).toBe(false)
    selectChoice(identity, null, choice)
    vi.resetModules()
    const tab = await import('./choice')
    expect(tab.selectedChoice(identity, scope)).toEqual(choice)
    expect(tab.selectChoice(identity, scope, hosted)).toBe(true)
  })

  it.each(['read', 'write', 'opposite'])('confirms a stable destination after storage recovery (%s)', async (mode) => {
    const identity = 'stable-' + mode
    const scope = destination(identity, 'one', 'alice')!
    const sibling = destination(identity, 'two', 'alice')!
    if (mode === 'opposite') selectChoice(identity, null, null)
    selectChoice(identity, scope, hosted)
    selectChoice(identity, sibling, hosted)
    const deny = () => { throw new Error() }
    const get = vi.spyOn(Storage.prototype, 'getItem')
    if (mode !== 'write') get.mockImplementation(deny)
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(deny)
    const remove = vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(deny)
    try {
      selectChoice(identity, null, local)
    } finally {
      get.mockRestore()
      put.mockRestore()
      remove.mockRestore()
    }
    vi.resetModules()
    const tab = await import('./choice')
    if (mode === 'write') tab.selectChoice(identity, null, null)
    expect(selectChoice(identity, scope, hosted)).toBe(false)
    expect(selectedChoice(identity, scope)).toEqual(local)
    expect(selectedChoice(identity, sibling)).toEqual(local)
    if (mode === 'write') {
      expect(tab.selectedChoice(identity, scope)).toBeNull()
      tab.selectChoice(identity, null, local)
      expect(selectChoice(identity, scope, hosted)).toBe(false)
      tab.selectChoice(identity, null, null)
      expect(selectChoice(identity, scope, hosted)).toBe(false)
      expect(tab.selectedChoice(identity, sibling)).toBeNull()
      tab.selectChoice(identity, scope, local)
      expect(selectChoice(identity, scope, hosted)).toBe(false)
      expect(tab.selectedChoice(identity, scope)).toEqual(local)
    }
    expect(selectChoice(identity, scope, hosted)).toBe(true)
    vi.resetModules()
    const reopened = await import('./choice')
    expect(reopened.selectedChoice(identity, scope)).toEqual(hosted)
    expect(reopened.selectedChoice(identity, sibling)).toEqual(mode === 'read' ? local : null)
  })

  it('keeps the Local hint until the destination is saved', async () => {
    const identity = 'hint'
    const scope = destination(identity, 'one', 'alice')!
    selectChoice(identity, scope, local)
    const set = Storage.prototype.setItem
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation((key, value) => {
      if (key === choiceKey(scope)) throw new Error()
      set.call(localStorage, key, value)
    })
    try {
      expect(selectChoice(identity, scope, hosted)).toBe(false)
    } finally {
      put.mockRestore()
    }
    vi.resetModules()
    const tab = await import('./choice')
    expect(tab.selectedChoice(identity, null)).toEqual(local)
    expect(tab.selectedChoice(identity, scope)).toEqual(local)
    expect(selectChoice(identity, scope, hosted)).toBe(true)
    expect(providerFor(tab.selectedChoice(identity, null), true, true)).toBeNull()
  })
})

for (const choice of [local, null]) {
  const label = choice ? 'local' : 'reset'
  for (const known of [true, false]) {
    it.each(['write', 'blocked', 'unreadable', 'readback', 'ignored', 'concurrent', 'hint'])(
      `checks ${label} with a ${known ? 'known' : 'pending'} destination (%s)`, async (mode) => {
        const identity = [label, known, mode].join('-')
        const scope = destination(identity, 'one', 'alice')!
        const target = known ? scope : null
        const key = known ? choiceKey(scope) : 'cloudfield.dictation-withdrawal.' + identity
        const other = known ? JSON.stringify({ ...hosted, version: 'initial', source: 'other' }) : 'reset:' + 'a'.repeat(32)
        expect(selectChoice(identity, scope, hosted)).toBe(true)
        const { getItem, setItem, removeItem } = Storage.prototype
        const deny = () => { throw new Error() }
        let attempted = false
        const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(k => {
          if (mode === 'unreadable' || (mode === 'readback' && attempted && k === key)) return deny()
          return getItem.call(localStorage, k)
        })
        const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation((k, value) => {
          if (mode === 'hint' && k.startsWith('cloudfield.dictation-local.')) return deny()
          if (k === key) {
            attempted = true
            if (['write', 'blocked', 'unreadable'].includes(mode)) return deny()
            if (mode === 'ignored') return
            if (mode === 'concurrent') value = other
          }
          setItem.call(localStorage, k, value)
        })
        const remove = vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(k => {
          if (mode === 'blocked' || (mode === 'hint' && k.startsWith('cloudfield.dictation-local.'))) return deny()
          removeItem.call(localStorage, k)
        })
        try {
          expect(selectChoice(identity, target, choice)).toBe(mode === 'hint')
        } finally {
          get.mockRestore()
          put.mockRestore()
          remove.mockRestore()
        }
        expect(selectedChoice(identity, target)).toEqual(choice)
        expect(unsavedChoice(identity, scope)).toBe(mode === 'hint' ? null : label)
        vi.resetModules()
        const tab = await import('./choice')
        const reopened = tab.selectedChoice(identity, scope)
        if (mode === 'concurrent') {
          expect(localStorage.getItem(key)).toBe(other)
          expect(reopened).toEqual(known ? hosted : null)
        } else if (mode === 'blocked') expect(reopened).toEqual(hosted)
        else if (mode === 'hint') expect(reopened).toEqual(choice)
        else expect(reopened).not.toEqual(hosted)
        if (!known && mode === 'write') {
          expect(selectChoice(identity, scope, choice)).toBe(true)
          expect(unsavedChoice(identity, scope)).toBeNull()
          expect(unsavedChoice(identity, destination(identity, 'two', 'alice'))).toBe(label)
        }
        expect(selectChoice(identity, target, choice)).toBe(true)
        expect(unsavedChoice(identity, scope)).toBeNull()
      })
  }

  it(`updates a temporary ${label} choice when another tab saves for the same server`, () => {
    const identity = 'tab-save-' + label
    const scope = destination(identity, 'one', 'alice')!
    const other = destination(identity, 'two', 'alice')!
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error() })
    try {
      expect(selectChoice(identity, scope, choice)).toBe(false)
    } finally {
      put.mockRestore()
    }
    const refresh = vi.fn()
    const stop = watchChoice(identity, scope, refresh)
    try {
      window.dispatchEvent(new StorageEvent('storage', { key: choiceKey(other) }))
      expect(unsavedChoice(identity, scope)).toBe(label)
      expect(selectedChoice(identity, scope)).toEqual(choice)
      expect(refresh).not.toHaveBeenCalled()
      localStorage.setItem(choiceKey(scope), JSON.stringify({ ...hosted, version: 'initial' }))
      window.dispatchEvent(new StorageEvent('storage', { key: choiceKey(scope) }))
      expect(refresh).toHaveBeenCalledWith(true)
      expect(unsavedChoice(identity, scope)).toBeNull()
      expect(selectedChoice(identity, scope)).toEqual(hosted)
    } finally {
      stop()
    }
  })

  it(`tracks ${label} through a server refresh`, () => {
    const identity = 'refresh-' + label
    const scope = destination(identity, 'one', 'alice')!
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error() })
    try {
      expect(selectChoice(identity, scope, choice)).toBe(false)
    } finally {
      put.mockRestore()
    }
    expect(unsavedChoice(identity, scope)).toBe(label)
    expect(unsavedChoice(identity, null)).toBe('unidentified')
    expect(unsavedChoice(identity + '-other', null)).toBeNull()
    expect(unsavedChoice(identity, scope)).toBe(label)
    const next = choice ? null : local
    expect(selectChoice(identity, null, next)).toBe(true)
    expect(unsavedChoice(identity, scope)).toBeNull()
    expect(selectedChoice(identity, scope)).toEqual(next)
  })

  it(`saves ${label} after identifying the server`, async () => {
    const identity = 'retry-' + label
    const scope = destination(identity, 'one', 'alice')!
    const sibling = destination(identity, 'two', 'alice')!
    expect(selectChoice(identity, sibling, hosted)).toBe(true)
    const earlier = choice ? null : local
    const deny = () => { throw new Error() }
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(deny)
    const remove = vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(deny)
    try {
      expect(selectChoice(identity, null, earlier)).toBe(false)
    } finally {
      put.mockRestore()
      remove.mockRestore()
    }
    expect(selectChoice(identity, scope, choice)).toBe(true)
    expect(unsavedChoice(identity, scope)).toBeNull()
    expect(selectedChoice(identity, scope)).toEqual(choice)
    expect(unsavedChoice(identity, sibling)).toBe(earlier ? 'local' : 'reset')
    expect(selectedChoice(identity, sibling)).toEqual(earlier)
    vi.resetModules()
    const tab = await import('./choice')
    expect(tab.selectedChoice(identity, scope)).toEqual(choice)
    expect(tab.selectedChoice(identity, sibling)).toEqual(hosted)
  })

  it(`keeps scoped ${label} on the page for an unknown version`, async () => {
    const identity = 'unknown-' + label
    const scope = destination(identity, 'one', 'alice')!
    const sibling = destination(identity, 'two', 'alice')!
    const key = 'cloudfield.dictation-withdrawal.' + identity
    selectChoice(identity, sibling, hosted)
    const before = localStorage.getItem(choiceKey(sibling))
    localStorage.setItem(key, 'unknown')
    expect(selectChoice(identity, scope, choice)).toBe(false)
    expect(unsavedChoice(identity, scope)).toBe(label)
    expect(selectedChoice(identity, scope)).toEqual(choice)
    expect(localStorage.getItem(key)).toBe('unknown')
    expect(localStorage.getItem(choiceKey(sibling))).toBe(before)
    vi.resetModules()
    const tab = await import('./choice')
    expect(tab.selectedChoice(identity, scope)).toEqual({ ...hosted, terms: null })
  })
}
