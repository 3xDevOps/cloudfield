import { type ReactNode, useCallback, useEffect, useId, useRef, useState } from 'react'
import { useAssistantAllowed } from '@/components/assistant/button'
import { PeerSuggestion, WithShareSuggestions } from '@/components/assistant/peer-suggestion'
import { Brain, ChevronLeft, CircleHelp } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import { type Api, ApiError } from '@/lib/api'
import { peerPreviewMethod } from '@/lib/api-peer-preview'
import { useIsMobile } from '@/lib/breakpoints'
import { errorSentence } from '@/lib/format'
import { redirectRoute } from '@/lib/url-state'
import { useDelayed, useMediaQuery } from '@/lib/hooks'
import type { MemoryEntry, MemoryListResult, MemoryVersion } from '@/lib/memory-types'
import { cn } from '@/lib/utils'
import { EntryEditor, MemoryDocument } from '@/routes/settings/memory-document'
import { EntryList, FolderHeader, nameOf } from '@/routes/settings/memory-entries'
import { type Folder, FolderColumn, folderOf, FolderStrip, listEntries, memoryFolders, PhoneFolderList, quarantinedKey, reviewKey } from '@/routes/settings/memory-folders'
import { ForgetDialog, type ForgetTarget } from '@/routes/settings/memory-forget'
import { EntryHistory } from '@/routes/settings/memory-history'
import { filesKey, MemoryFilesRow, MemoryFilesSection } from '@/routes/settings/memory-folder'
import { PortableSection } from '@/routes/settings/memory-portable'
import { QuarantinedList, ReviewList } from '@/routes/settings/memory-review'
import { MemorySearchBox, SearchResults } from '@/routes/settings/memory-search'
import { TryAgain } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useAssistantActions, useCapability } from '@/store/hooks'

export const memorySwitchLabel = 'Use my memory in the Assistant'

/** What `entry` in the address names: a list (folder, `:quarantined`, `:review`), an entry's path, with `@` for its History and `@n` for one version, or an entry's id, such as a saved preference's from an older link. */
export type Address = { list?: string; path?: string; history?: boolean; version?: number; id?: string }

export function parseAddress(entry: string | undefined): Address {
  if (!entry) return {}
  if (entry.startsWith(':') || entry.endsWith('/')) return { list: entry }
  if (!entry.includes('/')) return { id: entry }
  const at = entry.lastIndexOf('@')
  if (at < 0) return { list: folderOf(entry), path: entry }
  const path = entry.slice(0, at)
  const version = Number(entry.slice(at + 1))
  return { list: folderOf(path), path, history: true, ...(version > 0 ? { version } : {}) }
}

type Load<T> = { kind: 'loading' } | { kind: 'ready'; value: T } | { kind: 'failed'; error: string; missing?: boolean }

function go(entry?: string) {
  useStore.getState().navigate('settings', { section: 'memory', ...(entry ? { entry } : {}) })
}

/** Focuses the first match once it is on screen, waiting up to ten frames for it to render. */
function focusSoon(selector: string, frames = 10) {
  requestAnimationFrame(() => {
    const target = document.querySelector<HTMLElement>(selector)
    if (target) target.focus()
    else if (frames > 1) focusSoon(selector, frames - 1)
  })
}

const listTitles: Record<string, string> = { [quarantinedKey]: 'Quarantined', [reviewKey]: 'Keep or remove' }

/** A superseded entry's successor path, and why a retired one ended, from the successor and the newest version. */
async function withEnd(client: Api, e: MemoryEntry): Promise<MemoryEntry> {
  if (e.state === 'superseded' && e.superseded_by) {
    const { entry: next } = await client.assistantMemoryRead({ id: e.superseded_by })
    return { ...e, superseded_by_path: next.path }
  }
  if (e.state === 'retired') {
    const { versions } = await client.assistantMemoryHistory({ id: e.id })
    const last = versions.reduce<MemoryVersion | undefined>((a, v) => (!a || v.version > a.version ? v : a), undefined)
    return { ...e, retired_why: last?.change === 'expire' ? 'expired' : last?.changed_by === 'person' ? 'removed' : undefined }
  }
  return e
}

