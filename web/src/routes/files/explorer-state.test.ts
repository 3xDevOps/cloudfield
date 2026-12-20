import { touchedPaths } from '@/routes/files/explorer-state'
import { useStore } from '@/store'

it('marks the files of the last diff that loaded while the diff is not current', () => {
  const file = { path: 'main.go', additions: 1, deletions: 0 }
  useStore.getState().noteDiffSnapshot('run_1', { time: '2026-08-14T10:00:00Z', files: [file], tree: 'tree1' })
  useStore.getState().noteDiffSnapshot('run_1', {
    time: '2026-08-14T10:02:00Z', files: [], notCurrent: { since: '2026-08-14T10:02:00Z', error: 'git diff: exit status 128' },
  })

  expect([...touchedPaths('run_1')]).toEqual(['main.go'])
})
