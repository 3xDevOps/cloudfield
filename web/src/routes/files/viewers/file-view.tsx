import { type ReactNode, useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Markdown } from '@/components/ui/markdown'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import type { Api } from '@/lib/api'
import { saveFile } from '@/lib/download'
import { errorSentence } from '@/lib/format'
import { EditableDocument, Notice } from '@/routes/files/document'
import type { FileKind } from '@/routes/files/kinds'
import { useFileOps } from '@/routes/files/ops'
import type { FileTarget } from '@/routes/files/paths'
import { baseName, type Selection } from '@/routes/files/sources'
import { BytesView, decodeBase64 } from '@/routes/files/viewers/bytes'
import { SvgImage } from '@/routes/files/viewers/image'
import { NotebookView } from '@/routes/files/viewers/notebook'
import { FileCard, ViewerBar } from '@/routes/files/viewers/parts'
import { type Hold, viewerFor } from '@/routes/files/viewers/registry'
import { TableView } from '@/routes/files/viewers/table'
import type { FileDocumentState, FileDraftState } from '@/store/files'

/** The open file, shown the way its kind reads best. */
export function FileView({ selection, client, document, draft, canEdit, reveal, hold, onChange, onSave }: {
  selection: Selection
  client: Api
  document?: FileDocumentState
  draft?: FileDraftState
  canEdit: boolean
  reveal?: FileTarget | null
  hold: Hold
  onChange: (content: string) => void
  onSave: () => void
}) {
  const ops = useFileOps(selection, client)
  const { path } = selection
  const viewer = viewerFor(path)
  const [asText, setAsText] = useState(false)
  const download = ops.can.download
    ? () => void ops.download(path).then((result) => saveFile(new Blob([decodeBase64(result.content_base64)]), baseName(path)), (err) => toast.error(errorSentence(err)))
    : undefined
  const downloadButton = download && <Button onClick={download}>Download</Button>
  const editor = (readOnly = false) => (
    <EditableDocument path={path} document={document} draft={readOnly ? undefined : draft} canEdit={canEdit && !readOnly} reveal={reveal} onChange={onChange} onSave={onSave} />
  )

  if (hold.held) {
    return (
      <FileCard path={path} size={hold.size} actions={<><Button variant="secondary" onClick={hold.open}>Open anyway</Button>{downloadButton}</>}>
        Opening a file this large can slow this tab down.
      </FileCard>
    )
  }
  if (viewer.bytes) return <BytesView ops={ops} path={path} kind={viewer.kind} />
  if (!document || document.loading) return <Notice>Loading file…</Notice>
  if (asText) return editor(true)
  if (document.binary) {
    return (
      <FileCard path={path} size={document.size} actions={<>{downloadButton}<Button variant="secondary" onClick={() => setAsText(true)}>Open as text</Button></>}>
        This file is not text, so it cannot be edited here.
      </FileCard>
    )
  }
  if (!viewer.preview || document.truncated) return editor()
  const unsaved = Boolean(draft && draft.content !== draft.baseContent)
  return (
    <Previewed
      path={path}
      kind={viewer.kind}
      content={draft?.content ?? document.content}
      initial={reveal?.line || !document.content || unsaved ? 'source' : 'preview'}
      reveal={reveal}
      editor={editor()}
      onDownload={download}
    />
  )
}

function Previewed({ path, kind, content, initial, reveal, editor, onDownload }: {
  path: string
  kind: FileKind
  content: string
  initial: string
  reveal?: FileTarget | null
  editor: ReactNode
  onDownload?: () => void
}) {
  const [view, setView] = useState(initial)
  useEffect(() => {
    if (reveal?.line) setView('source')
  }, [reveal])
  const tabs = (
    <Tabs value={view} onValueChange={setView}>
      <TabsList look="segmented" aria-label="Show">
        <TabsTrigger value="preview">Preview</TabsTrigger>
        <TabsTrigger value="source">Source</TabsTrigger>
      </TabsList>
    </Tabs>
  )
  if (view === 'preview' && kind === 'svg') return <SvgImage path={path} content={content} lead={tabs} onDownload={onDownload} />
  return (
    <>
      <ViewerBar onDownload={onDownload}>{tabs}</ViewerBar>
      {view === 'source' ? editor
        : kind === 'csv' || kind === 'tsv' ? <TableView text={content} delimiter={kind === 'tsv' ? '\t' : ','} />
          : kind === 'notebook' ? <NotebookView text={content} />
            : (
              <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
                <div className="mx-auto max-w-3xl"><Markdown text={content} /></div>
              </div>
            )}
    </>
  )
}
