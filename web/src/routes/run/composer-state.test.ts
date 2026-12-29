import { beginDraftRequest, composerBlock, composerDraft, draftSendKey, endedHint, enhancedBlock, pillFor, restoreDraft, saveComposerDraft, sentDraft, watchComposerText } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { run, serverInfo } from '@/test/fixtures'

describe('composer drafts', () => {
  beforeEach(() => {
    useStore.getState().setIdentityKey('alice')
    useStore.getState().setRuns([run(), run({ id: 'run_2' })])
    saveComposerDraft('run_1', { body: 'first' })
    saveComposerDraft('run_2', { body: 'second', idempotency: { identity: '["second",[]]', key: 'key' } })
  })

  it('tracks edits to the text and its mentions independently of upload state', () => {
    const mention = { member_id: 'a', start: 0, length: 3 }
    saveComposerDraft('run_1', { mentions: [mention] })
    const changed = vi.fn()
    const stop = watchComposerText('run_1', changed)
    try {
      saveComposerDraft('run_2', { body: 'other' })
      saveComposerDraft('run_1', { uploadError: 'failed', mentions: [{ ...mention }] })
      expect(changed).not.toHaveBeenCalled()
      for (const patch of [{ member_id: 'b' }, { start: 1 }, { length: 2 }]) {
        saveComposerDraft('run_1', { mentions: [{ ...mention, ...patch }] })
        saveComposerDraft('run_1', { mentions: [mention] })
      }
      expect(changed).toHaveBeenCalledTimes(6)
      saveComposerDraft('run_1', { mentions: [] })
      saveComposerDraft('run_1', { body: 'again' })
      expect(changed).toHaveBeenCalledTimes(8)
    } finally {
      stop()
      saveComposerDraft('run_1', { body: '', uploadError: undefined })
    }
    expect(changed).toHaveBeenCalledTimes(8)
  })

  it('holds one draft per run until it is emptied', () => {
    saveComposerDraft('run_2', { body: '' })
    expect(composerDraft('run_1').body).toBe('first')
    expect(composerDraft('run_2')).toEqual({ body: '', mentions: [], images: [] })
  })

  it('moves the mentions with whatever writes the text, and drops them once sent', () => {
    saveComposerDraft('run_1', { body: '@Bob look', mentions: [{ member_id: 'mem_bob', start: 0, length: 4 }] })
    saveComposerDraft('run_1', { body: 'Please, @Bob look' })
    expect(composerDraft('run_1').mentions).toEqual([{ member_id: 'mem_bob', start: 8, length: 4 }])
    saveComposerDraft('run_1', { error: 'refused' })
    expect(composerDraft('run_1').mentions).toHaveLength(1)
    saveComposerDraft('run_1', sentDraft)
    expect(composerDraft('run_1').mentions).toEqual([])
  })

  it('sends the same words with other people under another key', () => {
    const draft = { ...composerDraft('run_1'), idempotency: draftSendKey(composerDraft('run_1'), 'Bob look', [], [{ member_id: 'mem_bob', start: 0, length: 3 }]) }
    expect(draftSendKey(draft, 'Bob look', [], [{ member_id: 'mem_bob', start: 0, length: 3 }])).toEqual(draft.idempotency)
    expect(draftSendKey(draft, 'Bob look', [], [{ member_id: 'mem_bob2', start: 0, length: 3 }]).key).not.toBe(draft.idempotency.key)
  })

  it('lets a request settle only the draft it marked', () => {
    const stale = beginDraftRequest('run_1', 'busy')
    useStore.getState().setIdentityKey('bob')
    saveComposerDraft('run_1', { body: 'typed by the next member' })
    const current = beginDraftRequest('run_1', 'busy')
    stale.settle({ body: '', error: 'acphost: agent connection closed' })
    expect(composerDraft('run_1')).toMatchObject({ body: 'typed by the next member', busy: expect.any(Number) })
    expect(composerDraft('run_1').error).toBeUndefined()
    current.settle({ body: '' })
    expect(composerDraft('run_1')).toEqual({ body: '', mentions: [], images: [] })
  })

  it('saves without a root-store write, which would rewrite cloudfield.ui', () => {
    const stored = vi.spyOn(Storage.prototype, 'setItem')
    saveComposerDraft('run_1', { body: 'first line' })
    expect(stored).not.toHaveBeenCalled()
    stored.mockRestore()
  })

  it('drops the draft of a run that no longer exists', () => {
    useStore.getState().removeRun('run_1')
    expect(composerDraft('run_1').body).toBe('')
    expect(composerDraft('run_2').body).toBe('second')
    useStore.getState().setRuns([])
    expect(composerDraft('run_2').body).toBe('')
  })

  it('drops every draft when another member or server is authenticated', () => {
    useStore.getState().setIdentityKey('bob')
    expect(composerDraft('run_1').body).toBe('')
    expect(composerDraft('run_2').body).toBe('')
  })
})

