import { LanguageDescription } from '@codemirror/language'
import { languages } from '@codemirror/language-data'
import { highlightCode } from '@lezer/highlight'
import type { EditorView } from '@codemirror/view'
import { act, render } from '@testing-library/react'
import { createElement } from 'react'
import { EditableDocument, editorHighlight } from '@/routes/files/document'

async function coloured(file: string, code: string) {
  const { language } = await LanguageDescription.matchFilename(languages, file)!.load()
  const out: string[] = []
  highlightCode(code, language.parser.parse(code), editorHighlight, (text, classes) => classes && out.push(text.trim()), () => {})
  return out
}

describe('editorHighlight', () => {
  it('colours YAML keys, quoted values, comments and punctuation', async () => {
    expect(await coloured('ci.yaml', 'name: "api" # the service\nports:\n  - 8080\n')).toEqual(['name', ':', '"api"', '# the service', 'ports', ':', '-'])
  })

  it('colours Go declarations, calls, types and literals, and leaves plain names in the text colour', async () => {
    expect(await coloured('main.go', 'func total(rows []Row) int {\n\treturn len(rows) + 1\n}\n')).toEqual(
      ['func', 'total', '(', '[', ']', 'Row', ')', 'int', '{', 'return', 'len', '(', ')', '+', '1', '}'],
    )
  })
})

describe('EditableDocument', () => {
  it('paints selected text sky, not with the faint fill of a selected row', () => {
    render(createElement(EditableDocument, { path: 'notes.txt', document: { content: 'one\n', truncated: false }, canEdit: true, onChange: () => {}, onSave: () => {} }))
    const sheets = [...document.querySelectorAll('style')].map((style) => style.textContent).join('\n')
    const rules = [...sheets.matchAll(/[^{}]*\.cm-selectionBackground[^{}]*\{([^}]*)\}/g)].map((m) => m[1]).join('\n')
    expect(rules).toContain('var(--accent-mark)')
    expect(rules).not.toContain('var(--selection)')
  })

  it('unmarks the line a search result opened at while text on it is selected, so the selection shows', () => {
    const editor: { view?: EditorView } = {}
    const content = 'first line\nconst total = sum(rows)\nlast line\n'
    const { container } = render(createElement(EditableDocument, {
      path: 'src/total.js',
      document: { content, truncated: false },
      canEdit: true,
      reveal: { path: 'src/total.js', line: 2, match: { text: 'const total = sum(rows)', start: 6, end: 11 } },
      onChange: () => {},
      onSave: () => {},
      onView: (view: EditorView | null) => { editor.view = view ?? undefined },
    }))
    const marked = () => container.querySelector('.cm-marked-line')
    expect(editor.view!.state.sliceDoc(editor.view!.state.selection.main.from, editor.view!.state.selection.main.to)).toBe('total')
    expect(marked()).toBeNull()
    act(() => editor.view!.dispatch({ selection: { anchor: editor.view!.state.selection.main.to } }))
    expect(marked()?.textContent).toBe('const total = sum(rows)')
    act(() => editor.view!.dispatch({ selection: { anchor: 0, head: 5 } }))
    expect(marked()?.textContent).toBe('const total = sum(rows)')
  })

  it('keeps the mark while the whole line before it is selected, a selection that ends where the marked line starts', () => {
    const editor: { view?: EditorView } = {}
    const { container } = render(createElement(EditableDocument, {
      path: 'notes.txt',
      document: { content: 'one\ntwo\nthree', truncated: false },
      canEdit: true,
      reveal: { path: 'notes.txt', line: 2 },
      onChange: () => {},
      onSave: () => {},
      onView: (view: EditorView | null) => { editor.view = view ?? undefined },
    }))
    act(() => editor.view!.dispatch({ selection: { anchor: 0, head: 4 } }))
    expect(container.querySelector('.cm-marked-line')?.textContent).toBe('two')
  })
})
