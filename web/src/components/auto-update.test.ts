import { unsentWork } from '@/components/auto-update'
import { useWordDrafts } from '@/components/focus/decision'
import { handLaunchImages, takeLaunchImages } from '@/components/launch/launch-images'
import { patchReview } from '@/routes/diff/review'
import { saveComposerDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'

const image = { id: 1, file: new File([], 'a.png') }

test.each<[string, () => void, () => void]>([
  ['session text', () => saveComposerDraft('run_1', { body: 'hi' }), () => saveComposerDraft('run_1', { body: '' })],
  ['a session file', () => saveComposerDraft('run_1', { images: [image] }), () => saveComposerDraft('run_1', { images: [] })],
  ['a send in flight', () => saveComposerDraft('run_1', { busy: 1 }), () => saveComposerDraft('run_1', { busy: undefined })],
  ['an upload in flight', () => saveComposerDraft('run_1', { uploading: 1 }), () => saveComposerDraft('run_1', { uploading: undefined })],
  ['Assistant text', () => useStore.setState({ assistantDraft: 'hi' }), () => useStore.setState({ assistantDraft: '' })],
  ['an Assistant send', () => useStore.setState({ assistantSending: true }), () => useStore.setState({ assistantSending: false })],
  ['a decision reply', () => useWordDrafts.setState({ q: { text: 'hi', version: 1, pictures: '' } }), () => useWordDrafts.setState({}, true)],
  ['a file edit', () => useStore.setState({ drafts: { f: { content: 'b', baseContent: 'a' } } as never }), () => useStore.setState({ drafts: {} })],
  ['a pinned comment', () => patchReview('run_1', { comments: [{ id: 'c', path: 'a.go', scope: '', lines: [], body: 'why' }] }), () => patchReview('run_1', { comments: [] })],
  ['a session note', () => useStore.getState().setNoteDraft('run_1', 'hi'), () => useStore.getState().setNoteDraft('run_1', '')],
  ['a launch image', () => handLaunchImages('run_1', [image.file]), () => takeLaunchImages('run_1')],
  ['an open dialog', () => { document.body.innerHTML = '<div role="dialog" data-state="open"></div>' }, () => { document.body.innerHTML = '' }],
])('a restart waits for %s', (_, start, finish) => {
  expect(unsentWork()).toBe(false)
  start()
  expect(unsentWork()).toBe(true)
  finish()
  expect(unsentWork()).toBe(false)
})

test('a restart waits for text a person typed, not for a filled-in or a search field', () => {
  document.body.innerHTML = '<input value="filled in"><input type="search"><textarea></textarea>'
  expect(unsentWork()).toBe(false)
  const type = (field: HTMLInputElement | HTMLTextAreaElement, text: string) => {
    field.value = text
    field.dispatchEvent(new Event('input', { bubbles: true }))
  }
  type(document.querySelector<HTMLInputElement>('[type=search]')!, 'find')
  expect(unsentWork()).toBe(false)
  type(document.querySelector('textarea')!, 'hi')
  expect(unsentWork()).toBe(true)
  document.body.innerHTML = ''
  expect(unsentWork()).toBe(false)
})
