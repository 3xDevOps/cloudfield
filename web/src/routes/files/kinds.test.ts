import { fileKind } from '@/routes/files/kinds'

describe('fileKind', () => {
  it('reads the kind from the extension, in any case', () => {
    expect(['a/logo.PNG', 'icon.svg', 'docs/spec.pdf', 'clip.webm', 'song.mp3', 'data.csv', 'data.tsv', 'README.md', 'nb.ipynb'].map(fileKind))
      .toEqual(['image', 'svg', 'pdf', 'video', 'audio', 'csv', 'tsv', 'markdown', 'notebook'])
  })

  it('treats unknown extensions, no extension and dotted folders as text', () => {
    expect(['main.go', 'Makefile', 'v1.2/LICENSE', 'x.constructor'].map(fileKind)).toEqual(['text', 'text', 'text', 'text'])
  })
})
