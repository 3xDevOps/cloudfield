import { Fragment, type ReactNode, type RefObject, useId, useRef, useState } from 'react'
import type { Components } from 'react-markdown'
import { ExternalLink, History, Pencil, Trash2 } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CodeBlock } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { CopyButton } from '@/components/ui/copy-button'
import { Link, Markdown } from '@/components/ui/markdown'
import { Textarea } from '@/components/ui/textarea'
import { errorSentence } from '@/lib/format'
import type { MemoryEntry, MemoryShare } from '@/lib/memory-types'
import { cn } from '@/lib/utils'
import { memoryCaption, memoryDate, readIn, sourceOf, useRunTitle } from '@/routes/settings/memory-caption'
import { entryBadges } from '@/routes/settings/memory-entries'
import type { Folder } from '@/routes/settings/memory-folders'
import { ShareControl } from '@/routes/settings/memory-share'
import type { Route } from '@/store/ui'

export const maxBytes = 8192
const stale = /changed since you saw it/

const bodyOverrides: Components = {
  img: ({ alt, src }) => <span className="text-muted">{`Image: ${alt ?? ''} · ${typeof src === 'string' ? src : ''}`}</span>,
  a: ({ href, children }) => <Link href={href}>{children}</Link>,
}

/** Where Open the source goes, or nothing when the source has no page the member can open. */
export function sourceRoute(e: MemoryEntry, assistantOn: boolean): Route | undefined {
  const { kind, ref } = sourceOf(e.source)
  switch (kind) {
    case 'question': return ref ? { name: 'needs-you', params: { question: ref } } : undefined
    case 'session': return ref ? { name: 'run', params: { runId: ref } } : undefined
    case 'grant': return { name: 'settings', params: { section: 'approval-rules' } }
    case 'setup': return assistantOn ? { name: 'settings', params: { section: 'assistant' } } : undefined
    default: return undefined
  }
}

export const byteLength = (text: string) => new TextEncoder().encode(text).length

const kib = (bytes: number) => (bytes / 1024).toFixed(1).replace(/\.0$/, '')

/** The body editor: monospace, grows to 24 lines, counts bytes from 75% of 8 KiB. */
export function EntryEditor({ initial, phone, onSave, onCancel, onShowNew, nameField, changedByPush = false }: {
  initial: string
  phone: boolean
  onSave: (body: string) => Promise<void>
  onCancel: () => void
  onShowNew?: () => void
  nameField?: ReactNode
  changedByPush?: boolean
}) {
  const [body, setBody] = useState(initial)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const bytes = byteLength(body)
  const over = bytes > maxBytes
  const id = useId()
  const save = async () => {
    if (changedByPush) return
    setSaving(true)
    setError(null)
    try {
      await onSave(body)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setSaving(false)
    }
  }
  const buttons = (
    <>
      <Button size="sm" variant="secondary" className={cn(phone && 'h-11 flex-1')} onClick={onCancel}>Cancel</Button>
      <Button size="sm" className={cn(phone && 'h-11 flex-1')} disabled={changedByPush || saving || over || body.trim() === ''} onClick={() => void save()}>Save</Button>
    </>
  )
  return (
    <form className="flex min-w-0 flex-col gap-2" onSubmit={(event) => { event.preventDefault(); void save() }}>
      {nameField}
      <label htmlFor={id} className="sr-only">Body</label>
      <Textarea id={id} value={body} onChange={(event) => setBody(event.target.value)} className="max-h-[calc(24lh+1rem)] min-h-40 font-code field-sizing-content" />
      {bytes >= maxBytes * 0.75 && <p className={cn('text-ui-sm tabular-nums', over ? 'text-state-failed' : 'text-muted')}>{`${kib(bytes)} of 8 KiB`}</p>}
      {over && <p className="text-ui-sm text-state-failed">Entries are at most 8 KiB.</p>}
      {changedByPush && (
        <p role="status" className="text-ui-sm text-text">
          The folder push changed this entry. Copy any draft you want to keep, then choose Cancel and Show the new version.
        </p>
      )}
      {error && (
        <Callout tone="failed" role="alert" actions={!changedByPush && onShowNew && stale.test(error) && <Button size="sm" variant="secondary" onClick={onShowNew}>Show the new version</Button>}>
          {error}
        </Callout>
      )}
      {phone
        ? <div role="toolbar" aria-label="Entry actions" className="sticky bottom-[var(--keyboard-inset,0px)] -mx-4 flex gap-2 border-t border-seam bg-chrome px-4 pt-2 pb-[calc(0.5rem+env(safe-area-inset-bottom))]">{buttons}</div>
        : <div className="flex gap-2">{buttons}</div>}
    </form>
  )
}

