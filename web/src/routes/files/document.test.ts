import { LanguageDescription } from '@codemirror/language'
import { languages } from '@codemirror/language-data'
import { highlightCode } from '@lezer/highlight'
import { editorHighlight } from '@/routes/files/document'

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
