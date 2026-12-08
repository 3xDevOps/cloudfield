import { type ReactNode, useMemo } from 'react'
import { cn } from '@/lib/utils'
import { Notice } from '@/routes/files/document'
import { parseDelimited } from '@/routes/files/viewers/csv'
import { ViewerBar } from '@/routes/files/viewers/parts'

const maxRows = 2000
const maxColumns = 200
const maxCells = 20_000
const cell = 'max-w-96 truncate border-r border-b border-seam px-2 py-1 text-left'

const isNumber = (value: string) => value.trim() !== '' && Number.isFinite(Number(value))

export function TableView({ text, delimiter, lead, onDownload }: { text: string; delimiter: string; lead: ReactNode; onDownload?: () => void }) {
  const { header, body, more, width, columns, rows, numeric } = useMemo(() => {
    const { rows: [header = [], ...body], more } = parseDelimited(text, delimiter, maxRows + 1)
    const width = body.reduce((widest, row) => Math.max(widest, row.length), header.length)
    const columns = Math.min(width, maxColumns)
    const rows = body.slice(0, Math.min(maxRows, Math.floor(maxCells / Math.max(columns, 1)))).map((row) => row.slice(0, columns))
    const numeric = header.slice(0, columns).map((_, column) => rows.some((row) => row[column]?.trim()) && rows.every((row) => !row[column]?.trim() || isNumber(row[column])))
    return { header, body, more, width, columns, rows, numeric }
  }, [text, delimiter])
  const cut = more || rows.length < body.length || columns < width
  return (
    <>
      <ViewerBar onDownload={onDownload}>
        {lead}
        {header.length > 0 && <span className="min-w-0 truncate text-ui-xs text-muted">{body.length.toLocaleString()}{more && '+'} {body.length === 1 ? 'row' : 'rows'} · {header.length} {header.length === 1 ? 'column' : 'columns'}</span>}
      </ViewerBar>
      {header.length === 0 ? <Notice>No rows.</Notice> : (
        <div className="min-h-0 flex-1 overflow-auto px-3">
          <table className="border-separate border-spacing-0 border-l border-seam font-code text-ui-sm text-text">
            <thead>
              <tr>
                {header.slice(0, columns).map((name, index) => (
                  <th key={index} scope="col" title={name} className={cn(cell, 'sticky top-0 border-b-2 bg-chrome font-medium text-muted', numeric[index] && 'text-right')}>{name}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, index) => (
                <tr key={index}>
                  {row.map((value, column) => <td key={column} title={value} className={cn(cell, numeric[column] && 'text-right tabular-nums')}>{value}</td>)}
                </tr>
              ))}
            </tbody>
          </table>
          {cut && <p className="py-3 text-ui-sm text-muted">Showing the first {rows.length.toLocaleString()} {rows.length === 1 ? 'row' : 'rows'} and {columns} {columns === 1 ? 'column' : 'columns'}. Source has the whole file.</p>}
        </div>
      )}
    </>
  )
}
