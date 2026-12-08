import { useEffect, useState } from 'react'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { formatBytes } from '@/lib/format'
import { useElementSize } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { baseName } from '@/routes/files/sources'
import { ViewerBar } from '@/routes/files/viewers/parts'

const checkerboard = 'repeating-conic-gradient(color-mix(in srgb, var(--text) 18%, var(--canvas)) 0 25%, color-mix(in srgb, var(--text) 8%, var(--canvas)) 0 50%) 0 0 / 16px 16px'

/** An object URL for `blob`, revoked when the blob changes or the viewer closes. */
export function useObjectURL(blob: Blob | undefined): string | undefined {
  const [made, setMade] = useState<{ blob: Blob; url: string }>()
  useEffect(() => {
    if (!blob) return
    const url = URL.createObjectURL(blob)
    setMade({ blob, url })
    return () => URL.revokeObjectURL(url)
  }, [blob])
  return made && made.blob === blob ? made.url : undefined
}

export function ImageView({ path, url, size, onReload, onDownload, onError }: {
  path: string
  url: string
  size?: number
  onReload?: () => void
  onDownload?: () => void
  onError?: () => void
}) {
  const [fit, setFit] = useState('fit')
  const [natural, setNatural] = useState<{ width: number; height: number }>()
  const [box, boxSize] = useElementSize<HTMLDivElement>()
  const fits = natural !== undefined && natural.width <= boxSize.width && natural.height <= boxSize.height
  const facts = [natural && `${natural.width} × ${natural.height}`, size !== undefined && formatBytes(size)].filter(Boolean).join(' · ')
  return (
    <>
      <ViewerBar onReload={onReload} onDownload={onDownload}>
        {!fits && (
          <Tabs value={fit} onValueChange={setFit}>
            <TabsList look="segmented" aria-label="Zoom">
              <TabsTrigger value="fit">Fit</TabsTrigger>
              <TabsTrigger value="actual">100%</TabsTrigger>
            </TabsList>
          </Tabs>
        )}
        <span className="min-w-0 truncate text-ui-xs text-muted @max-[25rem]:hidden">{facts}</span>
      </ViewerBar>
      <div ref={box} className="flex min-h-0 flex-1 overflow-auto p-4">
        <img
          src={url}
          alt={baseName(path)}
          style={{ background: checkerboard }}
          className={cn('m-auto', fit === 'fit' ? 'max-h-full max-w-full object-contain' : 'max-w-none')}
          onLoad={(event) => setNatural({ width: event.currentTarget.naturalWidth, height: event.currentTarget.naturalHeight })}
          onError={onError}
        />
      </div>
      {facts && <p className="shrink-0 px-4 pb-2 text-center text-ui-xs text-muted @min-[25rem]:hidden">{facts}</p>}
    </>
  )
}

/** SVG runs script in a document, so it is only ever drawn by an `img`, from
 * a data URL: opened as a page, that has no origin, where a blob URL would
 * run with the dashboard's. */
export function SvgImage({ path, content, onDownload }: { path: string; content: string; onDownload?: () => void }) {
  return <ImageView path={path} url={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(content)}`} onDownload={onDownload} />
}
