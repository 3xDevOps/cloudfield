import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { ArrowUpRight, ChevronDown, Pencil, Pin, PinOff, Trash2 } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { FailureCallout } from '@/components/ui/failure-callout'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { RelativeTime } from '@/components/ui/relative-time'
import { Skeleton } from '@/components/ui/skeleton'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { MemoryItem, MemoryPinResult, MemoryShowResult } from '@/lib/types'
import { cn } from '@/lib/utils'
import { connections } from '@/routes/memory/connections'
import { kindLabel, mayChange, mayPinForSelf, pinBudget, pinCost, sourceWords, superseded } from '@/routes/memory/model'
import { kindIcons, PRTag, useName } from '@/routes/memory/row'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'

/** Bytes each pin budget holds now, from the brief's pins. */
export type PinsUsed = { workspace: number; member: number }

const relatedStep = 8
/** Split-button halves change fill on press and do not scale. */
const unpressed = 'pointer-fine:active:not-aria-disabled:scale-none active:not-aria-disabled:bg-hover'

function Fact({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className="contents">
      <dt className="text-ui-sm text-muted">{term}</dt>
      <dd className="min-w-0 text-ui-sm break-words text-text">{children}</dd>
    </div>
  )
}

function Section({ title, count, children }: { title: string; count?: number; children: ReactNode }) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-1.5">
      <h4 className="flex items-baseline gap-1.5 text-ui font-medium text-text">
        {title}
        {count !== undefined && <span className="text-ui-sm font-normal text-muted tabular-nums">{count}</span>}
      </h4>
      {children}
    </section>
  )
}

/** What the note does for new sessions' briefs, and what a pin would cost. */
function InBriefs({ item, used }: { item: MemoryItem; used?: PinsUsed }) {
  const who = useName(item.pinned_by, item.pinned_by_name, 'a member')
  const [value, line] = superseded(item)
    ? ['Not in briefs', 'Listed under Superseded']
    : !item.pinned_at
      ? ['Searchable only', used
          ? `Pinning uses ${pinCost(item.title)} of ${(pinBudget[item.scope] - used[item.scope]).toLocaleString()} bytes left`
          : `Pinning uses ${pinCost(item.title)} bytes`]
      : item.scope === 'member'
        ? [who === 'you' ? "Your new sessions' briefs" : `${who}'s new sessions' briefs`, `Pinned for ${who}`]
        : ["Every new session's brief", `Pinned by ${who}`]
  return (
    <>
      <span className="block">{value}</span>
      <span className="block text-muted">{line}</span>
    </>
  )
}

/** Pin for every new session, with Pin for me only beside it; a member note pins for its member alone. */
function PinButtons({ item, self, busy, onPin }: {
  item: MemoryItem
  self: boolean
  busy: boolean
  onPin: (scope?: 'member') => void
}) {
  if (item.scope !== 'workspace') return self ? <Button variant="secondary" size="sm" busy={busy} onClick={() => onPin('member')}><Pin />Pin for me only</Button> : null
  if (!self) return <Button variant="secondary" size="sm" busy={busy} onClick={() => onPin()}><Pin />Pin</Button>
  return (
    <div role="group" aria-label="Pin" className="flex">
      <Button variant="secondary" size="sm" busy={busy} className={cn('rounded-r-xs', unpressed)} onClick={() => onPin()}><Pin />Pin</Button>
      <Menu>
        <MenuTrigger asChild>
          <Button variant="secondary" size="icon" label="More ways to pin" disabled={busy} className={cn('ml-px size-7 rounded-l-xs coarse:size-11', unpressed)}><ChevronDown className="size-3" /></Button>
        </MenuTrigger>
        <MenuContent align="end">
          <MenuItem icon={<Pin />} onSelect={() => onPin()}>Pin for every new session</MenuItem>
          <MenuItem icon={<Pin />} onSelect={() => onPin('member')}>Pin for me only</MenuItem>
        </MenuContent>
      </Menu>
    </div>
  )
}

type Load = { kind: 'loading' } | { kind: 'ready'; result: MemoryShowResult } | { kind: 'failed'; message: string }

/**
 * memory.show for one note, as the side panel draws it: its tags, title and
 * text, the actions a member who may change it gets, its facts, where it
 * came from, its history and related notes. Replace and Remove go to the page.
 */
