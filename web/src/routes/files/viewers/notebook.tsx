import { useMemo } from 'react'
import type { Components } from 'react-markdown'
import { CodeBlock } from '@/components/ui/code'
import { Highlighted, Markdown } from '@/components/ui/markdown'
import { message } from '@/lib/format'
import { cn } from '@/lib/utils'
import { Notice } from '@/routes/files/document'
import { RemoteImage } from '@/routes/files/viewers/markdown'
import { previewAbove } from '@/routes/files/viewers/registry'

type Text = string | string[]

interface Output {
  output_type: string
  text?: Text
  data?: Record<string, Text>
  ename?: string
  evalue?: string
}

interface Notebook {
  metadata?: { language_info?: { name?: string }; kernelspec?: { language?: string } }
  cells: { cell_type: string; source: Text; outputs?: Output[] }[]
}

const joined = (text: Text | undefined) => (Array.isArray(text) ? text.join('') : text ?? '')

const shownCells = 500
const cellOverrides: Components = { img: RemoteImage }

const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === 'object' && value !== null && !Array.isArray(value)
const isText = (value: unknown) => typeof value === 'string' || (Array.isArray(value) && value.every((line) => typeof line === 'string'))
function isOutput(output: unknown) {
  if (!isRecord(output) || typeof output.output_type !== 'string' || (output.text !== undefined && !isText(output.text))) return false
  const { data } = output
  return data === undefined || (isRecord(data) && ['image/png', 'image/jpeg', 'text/plain'].every((type) => data[type] === undefined || isText(data[type])))
}
const isCell = (cell: unknown) =>
  isRecord(cell) && typeof cell.cell_type === 'string' && isText(cell.source) && (cell.outputs === undefined || (Array.isArray(cell.outputs) && cell.outputs.every(isOutput)))

/** The notebook in text, or why this viewer cannot show it. */
function readNotebook(text: string): Notebook | string {
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch (err) {
    return `This notebook is not valid JSON: ${message(err)}`
  }
  if (isRecord(parsed) && typeof parsed.nbformat === 'number' && parsed.nbformat < 4) {
    return `This notebook is in nbformat ${parsed.nbformat}, which this viewer does not read. Source has its text.`
  }
  if (!isRecord(parsed) || !Array.isArray(parsed.cells) || !parsed.cells.every(isCell)) return 'This is not a notebook this viewer reads. Source has its text.'
  return parsed as unknown as Notebook
}

/** Read-only. HTML outputs are never rendered: they would run with the dashboard's origin. */
export function NotebookView({ text }: { text: string }) {
  const notebook = useMemo(() => readNotebook(text), [text])
  if (typeof notebook === 'string') return <Notice alert>{notebook}</Notice>
  const lang = notebook.metadata?.language_info?.name ?? notebook.metadata?.kernelspec?.language ?? ''
  return (
    <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
      <div className="mx-auto flex max-w-3xl flex-col gap-3">
        {notebook.cells.slice(0, shownCells).map((cell, index) =>
          cell.cell_type === 'markdown' ? (
            joined(cell.source).length > previewAbove
              ? <pre key={index} className="overflow-x-auto font-code text-ui-sm whitespace-pre-wrap text-text">{joined(cell.source)}</pre>
              : <div key={index} className="file-markdown"><Markdown text={joined(cell.source)} overrides={cellOverrides} /></div>
          ) : (
            <div key={index} className="flex min-w-0 flex-col gap-1">
              <CodeBlock>
                <code>{cell.cell_type === 'code' ? <Highlighted code={joined(cell.source)} lang={lang} /> : joined(cell.source)}</code>
              </CodeBlock>
              {cell.outputs?.map((output, at) => <CellOutput key={at} output={output} />)}
            </div>
          ),
        )}
        {notebook.cells.length > shownCells && <p className="text-ui-sm text-muted">Showing the first {shownCells} of {notebook.cells.length.toLocaleString()} cells. Source has the whole file.</p>}
      </div>
    </div>
  )
}

function CellOutput({ output }: { output: Output }) {
  const image = output.data?.['image/png'] ? 'png' : output.data?.['image/jpeg'] ? 'jpeg' : ''
  if (image) return <img alt="Cell output" src={`data:image/${image};base64,${joined(output.data![`image/${image}`]).replace(/\s/g, '')}`} className="max-w-full self-start" />
  const text = output.output_type === 'error' ? `${output.ename}: ${output.evalue}` : joined(output.text ?? output.data?.['text/plain'])
  if (!text) return null
  return <pre className={cn('overflow-x-auto px-3 font-code text-ui-sm whitespace-pre', output.output_type === 'error' ? 'text-state-failed' : 'text-muted')}>{text}</pre>
}