describe('the composer pill', () => {
  const base = { paused: false, noSandbox: false, startFailed: false, turnRunning: false, backgroundWait: false, steering: true, queueHeld: false, empty: false }
  it.each([
    [{}, 'send'],
    [{ turnRunning: true }, 'steer'],
    [{ turnRunning: true, queueHeld: true }, 'queue'],
    [{ turnRunning: true, steering: false }, 'queue'],
    [{ turnRunning: true, empty: true }, 'interrupt'],
    [{ paused: true, turnRunning: true }, 'resume'],
    [{ backgroundWait: true, empty: true }, 'stop-waiting'],
    [{ backgroundWait: true }, 'send'],
    [{ backgroundWait: true, empty: true, paused: true }, 'resume'],
    [{ backgroundWait: true, turnRunning: true }, 'steer'],
    [{ backgroundWait: true, turnRunning: true, queueHeld: true }, 'queue'],
    [{ backgroundWait: true, turnRunning: true, empty: true }, 'interrupt'],
    [{ noSandbox: true }, 'resume-send'],
    [{ noSandbox: true, paused: true }, 'resume-send'],
    [{ noSandbox: true, empty: true }, 'resume'],
    [{ noSandbox: true, turnRunning: true }, 'resume-send'],
    [{ noSandbox: true, startFailed: true }, 'resume-send'],
    [{ noSandbox: true, startFailed: true, empty: true }, 'send'],
  ] as const)('%j reads %s', (over, pill) => {
    expect(pillFor({ ...base, ...over })).toBe(pill)
  })
})

describe('the Enhanced composer gate', () => {
  const open = {
    run: toRecord(run({ mode: 'acp', acp: true })),
    maySteer: true,
    canResume: true,
    refused: undefined,
    pending: 0,
    hasLease: true,
  }

  it.each(['success', 'failure'] as const)('accepts follow-ups after reported %s without Resume', (outcome) => {
    for (const mode of ['tui', 'acp'] as const) {
      const parked = toRecord(run({
        mode, acp: mode === 'acp', status: 'needs-attention',
        reason: `agent reported ${outcome}`, outcome_unseen: true,
      }))
      expect(composerBlock(parked, true, false)).toBeNull()
      expect(enhancedBlock({ ...open, run: parked, canResume: false })).toBeNull()
      expect(composerBlock({ ...parked, outcome_unseen: false }, true, false)).toBeNull()
      expect(composerBlock({ ...parked, status: 'abandoned', reason: 'retained container expired' }, true, true)).toBeNull()
    }
  })

  it('keeps the box of an ended Background session that resumes as a Standard one, and refuses input to an open one', () => {
    const background = toRecord(run({ mode: 'headless', acp: true, status: 'completed', sandbox: { state: 'none' } }))
    expect(enhancedBlock({ ...open, run: background })).toBeNull()
    expect(enhancedBlock({ ...open, run: { ...background, status: 'running' } })?.reason).toBe('Background sessions take no input.')
  })

  it('keeps Interrupt for the lease holder while a request waits', () => {
    expect(enhancedBlock({ ...open, pending: 1 })?.interrupt).toBe(true)
  })
})

