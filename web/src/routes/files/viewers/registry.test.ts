import { viewerFor } from '@/routes/files/viewers/registry'

describe('viewerFor', () => {
  it('reads images, PDFs and media as bytes', () => {
    expect(viewerFor('assets/Logo.PNG')).toEqual({ kind: 'image', bytes: true, preview: false })
    expect(viewerFor('docs/spec.pdf')).toEqual({ kind: 'pdf', bytes: true, preview: false })
    expect(viewerFor('demo.webm')).toEqual({ kind: 'video', bytes: true, preview: false })
    expect(viewerFor('beep.mp3')).toEqual({ kind: 'audio', bytes: true, preview: false })
  })

  it('reads SVG, tables, Markdown and notebooks as text with a preview', () => {
    expect(viewerFor('icon.svg')).toEqual({ kind: 'svg', bytes: false, preview: true })
    expect(viewerFor('data.tsv')).toEqual({ kind: 'tsv', bytes: false, preview: true })
    expect(viewerFor('README.md')).toEqual({ kind: 'markdown', bytes: false, preview: true })
    expect(viewerFor('analysis.ipynb')).toEqual({ kind: 'notebook', bytes: false, preview: true })
  })

  it('opens everything else in the editor', () => {
    expect(viewerFor('main.go')).toEqual({ kind: 'text', bytes: false, preview: false })
    expect(viewerFor('Makefile')).toEqual({ kind: 'text', bytes: false, preview: false })
  })
})
