import { createContext, useContext, useEffect, useRef, useState } from 'react'
import { defaultUrlTransform, type UrlTransform } from 'react-markdown'
import { ImageDialog } from '@/components/messages/message-images'
import { api, isTerminalImageType, MAX_TERMINAL_IMAGE_BYTES } from '@/lib/api'
import { message } from '@/lib/format'
import { cn, focusRing } from '@/lib/utils'
import { blobType, fileKind } from '@/routes/files/kinds'
import { useImageRun, type ImageRun } from '@/routes/files/path-link'
import { useStore } from '@/store'

export const LinkedImage = createContext(false)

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

async function load(run: ImageRun, src: string, signal: AbortSignal): Promise<Blob | string> {
  const id = reply.exec(src)?.[1]
  if (id) return api.devArtifactDownload({ run_id: run.id, artifact_id: `reply:${id}` }, signal)
  const path = imagePath(src)
  if (!path) throw new Error('Invalid image path.')
  const capture = /^\/run\/aether\/captures\/([a-f0-9]{32})\.png$/.exec(path)?.[1]
  if (capture) return api.devArtifactDownload({ run_id: run.id, artifact_id: capture }, signal)
  if (!run.linked) throw new Error('The session no longer has a live checkout.')
  if (path.startsWith('/tmp/')) {
    const bytes = new TextEncoder().encode(path)
    if (bytes.length > 4095) throw new Error('Image path too long.')
    const encoded = btoa(String.fromCharCode(...bytes)).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '')
    return api.devArtifactDownload({ run_id: run.id, artifact_id: `tmp:${encoded}` }, signal)
  }
  const file = path.replace(/^\/workspace\//, '')
  const kind = fileKind(file)
  if (file.startsWith('/') || (kind !== 'svg' && kind !== 'image')) throw new Error('Expected an image in /workspace or /tmp.')
  const result = await api.filesDownload({ workspace_id: run.workspace_id, run_id: run.id, path: file })
  // An SVG opened as a document must not inherit the gateway's origin.
  return `data:${kind === 'svg' ? 'image/svg+xml' : blobType(file)};base64,${result.content_base64}`
}

function Picture({ src, alt, run }: { src: string; alt: string; run: ImageRun | null }) {
  const linked = useContext(LinkedImage)
  const direct = /^(?:https?:)?\/\/[^/\\]/i.test(src) || inline.test(src)
  const [url, setURL] = useState(direct ? src : undefined)
  const [error, setError] = useState<string>()
  const [open, setOpen] = useState(false)
  const [attempt, retry] = useState(0)
  const frame = useRef<HTMLSpanElement>(null)
  useEffect(() => {
    if (!run || direct || !src) return
    const abort = new AbortController()
    let objectURL: string | undefined
    const read = async () => {
      try {
        const result = await load(run, src, abort.signal)
        if (abort.signal.aborted) return
        if (typeof result === 'string') setURL(result)
        else {
          if (!isTerminalImageType(result.type) || result.size > MAX_TERMINAL_IMAGE_BYTES) throw new Error('Invalid session image.')
          objectURL = URL.createObjectURL(result)
          setURL(objectURL)
        }
      } catch (cause) {
        if (!abort.signal.aborted) setError(message(cause))
      }
    }
    const observer = new IntersectionObserver((entries) => {
      if (abort.signal.aborted || !entries.some((entry) => entry.isIntersecting)) return
      observer.disconnect()
      void read()
    }, { rootMargin: '400px' })
    observer.observe(frame.current!)
    return () => {
      observer.disconnect()
      abort.abort()
      if (objectURL) URL.revokeObjectURL(objectURL)
    }
  }, [run, src, direct, attempt])

  if (!src || (!run && !direct)) return <span className="text-muted">{alt} · Image unavailable</span>
  const image = url && (
    <img key={attempt} src={url} alt={alt} loading="lazy" referrerPolicy="no-referrer" className="max-h-[60dvh] max-w-full rounded-control object-contain" onError={() => setError('The image could not be decoded.')} />
  )
  return (
    <span ref={frame} className="inline-block max-w-full align-middle">
      {error ? (
        <span className="text-ui-sm wrap-anywhere text-muted">
          {alt} · {error}{' '}
          {!linked && (
            <button type="button" className="cursor-pointer text-accent hover:underline" onClick={() => {
              setError(undefined)
              if (!direct) setURL(undefined)
              retry(attempt + 1)
            }}>Retry</button>
          )}
        </span>
      ) : !url ? <span className="text-ui-sm text-muted">Loading {alt}…</span> : linked ? image : (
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
  const reach = useStore((s) => `${s.identityKey}:${s.reachChanges}:${s.terminalCacheEpoch}`)
  const source = typeof src === 'string' ? src : ''
  const asleep = useStore((s) => run && !!s.runs[run.id]?.asleep_since)
  if (asleep && source.replace(local, '').startsWith('/tmp/')) {
    return <span className="text-ui-sm text-muted">{alt || 'Image'} · Resume the session to load this picture.</span>
  }
  return <Picture key={`${reach}:${run?.id}:${run?.linked}:${source}`} src={source} alt={alt || 'Image'} run={run} />
}