describe('a message taken back', () => {
  beforeEach(() => useStore.getState().setRuns([run()]))

  it('goes back into the box ahead of the draft, with its files at the paths they were uploaded to', () => {
    saveComposerDraft('run_1', { body: 'and the docs', idempotency: { identity: '["and the docs",[]]', key: 'key' } })
    restoreDraft('run_1', { body: 'rebase first', attachments: ['/tmp/uploads/log.txt'] })
    const draft = composerDraft('run_1')
    expect(draft.body).toBe('rebase first\n\nand the docs')
    expect(draft.images.map((image) => [image.file.name, image.path])).toEqual([['log.txt', '/tmp/uploads/log.txt']])
    expect(draft.idempotency).toBeUndefined()
  })

  it.each([['while its send waits', 1], ['once that send was cancelled', undefined]])('keeps one copy of a message taken back %s, and frees the box', (_, busy) => {
    const held = { ...sentDraft, body: 'ask @Bob', mentions: [{ member_id: 'mem_bob', start: 4, length: 4 }], idempotency: { identity: 'x', key: 'k1' }, busy }
    const taken = { body: 'ask Bob', mentions: [{ member_id: 'mem_bob', start: 4, length: 3 }] }
    saveComposerDraft('run_1', held)
    restoreDraft('run_1', { ...taken, idempotency_key: 'k1' })
    expect(composerDraft('run_1')).toMatchObject({ body: 'ask @Bob', mentions: held.mentions })
    expect(composerDraft('run_1').busy).toBeUndefined()
    expect(composerDraft('run_1').idempotency).toBeUndefined()
    // Another message, or this one with the box changed since, comes back ahead of the text.
    saveComposerDraft('run_1', held)
    restoreDraft('run_1', { ...taken, idempotency_key: 'k0' })
    expect(composerDraft('run_1').body).toBe('ask @Bob\n\nask @Bob')
    saveComposerDraft('run_1', { ...sentDraft, busy: undefined })
    saveComposerDraft('run_1', { body: 'something else', idempotency: held.idempotency })
    restoreDraft('run_1', { ...taken, idempotency_key: 'k1' })
    expect(composerDraft('run_1').body).toBe('ask @Bob\n\nsomething else')
    saveComposerDraft('run_1', sentDraft)
  })

  it('brings back whom it mentions, ahead of the people in the draft', () => {
    saveComposerDraft('run_1', { body: '@Vera too', mentions: [{ member_id: 'mem_vera', start: 0, length: 5 }], images: [] })
    restoreDraft('run_1', { body: 'ask Bob', mentions: [{ member_id: 'mem_bob', start: 4, length: 3 }] })
    expect(composerDraft('run_1')).toMatchObject({
      body: 'ask @Bob\n\n@Vera too',
      mentions: [{ member_id: 'mem_bob', start: 4, length: 4 }, { member_id: 'mem_vera', start: 10, length: 5 }],
    })
  })
})

describe('composerBlock for a finished run', () => {
  const finished = (reason: string) => toRecord(run({ status: 'merged', reason }))

  it.each(['completed', 'merged', 'abandoned', 'failed', 'interrupted'] as const)('keeps a %s session’s box for a viewer who may resume it, and closes it to one who may not', (status) => {
    const ended = toRecord(run({ status, sandbox: { state: 'none' } }))
    expect(composerBlock(ended, true, true)).toBeNull()
    expect(composerBlock(ended, true, false)).toBe('This session has finished.')
    expect(composerBlock(ended, false, false)).toBe('This session has finished. You can view it but not resume it.')
  })

  it('says under the box what Resume brings back', () => {
    const tail = '; running processes and installed packages do not come back.'
    expect(endedHint(finished('closed'))).toBe(`This session has finished. Resume starts a new sandbox on its branch${tail}`)
    expect(endedHint(toRecord(run({ status: 'completed', mode: 'headless' })))).toBe(`This session has finished. Resume starts a new sandbox on its branch and reopens it as a Standard session${tail}`)
    const kept = { branch: 'cloudfield/run_1', outcome: 'checkout-kept', head: '', size: 0, whole: true, bound: 0, note: '', kept: true } as const
    expect(endedHint(toRecord(run({ status: 'merged', publish_refusals: [kept] })))).toBe(`This session has finished. Resume starts a new sandbox with the checkout Cloudfield kept${tail}`)
    expect(endedHint(toRecord(run({ status: 'merged', container_retained_until: '2026-10-18T23:34:23Z' })))).toBe('This session has finished. Resume reopens it in its kept sandbox.')
  })

  it('takes no message while the session closes, open or already ended, unless its end waits and Resume takes it over', () => {
    const closing = 'The session is closing and takes no messages.'
    expect(composerBlock(toRecord(run({ status: 'needs-attention', sandbox: { state: 'ending', step: 'Saving work' } })), true, false)).toBe(closing)
    expect(composerBlock(toRecord(run({ status: 'merged', sandbox: { state: 'ending', step: 'Removing the sandbox' } })), true, false)).toBe(closing)
    expect(composerBlock(toRecord(run({ status: 'merged', sandbox: { state: 'ending', step: 'Waiting to save earlier work' } })), true, true)).toBeNull()
  })

  it('says why a viewer cannot resume it', () => {
    expect(composerBlock(toRecord(run({ status: 'merged', protected: true })), false, false)).toBe('This session has finished. Only its owner or an admin can resume it.')
    expect(composerBlock(finished('closed'), false, false)).toBe('This session has finished. You can view it but not resume it.')
    expect(composerBlock(toRecord(run({ status: 'completed', mode: 'headless' })), true, false))
      .toBe('This session has finished. A Background session cannot resume; launch a new session on its branch.')
    const info = useStore.getState().info
    useStore.setState({ info: { ...serverInfo, features: ['sandbox', 'resume-background'] } })
    expect(composerBlock(toRecord(run({ status: 'completed', mode: 'headless' })), false, false)).toBe('This session has finished. You can view it but not resume it.')
    useStore.setState({ info })
  })
})
