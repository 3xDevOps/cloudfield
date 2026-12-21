import { useEffect, useMemo, useState } from 'react'
import { ArrowLeft, ChevronRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { ListRow } from '@/components/ui/list-row'
import { Markdown } from '@/components/ui/markdown'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { MemoryEntry, MemoryVersion, MemoryWriter } from '@/lib/memory-types'
import { cn } from '@/lib/utils'
import { parsePatch } from '@/routes/diff/parse'
import { FilePatch } from '@/routes/diff/patch-view'
import { memoryDate } from '@/routes/settings/memory-caption'

const writers: Record<string, string | undefined> & Record<MemoryWriter, string> = { person: 'you', assistant: 'your Assistant', server: 'the server' }

const versionWhen = (v: MemoryVersion) => `${memoryDate(v.created_at, new Date())} by ${writers[v.changed_by] ?? v.changed_by}`

/** An entry's versions, newest first; choosing one shows what changed from the one before it, as the Changes view draws a patch. */
export function EntryHistory({ client, entry, version, phone, onVersion, onBack }: {
  client: Api
  entry: MemoryEntry
  /** The version shown; absent is the newest. */
  version?: number
  phone: boolean
  onVersion: (version: number) => void
  onBack: () => void
}) {
  const [versions, setVersions] = useState<MemoryVersion[] | null>(null)
  const [patch, setPatch] = useState<{ version: number; text: string } | null>(null)
  const [mode, setMode] = useState('changes')
  const [error, setError] = useState<string | null>(null)
  const shown = version ?? entry.version
  // On a phone the list is its own screen until a version is chosen.
  const listOnly = phone && version === undefined

  useEffect(() => {
    let live = true
    client.assistantMemoryHistory({ id: entry.id }).then(
      (result) => live && setVersions([...result.versions].sort((a, b) => b.version - a.version)),
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, entry.id, entry.version])

  useEffect(() => {
    if (shown < 2 || listOnly) return
    let live = true
    client.assistantMemoryHistory({ id: entry.id, from: shown - 1, to: shown }).then(
      (result) => live && setPatch({ version: shown, text: result.patch ?? '' }),
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, entry.id, shown, listOnly])

  const file = useMemo(() => (patch && patch.version === shown ? parsePatch(patch.text)[0] : undefined), [patch, shown])
  const body = versions?.find((v) => v.version === shown)?.body
  const whole = mode === 'whole' || shown < 2

  const name = `History, ${versions?.length ?? 0} versions`
  const lines = (v: MemoryVersion) => (
    <span className="flex min-w-0 flex-col">
      <span className="text-ui text-text">{`Version ${v.version}`}</span>
      <span className="text-ui-sm text-muted">{versionWhen(v)}</span>
    </span>
  )
  const list = versions && (listOnly
    ? (
      <InsetList aria-label={name}>
        {versions.map((v) => (
          <InsetListItem key={v.version} onOpen={() => onVersion(v.version)}>
            <span className="min-w-0 flex-1">{lines(v)}</span>
            <ChevronRight aria-hidden className="size-4 shrink-0 text-muted" />
          </InsetListItem>
        ))}
      </InsetList>
    )
    : (
      <ol aria-label={name} className="flex w-44 shrink-0 flex-col gap-px">
        {versions.map((v) => (
          <li key={v.version}>
            <ListRow selected={v.version === shown} className="h-auto py-1 coarse:h-auto coarse:min-h-11 [&_span]:whitespace-normal" onClick={() => onVersion(v.version)}>
              {lines(v)}
            </ListRow>
          </li>
        ))}
      </ol>
    ))

  return (
    <section aria-label="History" className="flex min-w-0 flex-col gap-3">
      <div className="flex min-w-0 flex-col">
        <h3 tabIndex={-1} data-history-heading className="text-title text-text outline-none">{listOnly ? 'History' : shown < 2 ? `Version ${shown}` : <>{`Version ${shown - 1} `}<span className="align-middle">→</span>{` ${shown}`}</>}</h3>
        <p className="font-code text-ui-sm break-all text-muted">{entry.path}</p>
      </div>
      {!phone && <Button size="sm" variant="ghost" className="-ml-2 self-start" onClick={onBack}><ArrowLeft />Back to the entry</Button>}
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      {listOnly ? list : (
        <>
          {shown >= 2 && (
            <RadioPills aria-label="Show" value={mode} onValueChange={setMode} className="self-end">
              <RadioPillsItem value="changes">Changes</RadioPillsItem>
              <RadioPillsItem value="whole">Whole text</RadioPillsItem>
            </RadioPills>
          )}
          <div className={cn('flex min-w-0 gap-3', phone ? 'flex-col' : 'items-start')}>
            {!phone && list}
            <div className="min-w-0 flex-1">
              {whole
                ? body !== undefined && <Markdown text={body} />
                : file && (
                  <div className="min-w-0 overflow-hidden rounded-panel border border-seam">
                    <FilePatch file={file} wrap wrapWords />
                  </div>
                )}
            </div>
          </div>
        </>
      )}
      <p className="text-ui-sm text-muted">Versions are kept for a year.</p>
    </section>
  )
}
