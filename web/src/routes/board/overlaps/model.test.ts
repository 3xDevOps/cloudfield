import { describe, expect, it } from 'vitest'
import type { FileDiffStat, OverlapPeer, Run } from '@/lib/types'
import { lastEnded, overlapGrid, sameBase, sharedLines, touchedLines, type GridInput } from '@/routes/board/overlaps/model'
import { toRecord, type RunRecord } from '@/store/runs'
import { alice, bob, otherWorkspace, run, workspace } from '@/test/fixtures'

const records = (...runs: Run[]) => Object.fromEntries(runs.map((r) => [r.id, toRecord(r)]))
const stat = (path: string, additions: number, deletions: number): FileDiffStat => ({ path, additions, deletions })
const peer = (id: string, files: string[], count?: number): OverlapPeer => ({ run_id: id, member_id: '', files, file_count: count })

const mine = run({ id: 'run_a', created_at: '2026-08-14T09:00:00Z' })
const theirs = run({ id: 'run_b', member_id: bob.id, created_at: '2026-08-14T08:00:00Z' })
const third = run({ id: 'run_c', created_at: '2026-08-14T09:30:00Z' })

function input(over: Partial<GridInput> = {}): GridInput {
  const changes: Record<string, FileDiffStat[]> = {
    run_a: [stat('src/api/router.ts', 9, 2), stat('src/a.ts', 1, 0)],
    run_b: [stat('src/api/router.ts', 3, 0), stat('src/b.ts', 4, 4)],
  }
  return {
    workspace: workspace.id,
    runs: records(mine, theirs),
    overlaps: { run_a: [peer('run_b', ['src/api/router.ts'])], run_b: [peer('run_a', ['src/api/router.ts'])] },
    changes: (id) => changes[id],
    pairFiles: {},
    ownerOf: (r: RunRecord) => r.member_id,
    viewer: alice.id,
    owner: '',
    ...over,
  }
}

describe('overlapGrid', () => {
  it('lists each shared file once with every session’s edit, the viewer’s sessions first', () => {
    const grid = overlapGrid(input())
    expect(grid.files).toEqual([{ path: 'src/api/router.ts', edits: { run_a: stat('src/api/router.ts', 9, 2), run_b: stat('src/api/router.ts', 3, 0) }, people: 2 }])
    expect(grid.sessions.map((r) => r.id)).toEqual(['run_a', 'run_b'])
    expect(grid.live).toBe(2)
    expect(grid.unread).toEqual([])
    expect(grid.short).toEqual([])
  })

  it('never shows a session the member cannot see, one that ended, or one in another workspace', () => {
    const ended = run({ id: 'run_d', status: 'completed' })
    const elsewhere = run({ id: 'run_e', workspace_id: otherWorkspace.id })
    const overlaps = {
      run_a: [peer('run_hidden', ['x.ts']), peer('run_d', ['y.ts']), peer('run_e', ['z.ts'])],
      run_hidden: [peer('run_a', ['x.ts'])],
    }
    const grid = overlapGrid(input({ runs: records(mine, ended, elsewhere), overlaps }))
    expect(grid.files).toEqual([])
    expect(grid.sessions).toEqual([])
    expect(grid.live).toBe(1)
  })

  it('finds every shared file from both sessions’ changes when the server names only the first few', () => {
    const changes: Record<string, FileDiffStat[]> = {
      run_a: [stat('a.ts', 1, 1), stat('b.ts', 2, 0), stat('c.ts', 0, 3), stat('d.ts', 1, 0)],
      run_b: [stat('a.ts', 1, 0), stat('b.ts', 1, 0), stat('c.ts', 1, 0), stat('d.ts', 5, 5)],
    }
    const overlaps = { run_a: [peer('run_b', ['a.ts', 'b.ts', 'c.ts'], 4)] }
    const grid = overlapGrid(input({ overlaps, changes: (id) => changes[id] }))
    expect(grid.files.map((file) => file.path)).toEqual(['a.ts', 'b.ts', 'c.ts', 'd.ts'])
    expect(grid.short).toEqual([])
  })

  it('asks for a pair’s files only while their changes account for fewer than the server counts', () => {
    const overlaps = { run_a: [peer('run_b', ['src/api/router.ts'], 3)] }
    expect(overlapGrid(input({ overlaps })).short).toEqual([['run_a', 'run_b']])
    const read = overlapGrid(input({ overlaps, pairFiles: { 'run_a run_b': ['src/api/router.ts', 'x.ts', 'y.ts'] } }))
    expect(read.short).toEqual([])
    expect(read.files.map((file) => [file.path, file.edits.run_b])).toEqual([
      ['src/api/router.ts', stat('src/api/router.ts', 3, 0)],
      ['x.ts', null],
      ['y.ts', null],
    ])
  })

  it('marks sessions whose changes are not read yet and draws their edits without a size', () => {
    const grid = overlapGrid(input({ changes: () => undefined }))
    expect(grid.unread).toEqual(['run_a', 'run_b'])
    expect(grid.files[0].edits).toEqual({ run_a: null, run_b: null })
  })

  it('sorts files by how many sessions and people change them', () => {
    const overlaps = {
      run_a: [peer('run_b', ['one.ts', 'all.ts']), peer('run_c', ['all.ts', 'mine.ts'])],
      run_b: [peer('run_c', ['all.ts'])],
    }
    const grid = overlapGrid(input({ runs: records(mine, theirs, third), overlaps, changes: () => [] }))
    expect(grid.files.map((file) => [file.path, Object.keys(file.edits).length, file.people])).toEqual([
      ['all.ts', 3, 2],
      ['one.ts', 2, 2],
      ['mine.ts', 2, 1],
    ])
    expect(grid.sessions.map((r) => r.id)).toEqual(['run_a', 'run_c', 'run_b'])
  })

  it('hides files only other people share while the owner filter shows one member', () => {
    const other = run({ id: 'run_f', member_id: bob.id })
    const overlaps = { run_a: [peer('run_b', ['shared.ts'])], run_b: [peer('run_f', ['theirs.ts'])] }
    const grid = overlapGrid(input({ runs: records(mine, theirs, other), overlaps, changes: () => [], owner: alice.id }))
    expect(grid.files.map((file) => file.path)).toEqual(['shared.ts'])
    expect(grid.hidden).toBe(1)
    expect(grid.sessions.map((r) => r.id)).toEqual(['run_a', 'run_b'])
  })

  it('narrows to one session’s pairs, that session first', () => {
    const overlaps = { run_a: [peer('run_b', ['ab.ts'])], run_b: [peer('run_c', ['bc.ts'])] }
    const grid = overlapGrid(input({ runs: records(mine, theirs, third), overlaps, changes: () => [], focus: 'run_b' }))
    expect(grid.files.map((file) => file.path)).toEqual(['ab.ts', 'bc.ts'])
    expect(grid.sessions[0].id).toBe('run_b')
  })
})

