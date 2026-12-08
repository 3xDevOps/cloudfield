import { type ReactNode, useMemo } from 'react'
import { cn } from '@/lib/utils'
import { Notice } from '@/routes/files/document'
import { parseDelimited } from '@/routes/files/viewers/csv'
import { ViewerBar } from '@/routes/files/viewers/parts'

const shownRows = 2000
const cell = 'max-w-96 truncate border-r border-b border-seam px-2 py-1 text-left'

const isNumber = (value: string) => value.trim() !== '' && Number.isFinite(Number(value))

export function TableView({ text, delimiter, lead, onDownload }: { text: string; delimiter: string; lead: ReactNode; onDownload?: () => void }) {
  const { header, body, more, numeric } = useMemo(() => {
    const { rows: [header = [], ...body], more } = parseDelimited(text, delimiter, shownRows + 1)
    const numeric = header.map((_, column) => body.some((row) => row[column]?.trim()) && body.every((row) => !row[column]?.trim() || isNumber(row[column])))
    return { header, body, more, numeric }
  }, [text, delimiter])
  return (
    <>
      <ViewerBar onDownload={onDownload}>
        {lead}
        {header.length > 0 && <span className="min-w-0 truncate text-ui-xs text-muted">{body.length.toLocaleString()}{more && '+'} {body.length === 1 ? 'row' : 'rows'} · {header.length} {header.length === 1 ? 'column' : 'columns'}</span>}
      </ViewerBar>
      {header.length === 0 ? <Notice>No rows.</Notice> : (
        <div className="min-h-0 flex-1 overflow-auto px-3">
          <table className="border-separate border-spacing-0 font-code text-ui-sm text-text">
            <thead>
              <tr>
                {header.map((name, index) => (
                  <th key={index} scope="col" title={name} className={cn(cell, 'sticky top-0 border-b-2 bg-chrome font-medium text-muted', numeric[index] && 'text-right')}>{name}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {body.map((row, index) => (
                <tr key={index}>
                  {row.map((value, column) => <td key={column} title={value} className={cn(cell, numeric[column] && 'text-right tabular-nums')}>{value}</td>)}
                </tr>
              ))}
            </tbody>
          </table>
          {more && <p className="py-3 text-ui-sm text-muted">Showing the first {shownRows.toLocaleString()} rows. Source has the whole file.</p>}
        </div>
      )}
    </>
  )
}
