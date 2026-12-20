import { type ReactNode, useState } from 'react'
import type { EditorView } from '@codemirror/view'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { decodeBase64 } from '@/lib/base64'
import { saveFile } from '@/lib/download'
import { errorSentence } from '@/lib/format'
import { EditableDocument, Notice } from '@/routes/files/document'
import { blobType, type FileKind } from '@/routes/files/kinds'
import type { FileOps } from '@/routes/files/ops'
import type { FileTarget } from '@/routes/files/paths'
import { baseName, type Selection } from '@/routes/files/sources'
import { BytesView } from '@/routes/files/viewers/bytes'
import { SvgImage } from '@/routes/files/viewers/image'
import { MarkdownPreview } from '@/routes/files/viewers/markdown'
import { NotebookView } from '@/routes/files/viewers/notebook'
import { FileCard, ViewerBar } from '@/routes/files/viewers/parts'
import { type Hold, viewerFor } from '@/routes/files/viewers/registry'
import { TableView } from '@/routes/files/viewers/table'
import type { FileDocumentState, FileDraftState } from '@/store/files'

/** The open file, shown the way its kind reads best; a kind with a rendered
 * view shows `view`, its preview or its source. */
export function FileView({ selection, ops, document, draft, canEdit, view, reveal, hold, onChange, onSave, onOpen, onEditor }: {
  selection: Selection
  ops: FileOps
  document?: FileDocumentState
  draft?: FileDraftState
  canEdit: boolean
  view: string
  reveal?: FileTarget | null
  hold: Hold
  onChange: (content: string) => void
  onSave: () => void
  /** Opens another file of the same source. */
  onOpen: (path: string) => void
  onEditor: (view: EditorView | null) => void
}) {
  const { path } = selection
  const viewer = viewerFor(path)
  const [asText, setAsText] = useState(false)
  const download = ops.can.download
    ? () => void ops.download(path).then((result) => saveFile(new Blob([decodeBase64(result.content_base64)], { type: blobType(path) }), baseName(path)), (err) => toast.error(errorSentence(err)))
    : undefined
  const downloadButton = download && <Button onClick={download}>Download</Button>
  const editor = (readOnly = false) => (
    <EditableDocument path={path} document={document} draft={readOnly ? undefined : draft} canEdit={canEdit && !readOnly} reveal={reveal} onChange={onChange} onSave={onSave} onView={onEditor} />
  )

  if (hold.held) {
    return (
      <FileCard path={path} size={hold.size} actions={<><Button variant="secondary" onClick={hold.open}>Open anyway</Button>{downloadButton}</>}>
        Opening a file this large can slow this tab down.
      </FileCard>
    )
  }
  if (viewer.bytes && !hold.waiting) return <BytesView ops={ops} path={path} kind={viewer.kind} onEditor={onEditor} />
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
  return (
    <Previewed
      path={path}
      kind={viewer.kind}
      content={draft?.content ?? document.content}
      view={view}
      editor={editor()}
      ops={ops}
      onOpen={onOpen}
      onDownload={download}
    />
  )
}

function Previewed({ path, kind, content, view, editor, ops, onOpen, onDownload }: {
  path: string
  kind: FileKind
  content: string
  view: string
  editor: ReactNode
  ops: FileOps
  onOpen: (path: string) => void
  onDownload?: () => void
}) {
  if (view === 'preview' && kind === 'svg') return <SvgImage path={path} content={content} onDownload={onDownload} />
  if (view === 'preview' && (kind === 'csv' || kind === 'tsv')) return <TableView text={content} delimiter={kind === 'tsv' ? '\t' : ','} onDownload={onDownload} />
  return (
    <>
      <ViewerBar onDownload={onDownload} />
      {view === 'source' ? editor
        : kind === 'notebook' ? <NotebookView text={content} />
          : <MarkdownPreview path={path} text={content} ops={ops} onOpen={onOpen} />}
    </>
  )
}
