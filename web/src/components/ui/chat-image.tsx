import { createContext, useContext, useId, useRef, useState } from 'react'
import { defaultUrlTransform, type UrlTransform } from 'react-markdown'
import { ImageDialog } from '@/components/messages/message-images'
import { api, isTerminalImageType, MAX_TERMINAL_IMAGE_BYTES } from '@/lib/api'
import { useChatPicture } from '@/lib/chat-pictures'
import { cn, focusRing } from '@/lib/utils'
import { blobType, fileKind } from '@/routes/files/kinds'
import { useImageRun, type ImageRun } from '@/routes/files/path-link'
import { useStore } from '@/store'

export const LinkedImage = createContext(false)

/** The message whose pictures are read once. Outside one, each place reads its own. */
export const PictureMessage = createContext<string | undefined>(undefined)

const reply = /^aether:\/\/reply\/([a-f0-9]{64})$/
const inline = /^data:image\/(?:png|jpeg|gif|webp|avif);base64,[a-z0-9+/]+=*$/i
const local = /^(?:sandbox:|file:\/\/)(?=\/(?:tmp|workspace|run\/aether\/captures)\/)/i

// Only ChatImage interprets local addresses. Never hand them to a browser link or a file preview.
export const chatUrlTransform: UrlTransform = (url, key, node) => {
  if (node.tagName === 'img' && key === 'src' && (local.test(url) || reply.test(url) || inline.test(url))) return url
  return defaultUrlTransform(url)
}

function imagePath(src: string) {
  const path = decodeURIComponent(src.replace(local, '').split(/[?#]/, 1)[0]!).replace(/^\.\//, '')
  if (/[\\\x00-\x1f]/.test(path) || path.replace(/^\//, '').split('/').some((part) => !part || part === '..' || part === '.' || part === '.git')) return
  return path
}

async function download(run: ImageRun, artifact_id: string, signal: AbortSignal): Promise<Blob> {
  const blob = await api.devArtifactDownload({ run_id: run.id, artifact_id }, signal)
  if (!isTerminalImageType(blob.type) || blob.size > MAX_TERMINAL_IMAGE_BYTES) throw new Error('Invalid session image.')
  return blob
}

async function load(run: ImageRun, src: string, signal: AbortSignal): Promise<Blob | string> {
  const id = reply.exec(src)?.[1]
  if (id) return download(run, `reply:${id}`, signal)
  const path = imagePath(src)
  if (!path) throw new Error('Invalid image path.')
  const capture = /^\/run\/aether\/captures\/([a-f0-9]{32})\.png$/.exec(path)?.[1]
  if (capture) return download(run, capture, signal)
  if (!run.linked) throw new Error('The session no longer has a live checkout.')
  if (path.startsWith('/tmp/')) {
    const bytes = new TextEncoder().encode(path)
    if (bytes.length > 4095) throw new Error('Image path too long.')
    const encoded = btoa(String.fromCharCode(...bytes)).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '')
    return download(run, `tmp:${encoded}`, signal)
  }
  const file = path.replace(/^\/workspace\//, '')
  const kind = fileKind(file)
  if (file.startsWith('/') || (kind !== 'svg' && kind !== 'image')) throw new Error('Expected an image in /workspace or /tmp.')
  const result = await api.filesDownload({ workspace_id: run.workspace_id, run_id: run.id, path: file }, signal)
  // An SVG opened as a document must not inherit the gateway's origin.
  return `data:${kind === 'svg' ? 'image/svg+xml' : blobType(file)};base64,${result.content_base64}`
}

function Picture({ src, alt, run, asleep }: { src: string; alt: string; run: ImageRun | null; asleep: boolean }) {
  const linked = useContext(LinkedImage)
  const frame = useRef<HTMLSpanElement>(null)
  const own = useId()
  const message = useContext(PictureMessage) ?? own
  const direct = /^(?:https?:)?\/\/[^/\\]/i.test(src) || inline.test(src)
  const { picture, error: refused, retry } = useChatPicture([run?.id, message, src], direct || asleep || !run || !src ? undefined : (signal) => load(run, src, signal), frame)
  const [broken, setBroken] = useState(false)
  const [open, setOpen] = useState(false)
  const url = direct ? src : picture?.url
  const error = broken ? 'The image could not be decoded.' : refused

  if (!src || (!run && !direct)) return <span className="text-muted">{alt} / Image unavailable</span>
  if (asleep && !picture) return <span className="text-ui-sm text-muted">{alt} / Resume the session to load this picture.</span>
  const image = (
    <img
      src={url}
      alt={alt}
      referrerPolicy="no-referrer"
      className="max-h-[60dvh] max-w-full rounded-control object-contain"
      style={picture && { width: `min(${picture.width}px, ${60 * picture.width / picture.height}dvh)`, aspectRatio: `${picture.width} / ${picture.height}` }}
      onError={() => setBroken(true)}
    />
  )
  return (
    <span ref={frame} className={cn('inline-block max-w-full align-middle', !url && !error && 'w-[min(40rem,100%)]')}>
      {error ? (
        <span className="text-ui-sm wrap-anywhere text-muted">
          {alt} / {error}{' '}
          {!linked && (
            <button type="button" className="cursor-pointer text-accent hover:underline" onClick={() => {
              setBroken(false)
              retry()
            }}>Retry</button>
          )}
        </span>
      ) : !url ? (
        <span className="flex aspect-video max-h-[60dvh] items-center justify-center rounded-control border border-seam p-3 text-ui-sm text-muted">Loading {alt}…</span>
      ) : linked ? image : (
        <>
          <button
            type="button"
            aria-label={`Open ${alt} full size`}
            className={cn(focusRing, 'block max-w-full cursor-zoom-in overflow-hidden rounded-control border border-seam hover:border-control')}
            onClick={() => setOpen(true)}
          >
            {image}
          </button>
          <ImageDialog name={alt} url={open ? url : undefined} onClose={() => setOpen(false)} />
        </>
      )}
    </span>
  )
}

export function ChatImage({ src, alt }: { src?: unknown; alt?: string }) {
  const run = useImageRun()
  const source = typeof src === 'string' ? src : ''
  const asleep = useStore((s) => run !== null && !!s.runs[run.id]?.asleep_since) && source.replace(local, '').startsWith('/tmp/')
  const access = useStore((s) => s.accessChanges)
  return <Picture key={`${access}:${run?.id}:${run?.linked}:${asleep}:${source}`} src={source} alt={alt || 'Image'} run={run} asleep={asleep} />
}
