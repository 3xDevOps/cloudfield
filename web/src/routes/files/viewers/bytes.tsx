import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { saveFile } from '@/lib/download'
import { message } from '@/lib/format'
import { Notice } from '@/routes/files/document'
import type { FileKind } from '@/routes/files/kinds'
import type { FileOps } from '@/routes/files/ops'
import { baseName } from '@/routes/files/sources'
import { ImageView, useObjectURL } from '@/routes/files/viewers/image'
import { FileCard, ViewerBar } from '@/routes/files/viewers/parts'
import { useStore } from '@/store'

type Loaded = { blob: Blob; size: number; pdf: boolean } | { error: string }

export const decodeBase64 = (text: string) => Uint8Array.from(atob(text), (char) => char.charCodeAt(0))

/** An image, PDF, video or audio file, read once with the source's download.
 * A change to the checkout does not reread it; Reload does. */
export function BytesView({ ops, path, kind }: { ops: FileOps; path: string; kind: FileKind }) {
  const [reload, setReload] = useState(0)
  const [loaded, setLoaded] = useState<Loaded>()
  const [unplayable, setUnplayable] = useState(false)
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
        // The browser's PDF viewer takes a blob URL only with the PDF type.
        setLoaded({ blob: new Blob([bytes], kind === 'pdf' ? { type: 'application/pdf' } : {}), size: result.size, pdf })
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
  const download = onDownload && <Button onClick={onDownload}>Download</Button>

  if (loaded && 'error' in loaded) {
    return (
      <FileCard path={path} actions={!old && <Button variant="secondary" onClick={onReload}>Try again</Button>}>
        {old ? `This server is too old to send this file: ${loaded.error}` : loaded.error}
      </FileCard>
    )
  }
  if (!loaded || !url) return <Notice>Loading file…</Notice>
  if (kind === 'image') return <ImageView path={path} url={url} size={loaded.size} onReload={onReload} onDownload={onDownload} />
  const cannot = kind === 'pdf'
    ? !navigator.pdfViewerEnabled ? 'This browser has no PDF viewer.' : !loaded.pdf ? 'This file does not start like a PDF.' : ''
    : unplayable ? 'This browser cannot play this file.' : ''
  if (cannot) return <FileCard path={path} size={loaded.size} actions={download}>{cannot}</FileCard>
  return (
    <>
      <ViewerBar onReload={onReload} onDownload={onDownload} />
      {kind === 'pdf' ? (
        <iframe title={baseName(path)} src={url} className="min-h-0 w-full flex-1 border-0" />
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
