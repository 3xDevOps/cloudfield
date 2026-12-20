import { useCallback, useEffect, useRef, useState } from 'react'
import { openSearchPanel } from '@codemirror/search'
import type { EditorView } from '@codemirror/view'
import { ArrowLeft, Pencil, TextSearch, WrapText, X } from '@/components/icons'
import { ErrorBoundary } from '@/components/lazy-chunk'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FadeStrip } from '@/components/ui/fade-strip'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Confirm } from '@/components/confirm'
import { ApiError, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { formatKeys } from '@/lib/keybindings'
import { cn } from '@/lib/utils'
import { Compare } from '@/routes/files/compare'
import { DiffDocument } from '@/routes/files/document'
import { useFileOps } from '@/routes/files/ops'
import { wordWrap } from '@/routes/files/pane'
import type { FileTarget } from '@/routes/files/paths'
import { isBaseBranch, type SelectFile, type Selection, sourceKey, tildePath } from '@/routes/files/sources'
import { FileView } from '@/routes/files/viewers/file-view'
import { ViewerSlot } from '@/routes/files/viewers/parts'
import { previewAbove, useHold, viewerFor } from '@/routes/files/viewers/registry'
import { useStore } from '@/store'
import { followKey, type FileDocumentState } from '@/store/files'

export type ViewerMode = 'file' | 'diff'

// Small enough for the path, Save, Preview | Source | Changes and Find to share one row in a 320px panel.
const viewTab = 'px-1.5'

export function FileEditor({
  selection,
  tabs,
  mode,
  onMode,
  onSelect,
  onClose,
  onBrowse,
  reveal,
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
  client: Api
  epoch: number
}) {
  const key = sourceKey(selection, selection.path)
  const identityEpoch = useStore((s) => s.identityEpoch)
  const stored = useStore((s) => s.documents[key])
  const draft = useStore((s) => s.drafts[key])
  // A file is reread whenever its run's checkout changes, a save included.
  // What was read before stays up meanwhile, so the editor is not rebuilt
  // under the reader.
  const read = useRef<{ key: string; document: FileDocumentState } | null>(null)
  const settled = stored?.loading ? undefined : stored
  if (settled && !settled.error) read.current = { key, document: settled }
  const previous = read.current?.key === key ? read.current.document : undefined
  const latest = settled ?? previous ?? stored
  // What the server holds now. A draft based on another revision would overwrite it.
  const theirs = isText(settled) ? settled : undefined
  // Unsaved edits stay in the editor whatever a reread finds: a file deleted,
  // moved or no longer text leaves the draft its own base.
  const document: FileDocumentState | undefined = draft && latest && !latest.loading && !isText(latest)
    ? { content: draft.baseContent, truncated: false, binary: false, size: draft.baseContent.length, revision: draft.baseRevision, writable: true }
    : latest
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
  const [discarding, setDiscarding] = useState<string | null>(null)
  if (discarding !== null && discarding !== key) setDiscarding(null)
  const [closing, setClosing] = useState<Selection | null>(null)
  const [chosen, setChosen] = useState<{ key: string; view: string } | null>(null)
  const [editorView, setEditorView] = useState<EditorView | null>(null)
  const wrap = useStore((s) => s.editorWrap)
  const toggleWrap = useStore((s) => s.toggleEditorWrap)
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
  const runFile = selection.kind === 'workspace' && Boolean(selection.runID)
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

  const base = isBaseBranch(selection)
  const branch = base ? (selection.branch ?? 'branch') : ''
  const text = isText(document)
  const canEdit = text && document!.writable

  const save = async () => {
    const currentState = useStore.getState()
    const currentDraft = currentState.drafts[key]
    if (!canEdit || !currentDraft || currentDraft.saving || currentDraft.content === currentDraft.baseContent) return false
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
      // The newer file is read again, beside the draft, for Compare and Save mine.
      if (conflict) useStore.getState().invalidateDocument(failedAt)
      return false
    }
  }

  const unsaved = Boolean(draft && draft.content !== draft.baseContent)
  const changedOnDisk = Boolean(draft && unsaved && !draft.saving && (draft.conflict || (settled && settled.revision !== draft.baseRevision)))
  const onDisk = settled?.error ?? (settled && !theirs ? (settled.binary ? 'The file on disk is not text.' : 'The file on disk is too large to open here.') : undefined)
  const notes = [draft?.conflict && draft.error, onDisk].filter((note) => typeof note === 'string')
  // A file that could not be read is saved over as a new file: the server refuses that when one exists.
  const overRevision = theirs ? theirs.revision : settled?.error ? '' : undefined
  const error = draft?.conflict ? document?.error : draft?.error ?? document?.error
  const canSave = canEdit && unsaved && !draft?.saving && !documentLoading && !changedOnDisk
  const showSave = canEdit && (unsaved || draft?.saving) && !changedOnDisk
  const primary = () => (base ? setCommitting(true) : void save())
  const keySave = () => {
    if (canSave) primary()
  }
  const saveMine = () => {
    const mine = useStore.getState().drafts[key]
    if (overRevision === undefined || !mine) return
    setComparing(null)
    setDraft(key, { content: mine.content, baseContent: theirs?.content ?? '', baseRevision: overRevision, conflict: false, error: undefined })
    primary()
  }
  const previews = viewer.preview && !hold.held && (!document || document.loading || text)
  const initial = reveal?.line || unsaved || (text && (!document!.content || (viewer.kind === 'markdown' && document!.size > previewAbove))) ? 'source' : 'preview'
  if (previews && text && chosen?.key !== key) setChosen({ key, view: initial })
  useEffect(() => {
    if (reveal?.line) setChosen({ key, view: 'source' })
  }, [reveal])
  const preview = chosen?.key === key ? chosen.view : initial
  const view = mode === 'diff' && runFile ? 'diff' : previews ? preview : 'file'
  const compared = view !== 'diff' && changedOnDisk && comparing === key && theirs
  const shownPath = (file: Selection) => (file.kind === 'home' ? tildePath(file.path) : file.path)
  const path = shownPath(selection)
  const folder = path.slice(0, path.lastIndexOf('/') + 1)
  // Unsaved edits ask first; the tab closes once they are discarded.
  const close = (tab: Selection) => {
    const tabDraft = drafts[sourceKey(tab, tab.path)]
    if (tabDraft && (tabDraft.content !== tabDraft.baseContent || tabDraft.saving)) setClosing(tab)
    else onClose(tab)
  }

  return (
    <article className="@container flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-canvas">
      <header className="shrink-0 border-b border-seam">
        <div className="flex min-h-0 min-w-0 items-center gap-2 pr-3 pl-3 coarse:pr-2 coarse:pl-2">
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
            <FadeStrip>
              <TabsList ref={tabList} aria-label="Open files" className="w-max">
                {tabs.map((tab) => {
                  const tabKey = sourceKey(tab, tab.path)
                  const tabDraft = drafts[tabKey]
                  const dirty = Boolean(tabDraft && (tabDraft.content !== tabDraft.baseContent || tabDraft.saving))
                  const name = tab.path.split('/').at(-1) ?? tab.path
                  return (
                    <TabsTrigger
                      key={tabKey}
                      value={tabKey}
                      title={`${shownPath(tab)}, ${tab.label}${tab.preview ? '. Preview: the next file opened takes this tab; double-click to keep it.' : ''}`}
                      aria-keyshortcuts="Delete"
                      className={cn('group/tab', tab.preview && 'italic')}
                      onKeyDown={(event) => {
                        if (event.key === 'Delete') close(tab)
                      }}
                      onAuxClick={(event) => {
                        if (event.button === 1) close(tab)
                      }}
                      onDoubleClick={() => useStore.getState().pinFileTab(tabKey)}
                    >
                      {name}
                      <span className="relative -mr-1 flex items-center gap-1.5">
                        {dirty && <Pencil role="img" aria-label="Unsaved changes" aria-hidden={false} className="size-3 text-muted pointer-fine:absolute pointer-fine:inset-0 pointer-fine:m-auto pointer-fine:group-hover/tab:hidden pointer-fine:group-focus-visible/tab:hidden" />}
                        <span
                          aria-hidden
                          title={`Close ${shownPath(tab)}`}
                          className={cn('grid size-6 place-items-center rounded-control text-muted hover:bg-hover hover:text-text coarse:size-11', dirty && 'pointer-fine:opacity-0 pointer-fine:group-hover/tab:opacity-100 pointer-fine:group-focus-visible/tab:opacity-100')}
                          onMouseDown={(event) => {
                            event.preventDefault()
                            event.stopPropagation()
                          }}
                          onClick={(event) => {
                            event.stopPropagation()
                            close(tab)
                          }}
                        >
                          <X />
                        </span>
                      </span>
                    </TabsTrigger>
                  )
                })}
              </TabsList>
            </FadeStrip>
          </Tabs>
        </div>
        {/* In a narrow panel the actions wrap to a second line rather than run off its edge. */}
        <div className="flex min-h-8 min-w-0 flex-wrap items-center justify-end gap-1 px-3 coarse:min-h-11 coarse:px-2">
          <p title={path} className="@container/path mr-1 min-w-0 flex-1 truncate text-left font-code text-ui-sm text-muted [direction:rtl]">
            {/* A full row leaves a sliver too narrow for even the ellipsis. */}
            <span dir="ltr" className="@max-[2rem]/path:hidden">{folder}<span className="text-text">{path.slice(folder.length)}</span></span>
          </p>
          {text && !canEdit && <Badge title="You can read this file but not change it.">Read-only</Badge>}
          {showSave && (
            <Button size="sm" busy={draft?.saving} disabled={!canSave && !draft?.saving} hint={base ? `Commit to ${branch}: one commit, not pushed` : undefined} onClick={primary}>
              {base ? 'Commit…' : 'Save'}
            </Button>
          )}
          {(runFile || previews) && (
            <Tabs
              value={view}
              onValueChange={(next) => {
                if (next === 'preview' || next === 'source') setChosen({ key, view: next })
                onMode(next === 'diff' ? 'diff' : 'file')
              }}
            >
              <TabsList look="segmented" aria-label="File view">
                {previews ? (
                  <>
                    <TabsTrigger value="preview" className={viewTab}>Preview</TabsTrigger>
                    <TabsTrigger value="source" className={viewTab}>Source</TabsTrigger>
                  </>
                ) : (
                  <TabsTrigger value="file" className={viewTab}>File</TabsTrigger>
                )}
                {runFile && <TabsTrigger value="diff" title="Changes against the base branch" className={viewTab}>Changes</TabsTrigger>}
              </TabsList>
            </Tabs>
          )}
          <div ref={setSlot} className="contents" />
          {(editorView || compared) && (
            // Touch has neither Alt+Z nor the menu, so there only the save action beside Preview | Source crowds it out.
            <Button variant={wrap ? 'secondary' : 'ghost'} size="icon-sm" label="Word wrap" hint={`Word wrap / ${formatKeys(wordWrap)}`} aria-pressed={wrap} className={showSave && previews ? '@max-[22.5rem]:hidden' : 'pointer-fine:@max-[22.5rem]:hidden'} onClick={toggleWrap}>
              <WrapText />
            </Button>
          )}
          {editorView && (
            <Button variant="ghost" size="icon-sm" label="Find and replace" hint={`Find and replace / ${formatKeys('$mod+F')}`} onClick={() => openSearchPanel(editorView)}>
              <TextSearch />
            </Button>
          )}
        </div>
      </header>
      {changedOnDisk && (
        <Callout
          tone="warning"
          role="status"
          className="m-2"
          title="This file changed on disk since you started editing."
          actions={(
            <>
              <Button
                size="sm"
                variant="secondary"
                hint={theirs ? undefined : settled ? onDisk : 'Reading the file on disk…'}
                aria-disabled={!theirs || undefined}
                onClick={() => theirs && setComparing(comparing === key ? null : key)}
              >
                {comparing === key ? 'Close compare' : 'Compare'}
              </Button>
              <Button
                size="sm"
                variant="secondary"
                hint={overRevision !== undefined ? undefined : settled ? onDisk : 'Reading the file on disk…'}
                aria-disabled={overRevision === undefined || undefined}
                onClick={saveMine}
              >
                {base ? 'Commit mine…' : 'Save mine'}
              </Button>
              <Button size="sm" variant="ghost" onClick={() => setDiscarding(key)}>Discard mine</Button>
            </>
          )}
        >
          {notes.length > 0 && notes.map((note) => <p key={note} className="text-ui-sm text-muted">{note}</p>)}
        </Callout>
      )}
      {error && <Callout tone="failed" role="alert" className="m-2">{error}</Callout>}
      <ViewerSlot value={slot}>
        {view === 'diff' && selection.kind === 'workspace'
          ? <DiffDocument client={client} selection={selection} epoch={epoch} />
          : compared
            ? <Compare path={selection.path} mine={draft!.content} theirs={theirs.content} onChange={handleDraftChange} />
            : !document?.error && (
              <ErrorBoundary key={key}>
                <FileView
                  selection={selection}
                  ops={ops}
                  document={document}
                  draft={draft}
                  canEdit={canEdit}
                  view={preview}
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
      {closing && (
        <Confirm
          title="Discard unsaved edits?"
          description={<>Closing the tab discards your edits to <span className="font-code text-text">{shownPath(closing)}</span>.</>}
          tone="danger"
          action="Discard edits"
          onConfirm={async () => {
            clearDraft(sourceKey(closing, closing.path))
            onClose(closing)
          }}
          onClose={() => setClosing(null)}
        />
      )}
      {discarding === key && (
        <Confirm
          title="Discard your edits?"
          description={<>Your unsaved edits to <span className="font-code text-text">{path}</span> are discarded and the file on disk opens.</>}
          tone="danger"
          action="Discard edits"
          onConfirm={async () => {
            setComparing(null)
            clearDraft(discarding)
          }}
          onClose={() => setDiscarding(null)}
        />
      )}
    </article>
  )
}

const isText = (document?: FileDocumentState): document is FileDocumentState =>
  Boolean(document && !document.loading && !document.error && !document.binary && !document.truncated)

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
