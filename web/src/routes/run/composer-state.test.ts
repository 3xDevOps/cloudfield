import { beginDraftRequest, composerBlock, composerDraft, enhancedBlock, pillFor, restoreDraft, saveComposerDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { run } from '@/test/fixtures'

describe('composer drafts', () => {
  beforeEach(() => {
    useStore.getState().setIdentityKey('alice')
    useStore.getState().setRuns([run(), run({ id: 'run_2' })])
    saveComposerDraft('run_1', { body: 'first' })
    saveComposerDraft('run_2', { body: 'second', idempotency: { identity: '["second",[]]', key: 'key' } })
  })

  it('holds one draft per run until it is emptied', () => {
    saveComposerDraft('run_2', { body: '' })
    expect(composerDraft('run_1').body).toBe('first')
    expect(composerDraft('run_2')).toEqual({ body: '', images: [] })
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
    expect(composerDraft('run_1')).toEqual({ body: '', images: [] })
  })

  it('saves without a root-store write, which would rewrite aether.ui', () => {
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
      expect(composerBlock({ ...parked, status: 'abandoned', reason: 'retained container expired' }, true, true))
        .toBe('This session has finished. Resume starts a new sandbox on its branch; running processes and installed packages do not come back.')
    }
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
})

describe('composerBlock for a finished run', () => {
  const finished = (reason: string) => toRecord(run({ status: 'merged', reason }))

  it.each([
    ['retained container reclaimed for disk space', 'This session has finished. Its sandbox was removed early to free disk space.'],
    ['retained container expired', 'This session has finished. Its sandbox was removed when it expired.'],
    ['closed', 'This session has finished.'],
  ])('says why a released container is gone: %s', (reason, text) => {
    expect(composerBlock(finished(reason), true, false)).toBe(text)
  })

  it('says what Resume brings back, kept sandbox or new', () => {
    const gone = 'This session has finished. Resume starts a new sandbox on its branch; running processes and installed packages do not come back.'
    const kept = 'This session has finished. Resume reopens it in its kept sandbox.'
    expect(composerBlock(toRecord(run({ status: 'merged', sandbox: { state: 'none' } })), true, true)).toBe(gone)
    expect(composerBlock(toRecord(run({ status: 'merged', sandbox: { state: 'asleep' } })), true, true)).toBe(kept)
    expect(composerBlock(finished('closed; retained container'), true, true)).toBe(kept)
  })

  it('says why a viewer cannot resume it', () => {
    expect(composerBlock(toRecord(run({ status: 'merged', protected: true })), false, false)).toBe('This session has finished. Only its owner or an admin can resume it.')
    expect(composerBlock(finished('closed'), false, false)).toBe('This session has finished. You can view it but not resume it.')
    expect(composerBlock(toRecord(run({ status: 'completed', mode: 'headless' })), true, false))
      .toBe('This session has finished. A Background session cannot resume; launch a new session on its branch.')
  })
})
