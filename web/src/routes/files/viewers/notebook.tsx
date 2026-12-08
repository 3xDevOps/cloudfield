import { useMemo } from 'react'
import { CodeBlock } from '@/components/ui/code'
import { Highlighted, Markdown } from '@/components/ui/markdown'
import { message } from '@/lib/format'
import { cn } from '@/lib/utils'
import { Notice } from '@/routes/files/document'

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
  cells?: { cell_type: string; source: Text; outputs?: Output[] }[]
}

const joined = (text: Text | undefined) => (Array.isArray(text) ? text.join('') : text ?? '')

/** Read-only. HTML outputs are never rendered: they would run with the dashboard's origin. */
export function NotebookView({ text }: { text: string }) {
  const parsed = useMemo((): Notebook | Error => {
    try {
      return JSON.parse(text) as Notebook
    } catch (err) {
      return new Error(message(err))
    }
  }, [text])
  if (parsed instanceof Error) return <Notice alert>This notebook is not valid JSON: {parsed.message}</Notice>
  const lang = parsed.metadata?.language_info?.name ?? parsed.metadata?.kernelspec?.language ?? ''
  return (
    <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
      <div className="mx-auto flex max-w-3xl flex-col gap-3">
        {(parsed.cells ?? []).map((cell, index) =>
          cell.cell_type === 'markdown' ? (
            <Markdown key={index} text={joined(cell.source)} />
          ) : (
            <div key={index} className="flex min-w-0 flex-col gap-1">
              <CodeBlock>
                <code>{cell.cell_type === 'code' ? <Highlighted code={joined(cell.source)} lang={lang} /> : joined(cell.source)}</code>
              </CodeBlock>
              {cell.outputs?.map((output, at) => <CellOutput key={at} output={output} />)}
            </div>
          ),
        )}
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
