import { useCallback, useEffect, useRef, useState } from 'react'
import { openSearchPanel } from '@codemirror/search'
import type { EditorView } from '@codemirror/view'
import { ArrowLeft, Search, X } from '@/components/icons'
import { ErrorBoundary } from '@/components/lazy-chunk'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Confirm } from '@/components/confirm'
import { ApiError, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { cn } from '@/lib/utils'
import { Compare } from '@/routes/files/compare'
import { DiffDocument } from '@/routes/files/document'
import { useFileOps } from '@/routes/files/ops'
import type { FileTarget } from '@/routes/files/paths'
import { isBaseBranch, type SelectFile, type Selection, sourceKey, tildePath } from '@/routes/files/sources'
import { FileView } from '@/routes/files/viewers/file-view'
import { ViewerSlot } from '@/routes/files/viewers/parts'
import { useHold, viewerFor } from '@/routes/files/viewers/registry'
import { useStore } from '@/store'
import { followKey, type FileDocumentState } from '@/store/files'
import { useHeaderPrimary } from '@/store/hooks'

export type ViewerMode = 'file' | 'diff'

export function FileEditor({
  selection,
  tabs,
  mode,
  onMode,
  onSelect,
  onClose,
  onBrowse,
  reveal,
  shown = true,
  client,
  epoch,
}: {
  selection: Selection
  tabs: Selection[]
  mode: ViewerMode
  onMode: (mode: ViewerMode) => void
  onSelect: SelectFile
  onClose: (selection: Selection) => void
  onBrowse?: () => void
  reveal?: FileTarget | null
  /** False while the editor stays mounted behind another view. */
  shown?: boolean
  client: Api
  epoch: number
}) {
  const key = sourceKey(selection, selection.path)
  const identityEpoch = useStore((s) => s.identityEpoch)
  useHeaderPrimary(shown)
  const stored = useStore((s) => s.documents[key])
  // A file is reread whenever its run's checkout changes, a save included.
  // What was read before stays up meanwhile, so the editor is not rebuilt
  // under the reader.
  const read = useRef<{ key: string; document: FileDocumentState } | null>(null)
  if (stored && !stored.loading && !stored.error) read.current = { key, document: stored }
  const previous = read.current?.key === key ? read.current.document : undefined
  const document = !stored || stored.loading ? previous ?? stored : stored
  const draft = useStore((s) => s.drafts[key])
  const drafts = useStore((s) => s.drafts)
  const setDocument = useStore((s) => s.setDocument)
  const setDraft = useStore((s) => s.setDraft)
  const markDraftSaved = useStore((s) => s.markDraftSaved)
  const markDraftError = useStore((s) => s.markDraftError)
  const clearDraft = useStore((s) => s.clearDraft)
  const updateDraft = useStore((s) => s.updateDraft)
  const handleDraftChange = useCallback((content: string) => updateDraft(key, content), [key, updateDraft])
  const [committing, setCommitting] = useState(false)
  const [comparing, setComparing] = useState<string | null>(null)
  const [loadingTheirs, setLoadingTheirs] = useState(false)
  const [editorView, setEditorView] = useState<EditorView | null>(null)
  const [slot, setSlot] = useState<HTMLElement | null>(null)
  const tabList = useRef<HTMLDivElement>(null)
  useEffect(() => {
    tabList.current?.querySelector('[data-state="active"]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [key])
  const request = useRef<Record<string, number>>({})
  const documentPresent = Boolean(stored)
  const documentLoading = stored?.loading ?? false
  const selectedWorkspaceID = selection.kind === 'workspace' ? selection.workspaceID : undefined
  const selectedRunID = selection.kind === 'workspace' ? selection.runID : undefined
  const viewer = viewerFor(selection.path)
  const ops = useFileOps(selection, client)
  const hold = useHold(ops, selection.path, documentPresent)
  useEffect(() => {
    if (mode !== 'file' || documentLoading || viewer.bytes || hold.held || hold.waiting) return
    if (documentPresent) return
    const requestID = (request.current[key] ?? 0) + 1
    request.current[key] = requestID
    const current = selection
    const requestEpoch = identityEpoch
    const blank = { content: '', truncated: false, binary: false, size: 0, revision: '', writable: false }
    // A draft started during a reread is still based on what was read before.
    setDocument(key, { ...(read.current?.key === key ? read.current.document : blank), loading: true, error: undefined })
    const pending = useStore.getState().documents[key]
    const stale = () =>
      request.current[key] !== requestID ||
      useStore.getState().identityEpoch !== requestEpoch ||
      useStore.getState().documents[key] !== pending
    const promise = current.kind === 'home'
      ? client.homeRead(current.path)
      : client.filesRead({ workspace_id: current.workspaceID, ...(current.runID ? { run_id: current.runID } : {}), ...(current.repo ? { repo: current.repo } : {}), path: current.path })
    void promise
      .then((result) => {
        if (stale()) return
        setDocument(key, { ...result, loading: false, error: undefined })
      })
      .catch((err) => {
        if (stale()) return
        setDocument(key, { ...blank, loading: false, error: message(err) })
      })
  }, [client, documentLoading, documentPresent, epoch, hold.held, hold.waiting, identityEpoch, key, mode, selectedRunID, selectedWorkspaceID, selection.kind, selection.path, setDocument, viewer.bytes])

  const save = async () => {
    const currentState = useStore.getState()
    const currentDocument = currentState.documents[key]
    const currentDraft = currentState.drafts[key]
    if (!currentDocument || currentDocument.loading || currentDocument.binary || currentDocument.truncated || !currentDocument.writable || !currentDraft || currentDraft.saving || currentDraft.content === currentDraft.baseContent) return false
    const captured = currentDraft.content
    const revision = currentDraft.baseRevision
    const epochAtStart = currentState.identityEpoch
    const movesAtStart = currentState.pathMoves.length
    // A file can be renamed, moved or deleted while its save is in flight.
    const landed = () => followKey(useStore.getState().pathMoves.slice(movesAtStart), key)
    setDraft(key, { ...currentDraft, content: captured, saving: true, error: undefined, conflict: false })
    try {
      const result = selection.kind === 'home'
        ? await client.homeWrite({ path: selection.path, content: captured, revision })
        : await client.filesWrite({ workspace_id: selection.workspaceID, ...(selection.runID ? { run_id: selection.runID } : {}), ...(selection.repo ? { repo: selection.repo } : {}), path: selection.path, content: captured, revision })
      const savedAt = landed()
      if (useStore.getState().identityEpoch !== epochAtStart || savedAt === null) return false
      markDraftSaved(savedAt, captured, result)
      return true
    } catch (err) {
      const failedAt = landed()
      if (useStore.getState().identityEpoch !== epochAtStart || failedAt === null) return false
      const detail = message(err)
      const conflict = (err instanceof ApiError && err.status === 409) || /conflict|stale|revision/i.test(detail)
      markDraftError(failedAt, detail, conflict)
      // The newer file is read again, beside the draft, for Compare and Load theirs.
      if (conflict) useStore.getState().invalidateDocument(failedAt)
      return false
    }
  }

  const base = isBaseBranch(selection)
  const branch = base ? (selection.branch ?? 'branch') : ''
  const text = Boolean(document && !document.loading && !document.error && !document.binary && !document.truncated)
  const canEdit = text && document!.writable
  const unsaved = Boolean(draft && draft.content !== draft.baseContent)
  // What the server holds now. A draft based on another revision would overwrite it.
  const theirs = stored && !stored.loading && !stored.error && !stored.binary && !stored.truncated ? stored : undefined
  const changedOnDisk = Boolean(draft && unsaved && !draft.saving && (draft.conflict || (theirs && theirs.revision !== draft.baseRevision)))
  const error = draft?.conflict ? document?.error : draft?.error ?? document?.error
  const canSave = canEdit && unsaved && !draft?.saving && !documentLoading && !changedOnDisk
  const primary = () => (base ? setCommitting(true) : void save())
  const keySave = () => {
    if (canSave) primary()
  }
  const keepMine = () => {
    const mine = useStore.getState().drafts[key]
    if (!theirs || !mine) return
    setComparing(null)
    setDraft(key, { content: mine.content, baseContent: theirs.content, baseRevision: theirs.revision, conflict: false, error: undefined })
    primary()
  }
  const runFile = selection.kind === 'workspace' && Boolean(selection.runID)
  const shownPath = (file: Selection) => (file.kind === 'home' ? tildePath(file.path) : file.path)
  const path = shownPath(selection)
  const folder = path.slice(0, path.lastIndexOf('/') + 1)

  return (
    <article className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-canvas">
      <header className="shrink-0 border-b border-seam">
        <div className="flex min-w-0 items-center gap-2 px-3 coarse:px-2">
          {onBrowse && (
            <Button variant="ghost" size="sm" onClick={onBrowse}>
              <ArrowLeft />
              Files
            </Button>
          )}
          <Tabs value={key} onValueChange={(value) => {
            const tab = tabs.find((item) => sourceKey(item, item.path) === value)
            if (tab) onSelect(tab, tab.path)
          }} className="min-w-0 flex-1">
            <TabsList ref={tabList} aria-label="Open files" className="overflow-x-auto [scrollbar-width:none]">
              {tabs.map((tab) => {
                const tabKey = sourceKey(tab, tab.path)
                const tabDraft = drafts[tabKey]
                const name = tab.path.split('/').at(-1) ?? tab.path
                return (
                  <TabsTrigger
                    key={tabKey}
                    value={tabKey}
                    title={`${shownPath(tab)} · ${tab.label}${tab.preview ? ' · preview: the next file opened takes this tab; double-click to keep it' : ''}`}
                    aria-keyshortcuts="Delete"
                    className={cn(tab.preview && 'italic')}
                    onKeyDown={(event) => {
                      if (event.key === 'Delete') onClose(tab)
                    }}
                    onAuxClick={(event) => {
                      if (event.button === 1) onClose(tab)
                    }}
                    onDoubleClick={() => useStore.getState().pinFileTab(tabKey)}
                  >
                    {name}
                    {tabDraft && (tabDraft.content !== tabDraft.baseContent || tabDraft.saving) && (
                      <span role="img" aria-label="Unsaved changes" className="size-1.5 rounded-full bg-text" />
                    )}
                    <span
                      aria-hidden
                      title={`Close ${shownPath(tab)}`}
                      className="-mr-1 grid size-6 place-items-center rounded-control text-muted hover:bg-hover hover:text-text coarse:size-11"
                      onMouseDown={(event) => {
                        event.preventDefault()
                        event.stopPropagation()
                      }}
                      onClick={(event) => {
                        event.stopPropagation()
                        onClose(tab)
                      }}
                    >
                      <X />
                    </span>
                  </TabsTrigger>
                )
              })}
            </TabsList>
          </Tabs>
        </div>
        <div className="flex min-h-8 min-w-0 flex-wrap items-center justify-end gap-x-1 gap-y-1 px-3 py-0.5 coarse:min-h-11 coarse:px-2">
          <p title={path} className="mr-1 min-w-16 flex-1 truncate text-left font-code text-ui-sm text-muted [direction:rtl]">
            <span dir="ltr">{folder}<span className="text-text">{path.slice(folder.length)}</span></span>
          </p>
          <div ref={setSlot} className="contents" />
          {runFile && (
            <Tabs value={mode} onValueChange={(value) => onMode(value as ViewerMode)}>
              <TabsList look="segmented" aria-label="File view">
                <TabsTrigger value="file">File</TabsTrigger>
                <TabsTrigger value="diff">Changes vs base</TabsTrigger>
              </TabsList>
            </Tabs>
          )}
          {editorView && (
            <Button variant="ghost" size="icon-sm" label="Find and replace" hint="Find and replace (Ctrl/Cmd-F)" onClick={() => openSearchPanel(editorView)}>
              <Search />
            </Button>
          )}
          {text && !canEdit && <Badge title="You can read this file but not change it.">Read-only</Badge>}
          {canEdit && (unsaved || draft?.saving) && !changedOnDisk && (
            <Button size="sm" disabled={!canSave} onClick={primary}>
              {draft?.saving ? (base ? 'Committing…' : 'Saving…') : base ? `Commit to ${branch}…` : 'Save'}
            </Button>
          )}
        </div>
      </header>
      {changedOnDisk && (
        <Callout
          tone="needs-you"
          role="status"
          className="m-2"
          title="This file changed on disk."
          actions={(
            <>
              <Button size="sm" variant="secondary" disabled={!theirs} aria-pressed={comparing === key} onClick={() => setComparing(comparing === key ? null : key)}>Compare</Button>
              <Button size="sm" variant="secondary" disabled={!theirs} onClick={keepMine}>Keep mine</Button>
              <Button size="sm" variant="ghost" disabled={!theirs} onClick={() => setLoadingTheirs(true)}>Load theirs</Button>
            </>
          )}
        >
          {draft?.conflict && <span className="text-ui-sm text-muted">{draft.error}</span>}
        </Callout>
      )}
      {error && <Callout tone="failed" role="alert" className="m-2">{error}</Callout>}
      <ViewerSlot value={slot}>
        {mode === 'diff' && runFile && selection.kind === 'workspace'
          ? <DiffDocument client={client} selection={selection} epoch={epoch} />
          : changedOnDisk && comparing === key && theirs
            ? <Compare mine={draft!.content} theirs={theirs.content} onChange={handleDraftChange} />
            : !document?.error && (
              <ErrorBoundary key={key}>
                <FileView
                  selection={selection}
                  ops={ops}
                  document={document}
                  draft={draft}
                  canEdit={canEdit}
                  reveal={reveal}
                  hold={hold}
                  onChange={handleDraftChange}
                  onSave={keySave}
                  onOpen={(path) => onSelect(selection, path)}
                  onEditor={setEditorView}
                />
              </ErrorBoundary>
            )}
      </ViewerSlot>
      {committing && (
        <CommitDialog
          branch={branch}
          path={selection.path}
          onClose={() => setCommitting(false)}
          error={draft?.error}
          onCommit={async () => {
            if (await save()) setCommitting(false)
          }}
        />
      )}
      {loadingTheirs && (
        <Confirm
          title="Load the file on disk?"
          description={<>Your unsaved edits to <span className="font-code text-text">{path}</span> are discarded.</>}
          action="Load theirs"
          onConfirm={async () => {
            setComparing(null)
            clearDraft(key)
          }}
          onClose={() => setLoadingTheirs(false)}
        />
      )}
    </article>
  )
}

function CommitDialog({ branch, path, error, onClose, onCommit }: { branch: string; path: string; error?: string; onClose: () => void; onCommit: () => Promise<void> }) {
  const [busy, setBusy] = useState(false)
  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Commit to {branch}</DialogTitle>
          <DialogDescription>
            Commit creates a workspace commit on {branch} with your change to <span className="font-code text-text">{path}</span>; it does not push upstream.
          </DialogDescription>
        </DialogHeader>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <DialogFooter>
          <Button variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
          <Button
            disabled={busy}
            onClick={() => {
              setBusy(true)
              void onCommit().finally(() => setBusy(false))
            }}
          >
            {busy ? 'Committing…' : 'Commit'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
