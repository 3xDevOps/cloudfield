import { unsentWork } from '@/components/auto-update'
import { useWordDrafts } from '@/components/focus/decision'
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
  ['an open dialog', () => { document.body.innerHTML = '<div role="dialog" data-state="open"></div>' }, () => { document.body.innerHTML = '' }],
])('a restart waits for %s', (_, start, finish) => {
  expect(unsentWork()).toBe(false)
  start()
  expect(unsentWork()).toBe(true)
  finish()
  expect(unsentWork()).toBe(false)
})
