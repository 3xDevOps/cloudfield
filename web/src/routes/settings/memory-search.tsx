import { type ReactNode, useEffect, useId, useState } from 'react'
import { Search } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Input } from '@/components/ui/input'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { SectionLabel } from '@/components/ui/section-label'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { MemorySearchHit } from '@/lib/memory-types'
import { memoryDate, trustWords } from '@/routes/settings/memory-caption'

const label = 'Search memory, the log and earlier conversations'
const pageSize = 20
const debounceMs = 250

/** The search box: the query it reports trails typing by 250 ms; Escape clears it. */
export function MemorySearchBox({ onQuery }: { onQuery: (query: string) => void }) {
  const [text, setText] = useState('')
  useEffect(() => {
    const timer = setTimeout(() => onQuery(text.trim()), debounceMs)
    return () => clearTimeout(timer)
  }, [text, onQuery])
  return (
    <div id="memory-search" role="search" className="relative min-w-0">
      <Search aria-hidden className="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-muted" />
      <Input
        type="search"
        aria-label={label}
        placeholder={label}
        value={text}
        className="pl-7"
        onChange={(event) => setText(event.target.value)}
        onKeyDown={(event) => {
          if (event.key !== 'Escape' || text === '') return
          event.preventDefault()
          setText('')
          onQuery('')
        }}
      />
    </div>
  )
}

function Excerpt({ hit }: { hit: MemorySearchHit }) {
  const parts: ReactNode[] = []
  let at = 0
  for (const [start, end] of hit.matches ?? []) {
    parts.push(hit.excerpt.slice(at, start), <span key={start} className="font-medium text-text">{hit.excerpt.slice(start, end)}</span>)
    at = end
  }
  parts.push(hit.excerpt.slice(at))
  return <span className="line-clamp-2 text-ui-sm text-muted">{parts}</span>
}

const stateWords: Record<MemorySearchHit['state'], string> = { active: 'Active', superseded: 'Superseded', retired: 'Retired', quarantined: 'Quarantined', answered: 'Answered' }

function title(hit: MemorySearchHit): string {
  if (hit.kind === 'conversation') return 'Earlier conversation'
  if (hit.kind === 'question') return `Question from ${hit.session_title ?? 'a session'}`
  return hit.path ?? ''
}

/** Server results, quarantined ones under Untrusted; an entry opens in the reader, a question on Needs you. */
export function SearchResults({ client, query, onOpenEntry, onOpenQuestion }: {
  client: Api
  query: string
  onOpenEntry: (hit: MemorySearchHit) => void
  onOpenQuestion: (id: string) => void
}) {
  const [hits, setHits] = useState<MemorySearchHit[] | null>(null)
  const [cursor, setCursor] = useState<string | undefined>()
  const [error, setError] = useState<string | null>(null)
  const statusID = useId()

  useEffect(() => {
    let live = true
    setHits(null)
    setError(null)
    client.assistantMemorySearch({ query, limit: pageSize }).then(
      (result) => {
        if (!live) return
        setHits(result.hits)
        setCursor(result.next_cursor)
      },
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, query])

  const more = async () => {
    try {
      const result = await client.assistantMemorySearch({ query, limit: pageSize, cursor })
      setHits((current) => [...(current ?? []), ...result.hits])
      setCursor(result.next_cursor)
    } catch (err) {
      setError(errorSentence(err))
    }
  }

  const row = (hit: MemorySearchHit) => {
    const opens = hit.kind === 'entry' ? () => onOpenEntry(hit) : hit.kind === 'question' ? () => onOpenQuestion(hit.id) : undefined
    const content = (
      <>
        <span className="flex min-w-0 items-baseline gap-2">
          <span className={hit.kind === 'entry' ? 'min-w-0 flex-1 truncate font-code text-ui text-text' : 'min-w-0 flex-1 truncate text-ui text-text'}>{title(hit)}</span>
          <span className="shrink-0 text-ui-sm text-muted tabular-nums">{memoryDate(hit.at)}</span>
          {hit.share === 'shareable' && <Badge>Shareable</Badge>}
          {hit.state === 'quarantined' && <Badge tone="needs-you">Quarantined</Badge>}
        </span>
        <Excerpt hit={hit} />
        <span className="text-ui-sm text-muted">{`${stateWords[hit.state]} · ${trustWords[hit.trust]}`}</span>
      </>
    )
    // A conversation row shows its excerpt only until the Assistant's kept history can be opened at a message.
    return opens
      ? <InsetListItem key={`${hit.kind}-${hit.id}`} onOpen={opens} className="flex-col items-stretch gap-0.5 py-2">{content}</InsetListItem>
      : <InsetListItem key={`${hit.kind}-${hit.id}`} className="flex-col items-stretch gap-0.5 py-2">{content}</InsetListItem>
  }

  const trusted = hits?.filter((h) => h.state !== 'quarantined') ?? []
  const untrusted = hits?.filter((h) => h.state === 'quarantined') ?? []
  const count = hits?.length ?? 0
  return (
    <section aria-label="Search results" aria-describedby={statusID} className="flex min-w-0 flex-col gap-3">
      <p id={statusID} role="status" className="text-ui-sm text-muted">
        {hits === null ? '' : count === 0 ? `No matches for "${query}"` : count === 1 ? '1 result' : `${count} results`}
      </p>
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      {trusted.length > 0 && <InsetList>{trusted.map(row)}</InsetList>}
      {untrusted.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <SectionLabel as="h3">{`Untrusted · ${untrusted.length}`}</SectionLabel>
          <InsetList>{untrusted.map(row)}</InsetList>
        </div>
      )}
      {cursor && <Button size="sm" variant="secondary" className="self-start" onClick={() => void more()}>Show 20 more</Button>}
    </section>
  )
}
