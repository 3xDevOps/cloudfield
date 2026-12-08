import { type KeyboardEvent, type Ref, useEffect, useRef, useState } from 'react'
import { CaseSensitive, Regex, Search } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { Input } from '@/components/ui/input'
import { ListRow } from '@/components/ui/list-row'
import { message } from '@/lib/format'
import type { FilesSearchMatch } from '@/lib/types'
import { FileIcon } from '@/routes/files/file-icon'
import type { FileOps, SearchOptions } from '@/routes/files/ops'
import type { FileTarget } from '@/routes/files/paths'
import { baseName, parentPath } from '@/routes/files/sources'

const pause = 300
/** Characters kept before a match that sits far into its line. */
const lead = 12

/** The UTF-16 indices of the UTF-8 byte range `start` to `end` of `text`. */
export function byteRange(text: string, start: number, end: number): [number, number] {
  const bytes = new TextEncoder().encode(text)
  const decoder = new TextDecoder()
  return [decoder.decode(bytes.subarray(0, start)).length, decoder.decode(bytes.subarray(0, end)).length]
}

/** A match as the editor reveals it: its line, and where in the server's text the match sits. */
export function matchTarget(match: FilesSearchMatch): FileTarget {
  const [start, end] = byteRange(match.text, match.match_start, match.match_end)
  return { path: match.path, line: match.line, match: { text: match.text, start, end } }
}

type Asked = { query: string } & SearchOptions
type Results = Asked & ({ matches: FilesSearchMatch[]; truncated: boolean } | { error: string })

/** Find in files: one files.search per query, the newest one answering. */
export function FileSearch({ ops, hidden, input, onOpen }: {
  ops: FileOps
  hidden: boolean
  input: Ref<HTMLInputElement>
  onOpen: (target: FileTarget) => void
}) {
  const [asked, setAsked] = useState<Asked>({ query: '', regex: false, caseSensitive: false })
  const [results, setResults] = useState<Results | null>(null)
  const [busy, setBusy] = useState(false)
  const [opened, setOpened] = useState<FilesSearchMatch | null>(null)
  const request = useRef<AbortController | null>(null)
  const timer = useRef(0)
  const scope = ops.key('')
  const search = ops.search

  const run = (next: Asked) => {
    window.clearTimeout(timer.current)
    request.current?.abort()
    request.current = null
    setBusy(Boolean(next.query))
    if (!next.query || !search) return setResults(null)
    const controller = new AbortController()
    request.current = controller
    const answer = (result: { matches: FilesSearchMatch[]; truncated: boolean } | { error: string }) => {
      if (request.current !== controller) return
      setResults({ ...next, ...result })
      setBusy(false)
    }
    search(next.query, next, controller.signal).then(answer, (err) => answer({ error: message(err) }))
  }
  const change = (next: Asked, later = false) => {
    setAsked(next)
    if (!later) return run(next)
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => run(next), pause)
  }

  useEffect(() => {
    setResults(null)
    if (asked.query) run(asked)
  }, [scope])
  useEffect(() => () => {
    window.clearTimeout(timer.current)
    request.current?.abort()
  }, [])

  const keys = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
    const rows = [...event.currentTarget.querySelectorAll<HTMLElement>('input, [data-match]')]
    const next = rows[rows.indexOf(event.target as HTMLElement) + (event.key === 'ArrowDown' ? 1 : -1)]
    if (!next) return
    event.preventDefault()
    next.focus()
  }

  const matches = results && 'matches' in results ? results.matches : []
  // The server sorts matches by path, then line.
  const files: [string, FilesSearchMatch[]][] = []
  for (const match of matches) {
    const last = files.at(-1)
    if (last?.[0] === match.path) last[1].push(match)
    else files.push([match.path, [match]])
  }
  const toggle = (name: string, on: boolean, Icon: typeof Regex, flip: () => void) => (
    <Button variant={on ? 'secondary' : 'ghost'} size="icon-sm" label={name} aria-pressed={on} onClick={flip}>
      <Icon />
    </Button>
  )

  return (
    <div hidden={hidden} className="flex min-h-0 flex-1 flex-col" onKeyDown={keys}>
      <div role="search" aria-label="Find in files" className="relative flex shrink-0 items-center gap-1 px-2 pt-2 pb-1">
        <Search aria-hidden className="pointer-events-none absolute left-4 size-3.5 text-muted" />
        <Input
          ref={input}
          aria-label="Search in files"
          placeholder="Search in files"
          value={asked.query}
          className="min-w-0 flex-1 pl-7 font-code"
          onChange={(event) => change({ ...asked, query: event.target.value }, true)}
          onKeyDown={(event) => event.key === 'Enter' && run(asked)}
        />
        {toggle('Match case', asked.caseSensitive, CaseSensitive, () => change({ ...asked, caseSensitive: !asked.caseSensitive }))}
        {toggle('Regex', asked.regex, Regex, () => change({ ...asked, regex: !asked.regex }))}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-1 pb-2">
        <p role="status" className="px-2 py-1 text-ui-sm text-muted empty:hidden">
          {busy ? 'Searching…' : !results ? (asked.query ? '' : `Searches every file in ${ops.rootLabel}.`) : 'error' in results ? '' : matches.length === 0 ? 'No results.'
            : `${matches.length.toLocaleString()} ${matches.length === 1 ? 'result' : 'results'} in ${files.length.toLocaleString()} ${files.length === 1 ? 'file' : 'files'}`}
        </p>
        {results && 'error' in results && <p role="alert" className="px-2 py-1 text-ui-sm text-state-failed [overflow-wrap:anywhere]">{results.error}</p>}
        {files.map(([path, found], group) => (
          <div key={path} role="group" aria-label={path} className="pt-1">
            <p className="flex h-7 min-w-0 items-center gap-1.5 px-2 text-ui [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-muted" title={path}>
              <FileIcon name={baseName(path)} />
              <span className="min-w-0 truncate">
                {baseName(path)}
                {parentPath(path) && <span className="ml-1.5 text-ui-sm text-muted">{parentPath(path)}</span>}
              </span>
              <CountBadge className="ml-auto">{found.length}</CountBadge>
            </p>
            {found.map((match, index) => {
              const [start, end] = byteRange(match.text, match.match_start, match.match_end)
              const space = match.text.length - match.text.trimStart().length
              const from = Math.max(Math.min(space, start), start - lead)
              return (
                <ListRow
                  key={`${match.line}:${index}`}
                  data-match
                  tabIndex={group === 0 && index === 0 ? 0 : -1}
                  selected={opened === match}
                  title={`${path}:${match.line}`}
                  className="font-code text-ui-sm"
                  leading={<span className="w-8 shrink-0 text-right text-ui-xs text-muted tabular-nums">{match.line}</span>}
                  onClick={() => {
                    setOpened(match)
                    onOpen(matchTarget(match))
                  }}
                >
                  {from > space && '…'}
                  {match.text.slice(from, start)}
                  <mark className="rounded-chip bg-accent-soft text-accent">{match.text.slice(start, end)}</mark>
                  {match.text.slice(end)}
                </ListRow>
              )
            })}
          </div>
        ))}
        {results && 'matches' in results && results.truncated && <p className="px-2 py-2 text-ui-sm text-muted">Showing the first {matches.length.toLocaleString()} matches. Narrow the search to see the rest.</p>}
      </div>
    </div>
  )
}
