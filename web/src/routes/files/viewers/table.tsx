import { useMemo } from 'react'
import { Notice } from '@/routes/files/document'
import { parseDelimited } from '@/routes/files/viewers/csv'

const shownRows = 2000
const cell = 'max-w-96 truncate border-r border-b border-seam px-2 py-1 text-left'

export function TableView({ text, delimiter }: { text: string; delimiter: string }) {
  const { rows, more } = useMemo(() => parseDelimited(text, delimiter, shownRows + 1), [text, delimiter])
  if (rows.length === 0) return <Notice>No rows.</Notice>
  const [header, ...body] = rows
  return (
    <div className="min-h-0 flex-1 overflow-auto">
      <table className="border-separate border-spacing-0 font-code text-ui-sm text-text">
        <thead>
          <tr>{header.map((name, index) => <th key={index} scope="col" title={name} className={`${cell} sticky top-0 bg-chrome font-medium`}>{name}</th>)}</tr>
        </thead>
        <tbody>
          {body.map((row, index) => (
            <tr key={index}>{row.map((value, column) => <td key={column} title={value} className={cell}>{value}</td>)}</tr>
          ))}
        </tbody>
      </table>
      {more && <p className="px-2 py-3 text-ui-sm text-muted">Showing the first {shownRows.toLocaleString()} rows. Source has the whole file.</p>}
    </div>
  )
}