export function NoteDetail({ workspaceID, id, client, canWrite, agents, items, used, focus = false, onOpen, onChanged, onReplace, onRemove }: {
  workspaceID: string
  id: string
  client: Api
  canWrite: boolean
  agents: Record<string, string>
  /** The notes the page holds, for Related. */
  items: MemoryItem[]
  used?: PinsUsed
  /** Move focus to the note's title once it loads, as a dialog would; the side panel does not take it by itself. */
  focus?: boolean
  onOpen: (id: string) => void
  onChanged: () => void
  onReplace: (item: MemoryItem) => void
  onRemove: (item: MemoryItem) => void
}) {
  const [load, setLoad] = useState<Load>({ kind: 'loading' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState<{ done: string; warnings: string[] } | null>(null)
  const [relatedShown, setRelatedShown] = useState(relatedStep)
  const request = useRef(0)
  const heading = useRef<HTMLHeadingElement>(null)
  const focused = useRef(!focus)
  const self = useSelf(workspaceID)
  const mergedInto = useStore((s) => s.mergedInto)
  const reach = useStore((s) => s.reachChanges)
  const runTitle = useStore((s) => (load.kind === 'ready' && load.result.item.run_id ? s.runs[load.result.item.run_id]?.title : undefined))
  const navigate = useStore((s) => s.navigate)
  const item = load.kind === 'ready' ? load.result.item : undefined
  const author = useName(item?.author_id, item?.author_name, 'an unknown member')
  const pinner = useName(item?.pinned_by, item?.pinned_by_name, 'a member')
  const selfName = useStore((s) => s.info?.member.display_name)
  const authorMember = useStore((s) => (item?.author_id ? s.members[mergedInto[item.author_id] ?? item.author_id] : undefined))

  const read = useCallback(async () => {
    const at = ++request.current
    setLoad({ kind: 'loading' })
    setError('')
    setNotice(null)
    setRelatedShown(relatedStep)
    try {
      const result = await client.memoryShow(workspaceID, id)
      if (at === request.current) setLoad({ kind: 'ready', result })
    } catch (err) {
      if (at === request.current) setLoad({ kind: 'failed', message: message(err) })
    }
  }, [client, workspaceID, id])

  useEffect(() => {
    void read()
  }, [read, reach])

  useEffect(() => () => {
    request.current++
  }, [])

  useEffect(() => {
    if (load.kind !== 'ready' || focused.current) return
    focused.current = true
    heading.current?.focus()
  }, [load.kind])

  const act = async (done: string, call: () => Promise<MemoryPinResult>) => {
    const at = request.current
    setBusy(true)
    setError('')
    setNotice(null)
    try {
      const { item: next, warnings } = await call()
      // Closed, or showing another note: the warning would be lost with this one.
      if (warnings?.length && at === request.current) setNotice({ done, warnings })
      else for (const warning of warnings ?? []) toast.warning(warning)
      setLoad((current) => (current.kind === 'ready' && current.result.item.id === next.id ? { kind: 'ready', result: { ...current.result, item: next } } : current))
      onChanged()
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }

  if (load.kind === 'loading') {
    return (
      <div role="status" aria-label="Loading the note" className="flex flex-col gap-3 p-4">
        <Skeleton className="h-4.5 w-20 rounded-chip" />
        <Skeleton className="h-2.5 w-3/5 rounded-full" />
        <Skeleton className="h-2.5 w-2/5 rounded-full" />
        {[0, 1, 2, 3].map((n) => <Skeleton key={n} className="h-2.5 w-full rounded-full" />)}
      </div>
    )
  }
  if (load.kind === 'failed') return <div className="p-4"><FailureCallout error={load.message} onRetry={() => void read()} /></div>

  const note = load.result.item
  const KindIcon = kindIcons[note.kind]
  const body = note.body.startsWith(`${note.title}\n`) ? note.body.slice(note.title.length + 1) : note.body
  // The server orders the chain by replacement; this note follows the last note it replaced.
  const others = load.result.chain ?? []
  const at = others.reduce((last, other, i) => (other.superseded_by === note.id ? i + 1 : last), 0)
  const chain = [...others.slice(0, at), note, ...others.slice(at)]
  const related = connections(note, items)
  const writable = canWrite && mayChange(note, self, mergedInto)
  const past = superseded(note)
  const pinFor = (scope?: 'member') => void act('Pinned', () => client.memoryPin(workspaceID, note.id, scope))

  return (
    <article aria-labelledby={`note-${note.id}`} className="flex min-w-0 flex-col gap-4 p-4">
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap gap-1.5">
          <Badge><KindIcon aria-hidden />{kindLabel[note.kind]}</Badge>
          {note.pinned_at && <Badge><Pin aria-hidden className="fill-current" />{note.scope === 'member' ? `Pinned for ${pinner}` : 'Pinned'}</Badge>}
          {past && <Badge>Superseded</Badge>}
        </div>
        <h3 ref={heading} id={`note-${note.id}`} tabIndex={-1} className="text-title break-words whitespace-pre-wrap text-text outline-none">{note.title}</h3>
        {note.body !== note.title && <p className="text-prose break-words whitespace-pre-wrap text-text">{body}</p>}
      </div>
      {writable && (
        <div className="flex flex-wrap items-center gap-2">
          {note.pinned_at
            ? <Button variant="secondary" size="sm" busy={busy} onClick={() => void act('Unpinned', () => client.memoryUnpin(workspaceID, note.id))}><PinOff />Unpin</Button>
            : !past && <PinButtons item={note} self={mayPinForSelf(note, self, mergedInto)} busy={busy} onPin={pinFor} />}
          {!past && <Button variant="secondary" size="sm" disabled={busy} onClick={() => onReplace(note)}><Pencil />Replace…</Button>}
          <Button variant="ghost" size="sm" className="ml-auto hover:not-aria-disabled:text-state-failed" disabled={busy} onClick={() => onRemove(note)}><Trash2 />Remove</Button>
        </div>
      )}
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      {notice && <Callout tone="warning" role="status" title={notice.done}>{notice.warnings.map((warning, n) => <p key={n}>{warning}</p>)}</Callout>}
      <dl aria-label="Facts" className="grid min-w-0 grid-cols-[5.5rem_minmax(0,1fr)] gap-x-3 gap-y-2.5 border-t border-seam pt-4">
        <Fact term="In briefs"><InBriefs item={note} used={used} /></Fact>
        <Fact term="Author">
          <span className="inline-flex max-w-full min-w-0 items-center gap-1.5">
            <Avatar name={author === 'you' ? selfName ?? 'You' : author} member={authorMember} />
            <span className="truncate">{author === 'you' ? 'You' : author}</span>
          </span>
        </Fact>
        {note.commit && <Fact term="Commit"><Code>{note.commit.slice(0, 12)}</Code></Fact>}
        {note.pr_url && (
          <Fact term="Pull request">
            <a href={note.pr_url} target="_blank" rel="noreferrer" className="text-accent hover:underline">
              {note.pr_number ? `PR #${note.pr_number}` : 'Pull request'}{note.pr_state && ` (${note.pr_state})`}
            </a>
          </Fact>
        )}
        {note.files?.length ? (
          <Fact term="Files">
            <ul className="flex min-w-0 flex-col items-start gap-1">{note.files.map((file) => <li key={file} className="max-w-full"><Code className="block truncate">{file}</Code></li>)}</ul>
          </Fact>
        ) : null}
        {note.source_ref && <Fact term={note.source === 'answer' ? 'Question' : 'Report'}><Code>{note.source_ref}</Code></Fact>}
        <Fact term="Written"><RelativeTime at={note.created_at} /></Fact>
        {note.pinned_at && <Fact term="Pinned"><RelativeTime at={note.pinned_at} /></Fact>}
        {note.superseded_by && (
          <Fact term="Superseded by">
            <Button variant="link" size="sm" onClick={() => onOpen(note.superseded_by!)}>{note.superseded_by}</Button>
          </Fact>
        )}
        <Fact term="ID">
          <span className="inline-flex min-w-0 items-center gap-1">
            <Code className="truncate">{note.id}</Code>
            <CopyButton text={note.id} label="Copy note ID" className="-my-1 coarse:-my-3" />
          </span>
        </Fact>
      </dl>
      <Section title="Where it came from">
        {note.run_id ? (
          <Button variant="secondary" className="h-auto justify-start gap-2.5 px-3 py-2 text-left" onClick={() => navigate('run', { runId: note.run_id! })}>
            {note.harness ? <AgentGlyph agent={note.harness} colored className="size-3.5" /> : null}
            <span className="flex min-w-0 flex-1 flex-col">
              <span className="truncate">{runTitle || 'Open session'}</span>
              <span className="truncate text-ui-sm font-normal text-muted">{sourceWords(note, author, agents)}</span>
            </span>
            <ArrowUpRight className="text-icon-faint" />
          </Button>
        ) : <p className="text-ui-sm text-muted">{sourceWords(note, author, agents)}</p>}
        <div className="flex flex-wrap gap-1.5"><PRTag item={note} /></div>
      </Section>
      {chain.length > 1 && (
        <Section title="History" count={chain.length}>
          <ol aria-label="Supersede chain" className="flex min-w-0 flex-col">
            {chain.map((other) => (
              <li key={other.id} className="flex min-w-0 items-center gap-2 py-1">
                {other.id === note.id
                  ? <span aria-current="true" className="min-w-0 truncate text-ui font-medium text-text">{other.title}</span>
                  : <Button variant="quiet" className={cn('block min-w-0 shrink truncate', superseded(other) && 'line-through')} onClick={() => onOpen(other.id)}>{other.title}</Button>}
                <RelativeTime at={other.created_at} compact className="ml-auto shrink-0 text-ui-sm text-icon-faint tabular-nums" />
              </li>
            ))}
          </ol>
        </Section>
      )}
      {related.length > 0 && (
        <Section title="Related" count={related.length}>
          <ul aria-label="Related notes" className="flex min-w-0 flex-col">
            {related.slice(0, relatedShown).map(({ item: other, reason }) => {
              const Icon = kindIcons[other.kind]
              return (
                <li key={other.id} className="flex min-w-0 items-center gap-2 py-1">
                  <Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
                  <Button variant="quiet" className="block min-w-0 flex-1 truncate text-left" onClick={() => onOpen(other.id)}>{other.title}</Button>
                  <span className="max-w-[45%] shrink-0 truncate text-ui-sm text-icon-faint">{reason}</span>
                </li>
              )
            })}
          </ul>
          {related.length > relatedShown && (
            <Button variant="quiet" size="sm" className="self-start" onClick={() => setRelatedShown(relatedShown + relatedStep)}>{`Show more (${related.length - relatedShown} left)`}</Button>
          )}
        </Section>
      )}
    </article>
  )
}