/** Settings › Memory with the Assistant's memory on: folders, a folder's entries and the open entry as a document. */
export function MemoryBrowser({ client }: { client: Api }) {
  const phone = useIsMobile()
  const narrow = useMediaQuery('(max-width: 1279px)')
  const assistantAllowed = useAssistantAllowed()
  const status = useStore((s) => s.assistantStatus)
  const assistantOn = assistantAllowed && status?.use_assistant !== false
  const workspaces = useStore((s) => s.workspaces)
  const cap = useCapability()
  const features = useStore((s) => s.info?.features)
  const team = features?.includes('assistant-team') === true
  const selected = useStore((s) => team ? s.workspaces[s.activeWorkspace] : undefined)
  const live = useStore((s) => s.hydrated && s.identityKey !== null && s.staleSince === null)
  const preview = features?.includes('assistant-memory-peer-preview') === true && live && cap.hasMethod(peerPreviewMethod) &&
    status?.preferences_enabled !== false && !status?.temporary
  const lookups = team || cap.hasMethod('lookup.ask')
  const portable = cap.hasMethod('member.export')
  const asFiles = useAssistantActions()
  const entryParam = useStore((s) => (s.route.name === 'settings' ? s.route.params.entry : undefined))
  const address = parseAddress(entryParam)

  const [tick, setTick] = useState(0)
  const reload = useCallback(() => setTick((n) => n + 1), [])
  const [overview, setOverview] = useState<Load<MemoryListResult>>({ kind: 'loading' })
  const [listed, setListed] = useState<{ key: string; entries?: MemoryEntry[]; error?: string } | null>(null)
  const [doc, setDoc] = useState<Load<MemoryEntry>>({ kind: 'loading' })
  // The entry opened from a list: its id, and the list it was opened from, since a path names only its active entry.
  const [opened, setOpened] = useState<{ id: string; path: string; from?: string } | null>(null)
  const [shownVersion, setShownVersion] = useState<{ id: string; version: number } | null>(null)
  const [pushedFrom, setPushedFrom] = useState<{ id: string; version: number } | null>(null)
  const [searchRevision, setSearchRevision] = useState(0)
  const [editing, setEditing] = useState(false)
  const [adding, setAdding] = useState(false)
  const [enabled, setEnabled] = useState<boolean | null>(null)
  const [switchError, setSwitchError] = useState<string | null>(null)
  const [forget, setForget] = useState<ForgetTarget | null>(null)
  const [forgot, setForgot] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const heading = useRef<HTMLHeadingElement>(null)
  const focusHeading = useRef(false)
  const pendingFocus = useRef<string | null>(null)
  // The pushed entry Review opens once the Quarantined list has loaded.
  const pendingOpen = useRef<string | null>(null)
  const skeleton = useDelayed(overview.kind === 'loading')
  const helpID = useId()

  const path = address.path
  const folders = memoryFolders(overview.kind === 'ready' ? overview.value : null)
  const firstFolder = folders.find((f) => f.folder !== 'rules/' && f.count > 0)?.folder ?? 'procedures/'
  const from = opened && opened.path === path ? opened.from : undefined
  const list = address.list === filesKey && !(phone && asFiles) ? undefined : address.list
  const listKey = from ?? list ?? (phone ? undefined : firstFolder)
  const folder: Folder | undefined = folders.find((f) => f.folder === listKey) ?? (listKey ? { folder: listKey, label: listTitles[listKey] ?? listKey, writer: '', Icon: Brain, edit: false, add: false, count: 0 } : undefined)

  useEffect(() => {
    let live = true
    client.assistantMemoryList().then(
      (value) => live && setOverview({ kind: 'ready', value }),
      (err: unknown) => live && setOverview({ kind: 'failed', error: errorSentence(err) }),
    )
    return () => {
      live = false
    }
  }, [client, tick])

  useEffect(() => {
    if (!assistantAllowed) return
    let live = true
    client.assistantSettings().then((s) => live && setEnabled(s.preferences_enabled !== false), (err: unknown) => live && setSwitchError(errorSentence(err)))
    return () => {
      live = false
    }
  }, [client, assistantAllowed])

  useEffect(() => {
    if (!listKey || listKey === 'rules/' || listKey === filesKey) return
    let live = true
    listEntries(client, listKey).then(
      (entries) => live && setListed({ key: listKey, entries }),
      (err: unknown) => live && setListed({ key: listKey, error: errorSentence(err) }),
    )
    return () => {
      live = false
    }
  }, [client, listKey, tick])

  const [linkError, setLinkError] = useState<{ error: string; missing: boolean } | null>(null)
  useEffect(() => {
    setLinkError(null)
    if (!address.id) return
    let live = true
    client.assistantMemoryRead({ id: address.id }).then(
      ({ entry: e }) => live && redirectRoute(useStore, { name: 'settings', params: e.rule_id ? { section: 'rules', entry: e.rule_id } : { section: 'memory', entry: e.path } }),
      (err: unknown) => live && setLinkError({ error: errorSentence(err), missing: err instanceof ApiError && err.status === 404 }),
    )
    return () => {
      live = false
    }
  }, [client, address.id])

  const byID = opened && opened.path === path ? opened.id : undefined
  useEffect(() => {
    if (!path) return
    let live = true
    setDoc((current) => (current.kind === 'ready' && current.value.path === path ? current : { kind: 'loading' }))
    client.assistantMemoryRead(byID ? { id: byID } : { path }).then(({ entry }) => withEnd(client, entry)).then(
      (entry) => {
        if (!live) return
        setDoc({ kind: 'ready', value: entry })
        setShownVersion((v) => (v?.id === entry.id ? v : { id: entry.id, version: entry.version }))
      },
      (err: unknown) => live && setDoc({ kind: 'failed', error: errorSentence(err), missing: err instanceof ApiError && err.status === 404 }),
    )
    return () => {
      live = false
    }
  }, [client, path, byID])

  useEffect(() => {
    if (doc.kind !== 'ready' || !focusHeading.current) return
    focusHeading.current = false
    heading.current?.focus()
  }, [doc])

  useEffect(() => {
    if (!pendingFocus.current || listed?.key !== listKey) return
    const target = pendingFocus.current
    pendingFocus.current = null
    focusSoon(target)
  }, [listed, listKey])

  useEffect(() => {
    setEditing(false)
    setAdding(false)
  }, [path, listKey])

  const entry = doc.kind === 'ready' && path && doc.value.path === path ? doc.value : undefined
  const listedHere = listed && listed.key === listKey ? listed : undefined
  const newer = entry && listedHere?.entries?.find((e) => e.id === entry.id && e.version > (shownVersion?.version ?? entry.version))
  const changedByPush = team && entry && pushedFrom?.id === entry.id && entry.version <= pushedFrom.version
  const folderCount = listedHere?.entries?.filter((e) => e.state === 'active').length ?? folder?.count
  const missing = doc.kind === 'failed' && doc.missing && path

  const open = (e: Pick<MemoryEntry, 'id' | 'path'>, list = listKey) => {
    setOpened({ id: e.id, path: e.path, from: list })
    focusHeading.current = true
    go(e.path)
  }

  useEffect(() => {
    const want = pendingOpen.current
    if (!want || listKey !== quarantinedKey || listed?.key !== quarantinedKey || !listed.entries) return
    pendingOpen.current = null
    const pushed = listed.entries.find((e) => e.path === want)
    if (pushed) open(pushed, quarantinedKey)
  }, [listed, listKey])

  const replace = (next: MemoryEntry) => {
    setDoc({ kind: 'ready', value: next })
    setShownVersion({ id: next.id, version: next.version })
    setOpened((current) => ({ id: next.id, path: next.path, from: current?.from }))
    reload()
  }

  const showNew = () => {
    if (!entry) return
    client.assistantMemoryRead({ id: entry.id }).then(({ entry: fresh }) => replace(fresh), (err: unknown) => setDoc({ kind: 'failed', error: errorSentence(err) }))
  }

  /** After a forget or a keep: the next row of the list, else the previous, else the list's heading. */
  const leave = (gone: MemoryEntry) => {
    const rows = listedHere?.entries?.filter((e) => e.state === gone.state) ?? []
    const at = rows.findIndex((e) => e.id === gone.id)
    const next = rows[at + 1] ?? rows[at - 1]
    pendingFocus.current = next ? `[data-entry="${next.id}"] button` : '[data-list-heading]'
    setOpened(null)
    reload()
    go(listKey)
  }

  const askForget = (e: MemoryEntry) => {
    const drop = e.state === 'quarantined'
    setForgot(null)
    setForget({
      path: e.path,
      verb: drop ? 'Drop' : 'Forget',
      preview: () => client.assistantMemoryForget({ id: e.id, expected_version: e.version, confirm: false }),
      confirm: async () => {
        if (drop) await client.assistantMemoryQuarantineDrop({ id: e.id, expected_version: e.version })
        else await client.assistantMemoryForget({ id: e.id, expected_version: e.version, confirm: true })
        setForgot(`Forgot ${e.path}.`)
        leave(e)
      },
    })
  }

  const setUse = async (next: boolean) => {
    setSwitchError(null)
    try {
      const settings = await client.assistantSettings({ preferences_enabled: next })
      setEnabled(settings.preferences_enabled !== false)
      const current = useStore.getState().assistantStatus
      if (current) useStore.getState().setAssistantStatus({ ...current, preferences_enabled: settings.preferences_enabled })
    } catch (err) {
      setSwitchError(errorSentence(err))
    }
  }

  const workspaceName = (e: MemoryEntry) => (e.workspace_id ? workspaces[e.workspace_id]?.name ?? e.workspace_id : '')

  const title = team ? 'Assistant memory' : 'Assistant memory · only you can read it.'
  const privacy = team
    ? 'Teammates’ Assistants can receive notes you share. Server operators can read the server database.'
    : 'Teammates and admins cannot read it. Server operators can read the server database.'
  const header = (
    <div className={cn('flex min-w-0 gap-x-3', phone ? 'flex-col' : 'min-h-11 items-center justify-between')}>
      {phone
        ? (
          <div className="flex min-w-0 flex-col gap-0.5 text-ui-sm text-muted">
            <p>{title}</p>
            <p>{privacy}</p>
          </div>
        )
        : (
          <p className="flex min-w-0 items-center gap-1 text-ui-sm text-muted">
            {title}
            <Button variant="ghost" size="icon-sm" label={privacy} className="text-muted"><CircleHelp /></Button>
          </p>
        )}
      {assistantAllowed && (
        <label id="memory-enabled" className={cn('flex min-h-11 shrink-0 cursor-pointer items-center gap-2 rounded-control px-2 text-ui text-text hover:bg-hover', phone && '-mx-2 justify-between')}>
          {memorySwitchLabel}
          <Switch checked={enabled !== false} disabled={enabled === null} aria-describedby={helpID} onCheckedChange={(checked) => void setUse(checked)} />
          <span id={helpID} className="sr-only">
            {enabled === false
              ? 'Off. Your Assistant does not read or write memory. Your rules still apply. This setting applies only while Use the Assistant (Settings → Assistant) is on.'
              : 'On. Your Assistant reads memory when it fits and writes what you ask it to keep. This setting applies only while Use the Assistant (Settings → Assistant) is on.'}
          </span>
        </label>
      )}
    </div>
  )

  const limits = overview.kind === 'ready' ? overview.value.limits : undefined
  const atLimit = limits && (limits.active >= limits.active_limit || limits.bytes >= limits.bytes_limit)
  const nearLimit = limits && !atLimit && (limits.active >= limits.active_limit * 0.9 || limits.bytes >= limits.bytes_limit * 0.9)
  const reviewLink = <Button variant="link" className="text-ui" onClick={() => go(reviewKey)}>Keep or remove</Button>
  const number = (n: number) => n.toLocaleString('en-US')
  const notices: ReactNode[] = [
    switchError && <Callout key="switch" tone="failed" role="alert">{switchError}</Callout>,
    (missing || linkError?.missing) && <Callout key="missing" tone="neutral">That entry does not exist. It may have been forgotten.</Callout>,
    linkError && !linkError.missing && <Callout key="link" tone="failed" role="alert">{linkError.error}</Callout>,
    enabled === false && <Callout key="off" tone="neutral">Memory is off. Your Assistant does not read or write memory. Your rules still apply. You can still read, edit and forget everything here.</Callout>,
    assistantOn && status?.temporary && <Callout key="temporary" tone="neutral">Your current conversation is temporary: your Assistant does not read or write memory in it until New conversation. Rules still apply.</Callout>,
    assistantAllowed && status?.use_assistant === false && <Callout key="assistant-off" tone="neutral">The Assistant is off. Everything here stays readable, and Edit and Forget work.</Callout>,
    atLimit && <Callout key="limit" tone="needs-you">{`${number(limits.active_limit)} of ${number(limits.active_limit)} entries. New entries are refused until you remove some. `}{reviewLink}</Callout>,
    nearLimit && <Callout key="limit" tone="neutral">{`${number(limits.active)} of ${number(limits.active_limit)} entries. At the limit your Assistant cannot write new ones. `}{reviewLink}</Callout>,
  ].filter(Boolean)

  if (overview.kind === 'failed') {
    return (
      <div className="flex min-w-0 flex-col gap-4">
        {header}
        <Callout tone="failed" role="alert" title="Couldn't read your memory" actions={<TryAgain onClick={reload} />}>{overview.error}</Callout>
      </div>
    )
  }

  const total = folders.reduce((n, f) => n + f.count, 0)
  const quarantined = overview.kind === 'ready' ? overview.value.limits?.quarantined ?? 0 : 0
  const review = overview.kind === 'ready' ? overview.value.review ?? 0 : 0
  const firstUse = overview.kind === 'ready' && total === 0 && quarantined === 0
  const onRules = () => useStore.getState().navigate('settings', { section: 'rules' })
  const folderProps = { folders, quarantined, review, selected: listKey ?? '', onSelect: (key: string) => go(key), onRules, onTeam: () => useStore.getState().navigate('memory') }
  const openPath = (next: string) => {
    setOpened(null)
    focusHeading.current = true
    go(next)
  }

  const newEntry = folder && adding && <NewEntry folder={folder} phone={phone} onCancel={() => setAdding(false)} onSave={async (name, body) => {
    const { entry: made } = await client.assistantMemoryEdit({ path: `${folder.folder}${name}.md`, body, expected_version: 0 })
    setAdding(false)
    reload()
    open(made)
  }} />

  const document = (() => {
    if (newEntry) return newEntry
    if (!path) {
      if (!firstUse) return null
      return (
        <EmptyState icon={<Brain />} title="Nothing remembered yet">
          {`Your Assistant writes here as you work: rules you say, decisions you make, lessons, and how you do things. ${assistantAllowed ? 'Say "remember that money is integer cents" in the Assistant, or add an entry in Procedures, Context or Private.' : 'Rules you add on the Rules page work without it.'}`}
        </EmptyState>
      )
    }
    if (doc.kind === 'failed') return doc.missing ? null : <Callout tone="failed" role="alert">{doc.error}</Callout>
    if (!entry) return <DocumentSkeleton />
    if (address.history) {
      return (
        <EntryHistory
          client={client}
          entry={entry}
          version={address.version}
          phone={phone}
          onVersion={(v) => go(`${entry.path}@${v}`)}
          onBack={() => {
            go(entry.path)
            focusSoon('[data-history]')
          }}
        />
      )
    }
    const scope = entry.workspace_id && workspaces[entry.workspace_id]
    return (
      <MemoryDocument
        entry={entry}
        folder={folders.find((f) => f.folder === folderOf(entry.path)) ?? folder!}
        phone={phone}
        assistantOn={assistantOn}
        workspace={workspaceName(entry)}
        lookups={lookups}
        preview={preview && !!scope && scope.role !== 'viewer' && !entry.unreached && enabled !== false}
        changed={changedByPush ? 'push' : newer && !editing ? 'list' : undefined}
        editing={editing}
        setEditing={setEditing}
        heading={heading}
        actions={{
          onEdit: async (body) => replace((await client.assistantMemoryEdit({ id: entry.id, body, expected_version: entry.version })).entry),
          onShare: async (share) => {
            const saved = await client.assistantMemoryShare({ id: entry.id, share, expected_version: entry.version })
            replace(saved.refresh ? { ...entry, share, version: saved.entry.version } : saved.entry)
          },
          onKeep: async () => {
            await client.assistantMemoryQuarantineKeep({ id: entry.id, expected_version: entry.version })
            leave(entry)
          },
          onHistory: () => go(`${entry.path}@${phone ? '' : entry.version}`),
          onForget: () => askForget(entry),
          onDrop: () => askForget(entry),
          onOpen: (route) => useStore.getState().navigate(route.name, route.params),
          onOpenPath: openPath,
          onShowNew: showNew,
        }}
      />
    )
  })()

  const listPane = (() => {
    if (query) {
      return <div className="p-3"><SearchResults key={searchRevision} client={client} query={query} onOpen={(e) => open(e)} /></div>
    }
    if (!folder) return null
    const rows = listedHere?.entries
    if (listedHere?.error) return <Callout tone="failed" role="alert" className="m-3">{listedHere.error}</Callout>
    if (listKey === quarantinedKey) {
      return rows ? <QuarantinedList entries={rows} count={limits?.quarantined ?? rows.length} max={limits?.quarantined_limit ?? 50} selected={entry?.id} onOpen={(e) => open(e)} /> : <EntriesSkeleton />
    }
    if (listKey === reviewKey) {
      return rows
        ? <ReviewList entries={rows} onOpen={(e) => open(e)} onReview={async (e, action) => {
          await client.assistantMemoryReview({ id: e.id, action, expected_version: e.version })
          reload()
        }} />
        : <EntriesSkeleton />
    }
    return (
      <>
        <FolderHeader folder={{ ...folder, count: folderCount ?? folder.count }} phone={phone} onNew={() => setAdding(true)} />
        {rows ? <EntryList folder={folder} phone={phone} entries={rows} selected={entry?.id} onOpen={(e) => open(e)} /> : <EntriesSkeleton />}
      </>
    )
  })()

  const forgetDialog = (
    <>
      <ForgetDialog target={forget} onClose={() => setForget(null)} onCancel={() => {
        setForget(null)
        focusSoon('[data-forget]')
      }} />
      <p role="status" className="sr-only">{forgot}</p>
    </>
  )
  const search = <MemorySearchBox onQuery={setQuery} />
  const suggestions = selected && assistantOn && enabled && !entryParam && !query && !adding && (
    <WithShareSuggestions workspaceID={selected.id} workspaceName={selected.name}>
      <PeerSuggestion workspaceID={selected.id} workspaceName={selected.name} onShared={reload} />
    </WithShareSuggestions>
  )
  const files = asFiles && <MemoryFilesSection client={client} phone={phone} onPushed={(items) => {
    reload()
    if (!team || !items.some((item) => item.outcome === 'edit')) return
    setSearchRevision((n) => n + 1)
    const edit = items.find((item) => item.outcome === 'edit' && item.path === path)
    if (edit?.id && edit.from_version) setPushedFrom({ id: edit.id, version: edit.from_version })
  }} onReview={(pushed) => {
    go(quarantinedKey)
    if (phone) return
    pendingOpen.current = pushed ?? null
    window.document.getElementById('memory-browser')?.scrollIntoView({ block: 'start' })
    focusSoon(`#memory-browser section[aria-label="${listTitles[quarantinedKey]}"]`)
  }} />

  if (phone) {
    const left = entry && !address.history ? entry.id : undefined
    const back = (label: string, to?: string) => (
      <Button variant="ghost" size="sm" className="-ml-2 self-start coarse:h-11" onClick={() => {
        go(to)
        if (left && to === listKey) focusSoon(`[data-entry="${left}"] button`)
      }}>
        <ChevronLeft />{label}
      </Button>
    )
    if (path && !query) {
      const backTo = address.history ? back(nameOf(path), path) : back(folder?.label ?? 'Memory', listKey)
      return (
        <div className="flex min-w-0 flex-1 flex-col gap-4">
          {backTo}
          {notices}
          {forgot && <p className="text-ui-sm text-muted">{forgot}</p>}
          {document}
          {forgetDialog}
        </div>
      )
    }
    if (listKey === filesKey && !query) {
      return (
        <div className="flex min-w-0 flex-col gap-3">
          {back('Memory')}
          {files}
        </div>
      )
    }
    if (listKey && !query) {
      return (
        <div className="flex min-w-0 flex-col gap-3">
          {back('Memory')}
          {listKey === quarantinedKey || listKey === reviewKey
            ? <h2 tabIndex={-1} className="text-title text-text outline-none">{folder?.label}</h2>
            : <h2 tabIndex={-1} data-list-heading className="text-title text-text outline-none">{`${folder?.label} · ${folderCount}`}</h2>}
          {forgot && <p className="text-ui-sm text-muted">{forgot}</p>}
          {newEntry || <div className="-mx-4 flex flex-col">{listPane}</div>}
          {forgetDialog}
        </div>
      )
    }
    return (
      <div className="flex min-w-0 flex-col gap-4">
        {header}
        {search}
        {suggestions}
        {notices}
        {query
          ? <SearchResults client={client} query={query} onOpen={(e) => open(e)} />
          : skeleton && overview.kind === 'loading' ? <FolderSkeleton /> : overview.kind === 'ready' && <div id="memory-browser"><PhoneFolderList {...folderProps} /></div>}
        {!query && firstUse && document}
        {!query && asFiles && <MemoryFilesRow onOpen={() => go(filesKey)} />}
        {portable && <PortableSection client={client} onImported={reload} />}
      </div>
    )
  }

  const historyOpen = address.history && entry
  return (
    <div className="flex min-w-0 flex-col gap-4">
      <div className="flex flex-col gap-3">
        {header}
        {search}
        {suggestions}
      </div>
      {notices}
      {forgot && <p className="text-ui-sm text-muted">{forgot}</p>}
      <div id="memory-browser" className={cn('h-[calc(100dvh-18rem)] min-h-[480px] min-w-0 overflow-hidden rounded-panel border border-seam', narrow ? 'flex flex-col' : 'grid grid-cols-[12.5rem_19rem_minmax(0,1fr)]')}>
        {narrow
          ? overview.kind === 'ready' && <FolderStrip {...folderProps} />
          : skeleton && overview.kind === 'loading' ? <FolderSkeleton /> : <FolderColumn {...folderProps} />}
        <div className={cn('min-h-0 min-w-0', narrow ? 'grid flex-1 grid-cols-[16.25rem_minmax(0,1fr)] lg:grid-cols-[18rem_minmax(0,1fr)]' : 'contents')}>
          {!historyOpen && <section aria-label={query ? 'Search' : folder?.label} tabIndex={-1} className="flex min-h-0 min-w-0 flex-col overflow-y-auto border-r border-seam outline-none">{listPane}</section>}
          <div className={cn('min-h-0 min-w-0 overflow-y-auto p-5', historyOpen && 'col-span-2')}>{document}</div>
        </div>
      </div>
      {files}
      {portable && <PortableSection client={client} onImported={reload} />}
      {forgetDialog}
    </div>
  )
}

