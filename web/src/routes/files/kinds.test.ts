import { blobType, fileKind } from '@/routes/files/kinds'

describe('fileKind', () => {
  it('reads the kind from the extension, in any case', () => {
    expect(['a/logo.PNG', 'icon.svg', 'docs/spec.pdf', 'clip.webm', 'song.mp3', 'data.csv', 'data.tsv', 'README.md', 'nb.ipynb'].map(fileKind))
      .toEqual(['image', 'svg', 'pdf', 'video', 'audio', 'csv', 'tsv', 'markdown', 'notebook'])
  })

  it('treats unknown extensions, no extension and dotted folders as text', () => {
    expect(['main.go', 'Makefile', 'v1.2/LICENSE', 'x.constructor'].map(fileKind)).toEqual(['text', 'text', 'text', 'text'])
  })
})

describe('blobType', () => {
  it('types pictures, PDFs and media from a fixed list, in any case', () => {
    expect(['a.PNG', 'b.jpg', 'c.ico', 'd.pdf', 'e.webm', 'f.mp3'].map(blobType))
      .toEqual(['image/png', 'image/jpeg', 'image/x-icon', 'application/pdf', 'video/webm', 'audio/mpeg'])
  })

  it('never gives a type a browser renders as a document', () => {
    expect(['icon.svg', 'page.html', 'feed.xml', 'notes.md', 'main.go', 'Makefile'].map(blobType)).toEqual(Array(6).fill('application/octet-stream'))
  })
})
