/** The first `limit` rows of delimited text, after one byte order mark. A
 * quoted field may hold the delimiter, line breaks and doubled quotes (RFC 4180). */
export function parseDelimited(text: string, delimiter: string, limit: number): { rows: string[][]; more: boolean } {
  const rows: string[][] = []
  let row: string[] = []
  let field = ''
  let quoted = false
  for (let at = text.startsWith('\uFEFF') ? 1 : 0; at < text.length; at++) {
    const char = text[at]
    if (quoted) {
      if (char !== '"') field += char
      else if (text[at + 1] === '"') field += text[++at]
      else quoted = false
    } else if (char === '"' && field === '') {
      quoted = true
    } else if (char === delimiter) {
      row.push(field)
      field = ''
    } else if (char === '\n' || char === '\r') {
      if (char === '\r' && text[at + 1] === '\n') at++
      row.push(field)
      field = ''
      rows.push(row)
      row = []
      if (rows.length > limit) return { rows: rows.slice(0, limit), more: true }
    } else {
      field += char
    }
  }
  if (field !== '' || row.length > 0) rows.push([...row, field])
  return { rows: rows.slice(0, limit), more: rows.length > limit }
}