function NewEntry({ folder, phone, onSave, onCancel }: { folder: Folder; phone: boolean; onSave: (name: string, body: string) => Promise<void>; onCancel: () => void }) {
  const [name, setName] = useState('')
  const id = useId()
  return (
    <EntryEditor
      initial=""
      phone={phone}
      onCancel={onCancel}
      onSave={(body) => onSave(name, body)}
      nameField={(
        <div className="flex flex-col gap-1">
          <label htmlFor={id} className="text-ui font-medium text-text">Name</label>
          <div className="flex min-w-0 items-center gap-1 font-code text-ui">
            <span className="text-muted">{folder.folder}</span>
            <Input id={id} value={name} maxLength={48} autoFocus className="font-code" onChange={(event) => setName(event.target.value)} />
            <span className="text-muted">.md</span>
          </div>
        </div>
      )}
    />
  )
}

function FolderSkeleton() {
  return (
    <div aria-hidden className="flex flex-col gap-1 p-2">
      {Array.from({ length: 9 }, (_, i) => <Skeleton key={i} className="h-7" />)}
    </div>
  )
}

function EntriesSkeleton() {
  return (
    <div aria-hidden className="flex flex-col gap-1 p-3">
      {Array.from({ length: 5 }, (_, i) => <Skeleton key={i} className="h-11" />)}
    </div>
  )
}

function DocumentSkeleton() {
  return (
    <div aria-hidden className="flex flex-col gap-2">
      <Skeleton className="h-6 w-1/2" />
      {[0, 1, 2].map((i) => <Skeleton key={i} className="h-4" />)}
    </div>
  )
}