function HeaderFields({ entry, workspace }: { entry: MemoryEntry; workspace: string }) {
  const rows: [string, string | undefined][] = [
    ['id', entry.id], ['path', entry.path], ['kind', entry.kind], ['effect', entry.effect], ['scope', entry.workspace_id ? workspace : 'all'],
    ['share', entry.share], ['state', entry.state], ['written_by', entry.written_by],
    ['source', entry.source], ['trust', entry.trust],
    ['confirmed', String(entry.confirmed)], ['said_at', entry.said_at], ['reason', entry.reason],
    ['until', entry.until], ['supersedes', entry.supersedes], ['version', String(entry.version)],
  ]
  return (
    <Collapsible>
      <CollapsibleTrigger className="text-muted">Header</CollapsibleTrigger>
      <CollapsibleContent>
        <dl className="grid grid-cols-[8rem_minmax(0,1fr)] gap-x-3 gap-y-0.5 px-5 py-2 font-code text-ui-sm">
          {rows.filter(([, v]) => v).map(([k, v]) => <Fragment key={k}><dt className="text-muted">{k}</dt><dd className="break-all text-text">{v}</dd></Fragment>)}
        </dl>
      </CollapsibleContent>
    </Collapsible>
  )
}

export function PathHeading({ entry, heading, showBadges = true }: { entry: MemoryEntry; heading: RefObject<HTMLHeadingElement | null>; showBadges?: boolean }) {
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-1.5">
      <h3 ref={heading} tabIndex={-1} data-path-heading className="min-w-0 font-code text-ui font-medium break-all text-text outline-none">{entry.path}</h3>
      <CopyButton text={entry.path} label="Copy path" source={heading} />
      {showBadges && entryBadges(entry).map((b) => <Badge key={b} tone={b === 'Quarantined' ? 'needs-you' : 'neutral'}>{b}</Badge>)}
    </div>
  )
}

/** Above the app's phone tab bar, which stays reachable, or above the safe area where the tab bar is hidden. */
const aboveTabBar = { bottom: 'var(--phone-tabs-height, env(safe-area-inset-bottom))' }

export type DocumentActions = {
  onEdit: (body: string) => Promise<void>
  onShare: (share: Exclude<MemoryShare, 'private'>) => Promise<void>
  onHistory: () => void
  onForget: () => void
  onOpen: (route: Route) => void
  onOpenPath: (path: string) => void
  onShowNew: () => void
  onKeep: () => Promise<void>
  onDrop: () => void
}