describe('line tags', () => {
  const patch = (hunks: string) => `diff --git a/f.ts b/f.ts\n--- a/f.ts\n+++ b/f.ts\n${hunks}`

  it('lines up only sessions on the same base commit, and says so when the bases differ', () => {
    expect(sameBase({ base_commit: 'abc' }, { base_commit: 'abc' })).toBe(true)
    expect(sameBase({ base_commit: 'abc' }, { base_commit: 'def' })).toBe(false)
    expect(sameBase({ base_branch: 'main' }, { base_branch: 'release' })).toBe(false)
    expect(sameBase({ base_branch: 'main' }, { base_branch: 'main' })).toBeUndefined()
  })

  it('counts removed lines and the line an insertion follows', () => {
    expect([...touchedLines(patch('@@ -10,3 +10,3 @@\n ctx\n-old\n+new\n ctx\n'))]).toEqual([11])
    expect([...touchedLines(patch('@@ -1,2 +1,3 @@\n a\n+b\n c\n'))]).toEqual([1])
  })

  it('names the base lines two patches both change', () => {
    const one = patch('@@ -13,3 +13,3 @@\n a\n-b\n+B\n c\n@@ -18,1 +18,1 @@\n-x\n+X\n')
    const two = patch('@@ -14,1 +14,2 @@\n-b\n+b1\n+b2\n@@ -18,1 +18,1 @@\n-x\n+Y\n')
    const apart = patch('@@ -40,1 +40,1 @@\n-z\n+Z\n')
    expect(sharedLines([one, two])).toEqual([14, 18])
    expect(sharedLines([one, apart])).toEqual([])
  })
})

describe('lastEnded', () => {
  const ev = (runID: string, minute: number, peers: string[]) => ({
    run_id: runID,
    time: `2026-08-14T10:${String(minute).padStart(2, '0')}:00Z`,
    payload: { with: peers.map((id) => ({ run_id: id, files: ['src/api/router.ts'] })) },
  })

  it('finds the newest pair that stopped sharing files', () => {
    const ended = lastEnded([ev('run_a', 1, ['run_b']), ev('run_a', 5, ['run_b', 'run_c']), ev('run_a', 9, ['run_c']), ev('run_a', 12, [])], () => true)
    expect(ended).toEqual({ time: '2026-08-14T10:12:00Z', runs: ['run_a', 'run_c'], files: ['src/api/router.ts'] })
  })

  it('skips pairs with a session the member cannot see', () => {
    expect(lastEnded([ev('run_a', 1, ['run_x']), ev('run_a', 2, [])], (id) => id !== 'run_x')).toBeUndefined()
  })
})
