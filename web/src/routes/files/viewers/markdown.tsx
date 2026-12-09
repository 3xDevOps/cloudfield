import { type MouseEvent, type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import type { Components } from 'react-markdown'
import { Link, Markdown } from '@/components/ui/markdown'
import { decodeBase64 } from '@/lib/base64'
import { cn, focusRing } from '@/lib/utils'
import { blobType, fileKind } from '@/routes/files/kinds'
import type { FileOps } from '@/routes/files/ops'
import { baseName, parentPath } from '@/routes/files/sources'
import { useObjectURL } from '@/routes/files/viewers/image'
import { askAbove } from '@/routes/files/viewers/registry'
import { useStore } from '@/store'

const here = 'https://checkout.invalid/'

const decode = (text: string) => {
  try {
    return decodeURIComponent(text)
  } catch {
    return text
  }
}

/** The path in the same checkout that a link or image source in the file at
 * `from` names, as GitHub reads it; null when it names another site. */
export function linkedPath(href: string, from: string): string | null {
  const dir = parentPath(from)
  let url: URL
  try {
    url = new URL(href, dir ? `${here}${dir}/` : here)
  } catch {
    return null
  }
  return `${url.origin}/` === here ? decode(url.pathname.slice(1)) : null
}

const slug = (text: string) => text.trim().toLowerCase().replace(/[^\p{L}\p{M}\p{N}\p{Pc} -]/gu, '').replace(/ /g, '-')

/** The element `#id` names: an element with that id, or the heading GitHub would give it. */
function anchor(root: HTMLElement, id: string): Element | undefined {
  const named = [id, `user-content-${id}`].map((name) => document.getElementById(name)).find((element) => element && root.contains(element))
  if (named) return named
  const seen = new Map<string, number>()
  return [...root.querySelectorAll('h1, h2, h3, h4, h5, h6')].find((heading) => {
    const base = slug(heading.textContent ?? '')
    const count = seen.get(base) ?? 0
    seen.set(base, count + 1)
    return (count ? `${base}-${count}` : base) === id
  })
}

type Picture = Blob | string | null

/** Reads the pictures one preview names: each path once, one at a time,
 * until askAbove bytes were read or a folder listing sizes the next one past it. */
function pictureReader(ops: () => FileOps) {
  const pictures = new Map<string, Promise<Picture>>()
  let queue: Promise<unknown> = Promise.resolve()
  let spent = 0
  return (file: string) => {
    const known = pictures.get(file)
    if (known) return known
    const listed = useStore.getState().trees[ops().key(parentPath(file))]?.entries.find((entry) => entry.name === baseName(file))?.size ?? 0
    const loaded = queue.then(async (): Promise<Picture> => {
      if (spent + listed > askAbove) return null
      const result = await ops().download(file)
      spent += result.size
      return fileKind(file) === 'svg'
        ? `data:image/svg+xml;base64,${result.content_base64}`
        : new Blob([decodeBase64(result.content_base64)], { type: blobType(file) })
    }).catch(() => null)
    queue = loaded
    pictures.set(file, loaded)
    return loaded
  }
}

/** A remote image, fetched without telling its site the dashboard's address. */
export function RemoteImage({ src, alt }: { src?: unknown; alt?: string }) {
  return typeof src === 'string' && src ? <img src={src} alt={alt} referrerPolicy="no-referrer" className="max-w-full" /> : alt
}

/** A Markdown file rendered. Relative links open the file they name in the
 * same source, and relative pictures are read with its download. */
export function MarkdownPreview({ path, text, ops, onOpen }: { path: string; text: string; ops: FileOps; onOpen: (path: string) => void }) {
  const root = useRef<HTMLDivElement>(null)
  const latest = useRef({ ops, onOpen })
  latest.current = { ops, onOpen }
  const [picture] = useState(() => pictureReader(() => latest.current.ops))
  const overrides = useMemo((): Components => ({
    a: ({ href, children }) => {
      if (href?.startsWith('#')) {
        const scroll = (event: MouseEvent) => {
          event.preventDefault()
          if (root.current) anchor(root.current, decode(href.slice(1)))?.scrollIntoView({ block: 'start' })
        }
        return <a href={href} className="text-accent underline-offset-2 hover:underline" onClick={scroll}>{children}</a>
      }
      const target = href && !href.startsWith('?') ? linkedPath(href, path) : null
      if (target === null) return <Link href={href}>{children}</Link>
      if (!target || target.endsWith('/')) return children
      const open = () => latest.current.onOpen(target)
      return (
        <span
          role="link"
          tabIndex={0}
          title={target}
          className={cn(focusRing, 'cursor-pointer rounded-control text-accent underline-offset-2 hover:underline')}
          onClick={open}
          onKeyDown={(event) => event.key === 'Enter' && open()}
        >
          {children}
        </span>
      )
    },
    img: ({ src, alt }) => {
      const target = typeof src === 'string' && src ? linkedPath(src, path) : null
      if (target === null) return <RemoteImage src={src} alt={alt} />
      const kind = fileKind(target)
      return kind === 'image' || kind === 'svg' ? <CheckoutImage path={target} alt={alt ?? ''} load={picture} /> : alt
    },
  }), [path, picture])
  return (
    <div ref={root} className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
      <div className="file-markdown mx-auto max-w-3xl"><Markdown text={text} overrides={overrides} /></div>
    </div>
  )
}

/** An image in the checkout, from an object URL typed by its extension, or a
 * data URL for SVG, so opened as a page it never runs with the dashboard's origin. */
function CheckoutImage({ path, alt, load }: { path: string; alt: string; load: (path: string) => Promise<Picture> }): ReactNode {
  const [loaded, setLoaded] = useState<Picture>()
  useEffect(() => {
    let live = true
    void load(path).then((picture) => live && setLoaded(picture))
    return () => {
      live = false
    }
  }, [path])
  const objectURL = useObjectURL(loaded instanceof Blob ? loaded : undefined)
  const url = typeof loaded === 'string' ? loaded : objectURL
  if (loaded === null) return alt
  return url && <img src={url} alt={alt} className="max-w-full" onError={() => setLoaded(null)} />
}
