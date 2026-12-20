import { act, renderHook } from '@testing-library/react'
import { useTouched } from '@/routes/files/explorer-state'
import { useStore } from '@/store'

it('marks the files of the last diff that loaded while the diff is not current, with their counts', () => {
  const file = { path: 'main.go', additions: 1, deletions: 0 }
  useStore.getState().noteDiffSnapshot('run_1', { time: '2026-08-14T10:00:00Z', files: [file], tree: 'tree1' })
  const { result } = renderHook(() => useTouched('run_1'))
  act(() => useStore.getState().noteDiffSnapshot('run_1', {
    time: '2026-08-14T10:02:00Z', files: [], notCurrent: { since: '2026-08-14T10:02:00Z', error: 'git diff: exit status 128' },
  }))

  expect([...result.current]).toEqual([['main.go', { additions: 1, deletions: 0 }]])
})

it('marks the files of the diff stored before the page loaded until a snapshot arrives', () => {
  const file = { path: 'lib/a.go', additions: 2, deletions: 1 }
  useStore.getState().setDiff('run_2', { persisted: { time: '2026-08-14T10:00:00Z', files: [file], tree: 'tree1' } })
  const { result } = renderHook(() => useTouched('run_2'))

  expect([...result.current]).toEqual([['lib/a.go', { additions: 2, deletions: 1 }]])
})
