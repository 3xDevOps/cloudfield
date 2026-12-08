import { useEffect, useState } from 'react'
import type { EditorView } from '@codemirror/view'
import { Button } from '@/components/ui/button'
import { decodeBase64 } from '@/lib/base64'
import { saveFile } from '@/lib/download'
import { formatBytes, message } from '@/lib/format'
import { EditableDocument, Notice } from '@/routes/files/document'
import { blobType, type FileKind } from '@/routes/files/kinds'
import type { FileOps } from '@/routes/files/ops'
import { baseName } from '@/routes/files/sources'
import { ImageView, useObjectURL } from '@/routes/files/viewers/image'
import { FileCard, ViewerBar } from '@/routes/files/viewers/parts'
import { useStore } from '@/store'

type Loaded = { blob: Blob; size: number; pdf: boolean } | { error: string }

const ignore = () => {}

/** An image, PDF, video or audio file, read once with the source's download.
 * A change to the checkout does not reread it; Reload does. */
export function BytesView({ ops, path, kind, onEditor }: { ops: FileOps; path: string; kind: FileKind; onEditor: (view: EditorView | null) => void }) {
  const [reload, setReload] = useState(0)
  const [loaded, setLoaded] = useState<Loaded>()
  const [unplayable, setUnplayable] = useState(false)
  const [text, setText] = useState<string>()
  const old = useStore((s) => ops.source.kind !== 'home' && !s.info?.features?.includes('file-ops'))
  useEffect(() => {
    let live = true
    setLoaded(undefined)
    setUnplayable(false)
    void ops.download(path).then(
      (result) => {
        if (!live) return
        const bytes = decodeBase64(result.content_base64)
        const pdf = new TextDecoder().decode(bytes.subarray(0, 5)) === '%PDF-'
        setLoaded({ blob: new Blob([bytes], { type: blobType(path) }), size: result.size, pdf })
      },
      (err) => live && setLoaded({ error: message(err) }),
    )
    return () => {
      live = false
    }
  }, [path, reload])
  const blob = loaded && 'blob' in loaded ? loaded.blob : undefined
  const url = useObjectURL(blob)
  const onReload = () => setReload((value) => value + 1)
  const onDownload = blob && ops.can.download ? () => saveFile(blob, baseName(path)) : undefined

  if (loaded && 'error' in loaded) {
    return (
      <FileCard path={path} actions={!old && <Button variant="secondary" onClick={onReload}>Try again</Button>}>
        {old ? `This server is too old to send this file: ${loaded.error}` : loaded.error}
      </FileCard>
    )
  }
  if (!loaded || !url) return <Notice>Loading file…</Notice>
  if (text !== undefined) return <EditableDocument path={path} document={{ content: text, truncated: false }} canEdit={false} onChange={ignore} onSave={ignore} onView={onEditor} />
  const cannot = kind === 'pdf'
    ? !navigator.pdfViewerEnabled ? 'This browser has no PDF viewer.' : !loaded.pdf ? 'This file does not start like a PDF.' : ''
    : unplayable ? kind === 'image' ? 'This picture cannot be shown.' : 'This browser cannot play this file.' : ''
  if (cannot) {
    return (
      <FileCard path={path} size={loaded.size} actions={<>{onDownload && <Button onClick={onDownload}>Download</Button>}<Button variant="secondary" onClick={() => void loaded.blob.text().then(setText)}>Open as text</Button></>}>
        {cannot}
      </FileCard>
    )
  }
  if (kind === 'image') return <ImageView path={path} url={url} size={loaded.size} onReload={onReload} onDownload={onDownload} onError={() => setUnplayable(true)} />
  return (
    <>
      <ViewerBar onReload={onReload} onDownload={onDownload}>
        {kind === 'pdf' && <span className="min-w-0 truncate text-ui-xs text-muted">{formatBytes(loaded.size)}</span>}
      </ViewerBar>
      {kind === 'pdf' ? (
        <iframe title={baseName(path)} src={`${url}#toolbar=0&navpanes=0`} className="min-h-0 w-full flex-1 border-0" />
      ) : (
        <div className="flex min-h-0 flex-1 items-center justify-center overflow-auto p-4">
          {kind === 'video'
            ? <video src={url} controls aria-label={baseName(path)} className="max-h-full max-w-full" onError={() => setUnplayable(true)} />
            : <audio src={url} controls aria-label={baseName(path)} className="w-full max-w-md" onError={() => setUnplayable(true)} />}
        </div>
      )}
    </>
  )
}