/** The open entry: path, caption, actions, who can read it, then the body and its header. */
export function MemoryDocument({ entry, folder, phone, assistantOn, workspace, lookups, preview, changed, editing, setEditing, heading, actions }: {
  entry: MemoryEntry
  folder: Folder
  phone: boolean
  assistantOn: boolean
  workspace: string
  lookups: boolean
  preview: boolean
  /** A newer version was written since this one opened. */
  changed: 'push' | 'list' | undefined
  editing: boolean
  setEditing: (editing: boolean) => void
  heading: RefObject<HTMLHeadingElement | null>
  actions: DocumentActions
}) {
  const editButton = useRef<HTMLButtonElement>(null)
  const title = useRunTitle()
  const caption = memoryCaption(entry, new Date(), title)
  const read = readIn(entry, title)
  const source = sourceRoute(entry, assistantOn)
  const quarantined = entry.state === 'quarantined'
  const current = entry.state === 'active'
  const readOnly = folder.note !== undefined
  const canEdit = folder.edit && current && changed !== 'push'
  const hasHistory = entry.version > 1
  const canForget = !readOnly
  const [keepError, setKeepError] = useState<{ id: string; error: string } | null>(null)

  if (quarantined) {
    const keep = async () => {
      setKeepError(null)
      try {
        await actions.onKeep()
      } catch (err) {
        setKeepError({ id: entry.id, error: errorSentence(err) })
      }
    }
    return (
      <article aria-label={entry.path} className="flex min-w-0 flex-col gap-4">
        <div className="flex flex-col gap-1">
          <PathHeading entry={entry} heading={heading} />
          <p className="text-ui-sm text-muted">{caption}</p>
        </div>
        {read && (
          <p className="flex flex-wrap items-center gap-x-3 text-ui-sm text-text">
            {`Read in: ${read}`}
            {source && <Button variant="link" className="text-ui-sm" onClick={() => actions.onOpen(source)}><ExternalLink />Open the source</Button>}
          </p>
        )}
        <CodeBlock className="whitespace-pre-wrap [overflow-wrap:anywhere]">{entry.body}</CodeBlock>
        <p className="text-ui-sm text-muted">Not used and not shared until you keep it. No work waits on it.</p>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="secondary" className={cn(phone && 'h-11 flex-1')} onClick={() => void keep()}>Keep</Button>
          <Button size="sm" variant="ghost" className={cn(phone && 'h-11 flex-1')} onClick={actions.onDrop}>Drop</Button>
        </div>
        {keepError?.id === entry.id && <Callout tone="failed" role="alert">{keepError.error}</Callout>}
      </article>
    )
  }

  const historyLabel = `History, ${entry.version} versions`
  const forgetLabel = `Forget ${entry.path}`
  const barButton = 'h-14 flex-1 flex-col gap-0.5 text-ui-sm [&_svg]:size-5'
  return (
    <article aria-label={entry.path} className={cn('flex min-w-0 flex-col gap-4', phone && 'pb-16')}>
      {entry.state === 'superseded' && (
        <Callout tone="neutral" actions={entry.superseded_by_path && <Button size="sm" variant="secondary" onClick={() => actions.onOpenPath(entry.superseded_by_path!)}>Open the current one</Button>}>
          {`Superseded on ${memoryDate(entry.updated_at, new Date(), false)} by ${entry.superseded_by_path ?? ''}. Your Assistant no longer loads it.`}
        </Callout>
      )}
      {entry.state === 'retired' && (
        <Callout tone="neutral">
          {entry.retired_why === 'removed'
            ? `Retired on ${memoryDate(entry.updated_at, new Date(), false)}: you removed it.`
            : entry.retired_why === 'expired'
              ? `Retired on ${memoryDate(entry.updated_at, new Date(), false)}: its end date passed. Your Assistant no longer loads it.`
              : `Retired on ${memoryDate(entry.updated_at, new Date(), false)}. Your Assistant no longer loads it.`}
        </Callout>
      )}
      <div className="flex flex-col gap-1">
        <PathHeading entry={entry} heading={heading} showBadges={changed !== 'push' || entry.share !== 'shareable'} />
        <p className="text-ui-sm text-muted">{caption}</p>
        {phone && source && <Button variant="link" className="self-start text-ui-sm" onClick={() => actions.onOpen(source)}><ExternalLink />Open the source</Button>}
      </div>
      {editing ? (
        <EntryEditor
          initial={entry.body}
          changedByPush={changed === 'push'}
          phone={phone}
          onShowNew={actions.onShowNew}
          onCancel={() => {
            setEditing(false)
            requestAnimationFrame(() => editButton.current?.focus())
          }}
          onSave={async (body) => {
            await actions.onEdit(body)
            setEditing(false)
          }}
        />
      ) : (
        <>
          {!phone && (
            <div className="flex flex-wrap items-center gap-2">
              {canEdit && <Button ref={editButton} size="sm" variant="secondary" onClick={() => setEditing(true)}><Pencil />Edit</Button>}
              {hasHistory && <Button size="sm" variant="secondary" aria-label={historyLabel} onClick={actions.onHistory} data-history><History />{`History ${entry.version}`}</Button>}
              {source && <Button size="sm" variant="ghost" onClick={() => actions.onOpen(source)}>Open the source</Button>}
              {canForget && <Button size="sm" variant="ghost" className="ml-auto hover:text-state-failed" aria-label={forgetLabel} onClick={actions.onForget} data-forget><Trash2 />Forget</Button>}
            </div>
          )}
          {changed && (
            <p className="flex flex-wrap items-center gap-x-3 text-ui-sm text-text">
              Changed since you opened it.
              <Button variant="link" className="text-ui-sm" onClick={actions.onShowNew}>Show the new version</Button>
            </p>
          )}
          {changed !== 'push' && (
            <ShareControl
              key={`${entry.id}@${entry.version}`}
              entry={entry}
              workspace={workspace}
              lookups={lookups}
              preview={preview && !changed}
              readOnly={readOnly || !current || entry.kind === 'rule'}
              onShare={actions.onShare}
            />
          )}
          <div className="border-t border-seam pt-4">
            <Markdown text={entry.body} overrides={bodyOverrides} />
          </div>
          <HeaderFields entry={entry} workspace={workspace} />
          {phone && (canEdit || hasHistory || canForget) && (
            <div role="toolbar" aria-label="Entry actions" className="fixed inset-x-0 z-10 flex border-t border-seam bg-chrome px-2" style={aboveTabBar}>
              {canEdit && <Button ref={editButton} variant="ghost" className={barButton} onClick={() => setEditing(true)}><Pencil />Edit</Button>}
              {hasHistory && <Button variant="ghost" className={barButton} aria-label={historyLabel} onClick={actions.onHistory} data-history><History />History</Button>}
              {canForget && <Button variant="ghost" className={barButton} aria-label={forgetLabel} onClick={actions.onForget} data-forget><Trash2 />Forget</Button>}
            </div>
          )}
        </>
      )}
    </article>
  )
}
