import { useEffect, useMemo, useState } from 'react'
import { ArrowLeft } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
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

export const versionLine = (v: MemoryVersion, now = new Date()) => `Version ${v.version} · ${memoryDate(v.created_at, now)} · ${writers[v.changed_by] ?? v.changed_by}`

/** The server's unified diff between two versions, drawn as the Changes view draws a patch. Rules uses it for a rule's History. */
export function VersionPatch({ text }: { text: string }) {
  const file = useMemo(() => parsePatch(text)[0], [text])
  if (!file) return null
  return (
    <div className="min-w-0 overflow-hidden rounded-panel border border-seam">
      <FilePatch file={file} wrap wrapWords />
    </div>
  )
}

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

  const body = versions?.find((v) => v.version === shown)?.body
  const whole = mode === 'whole' || shown < 2

  const list = versions && (
    <ol aria-label={`History, ${versions.length} versions`} className={cn('flex flex-col gap-px', !phone && 'w-44 shrink-0')}>
      {versions.map((v) => (
        <li key={v.version}>
          <ListRow selected={!listOnly && v.version === shown} className={cn('h-auto py-1 [&_span]:whitespace-normal', phone && 'min-h-11')} onClick={() => onVersion(v.version)}>
            {versionLine(v)}
          </ListRow>
        </li>
      ))}
    </ol>
  )

  return (
    <section aria-label="History" className="flex min-w-0 flex-col gap-3">
      <div className="flex min-w-0 flex-col">
        <h3 tabIndex={-1} data-history-heading className="text-title text-text outline-none">{shown < 2 ? `Version ${shown}` : `Version ${shown - 1} → ${shown}`}</h3>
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
                : patch?.version === shown && <VersionPatch text={patch.text} />}
            </div>
          </div>
        </>
      )}
      <p className="text-ui-sm text-muted">Versions are kept for a year.</p>
    </section>
  )
}
