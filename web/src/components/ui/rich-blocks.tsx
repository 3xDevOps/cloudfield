import { useEffect, useRef, useState } from 'react'
import { ImageDialog } from '@/components/messages/message-images'
import { CodeBlock } from '@/components/ui/code'

// Only load the renderer selected by the message, never its JS, styles or fonts for ordinary prose.
const renderers = {
  mermaid: () => import('mermaid'),
  math: () => import('./typeset'),
}

function Source({ collapsed, source, lang }: { collapsed: boolean; source: string; lang: string }) {
  const code = <CodeBlock data-lang={lang}><code>{source}</code></CodeBlock>
  if (!collapsed) return code
  return (
    <details className="text-ui-sm text-muted">
      <summary className="cursor-pointer py-1 hover:text-text">Show source</summary>
      {code}
    </details>
  )
}

type DiagramImage = { src: string; width: number; height: number }

async function diagramImage(source: string) {
  // Use Mermaid's DOM-free renderer. Never mount its SVG, bind
  // interactions, or use a same-origin blob that can be opened as a document.
  const { render } = await renderers.mermaid()
  const { svg, width, height } = await render('diagram', source, {
    config: {
      deterministic: true,
      theme: 'auto',
      securityLevel: 'stricter',
      imageLabels: false,
      limits: { maxNodes: 150, maxEdges: 250, maxDepth: 12, maxLayoutWork: 50000, maxOutputLength: 500000 },
    },
  })
  if (!(width > 0 && height > 0 && width <= 10000 && height <= 10000 && width * height <= 8000000)) return
  if (/<(?:image|foreignObject|script)\b/i.test(svg)) return
  return { src: `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`, width, height }
}

export function Diagram({ source }: { source: string }) {
  const [image, setImage] = useState<DiagramImage>()
  const [open, setOpen] = useState(false)
  useEffect(() => {
    // Don't accept diagram-controlled configuration (front matter or init directives).
    if (source.length > 12000 || /^[ \t]*---[ \t]*$/m.test(source) || /%%\s*\{/.test(source)) return
    let active = true
    diagramImage(source).then((result) => {
      if (active) setImage(result)
    }, () => { /* Invalid diagrams stay as copyable source. */ })
    return () => { active = false }
  }, [source])
  return (
    <div className="min-w-0">
      {image && (
        <>
          <button type="button" aria-label="Open diagram full size" className="block w-full cursor-zoom-in rounded-control border border-seam bg-chrome p-3 hover:border-control" onClick={() => setOpen(true)}>
            <img {...image} alt="Mermaid diagram" className="mx-auto h-auto max-h-[60dvh] max-w-full object-contain" onError={() => setImage(undefined)} />
          </button>
          <ImageDialog url={open ? image.src : undefined} name="Mermaid diagram" onClose={() => setOpen(false)} />
        </>
      )}
      <Source collapsed={!!image} source={source} lang="mermaid" />
    </div>
  )
}

export function Equation({ tex, source, display, lang }: { tex: string; source: string; display: boolean; lang?: string }) {
  const target = useRef<HTMLSpanElement>(null)
  const [ready, setReady] = useState(false)
  const [show, setShow] = useState(false)
  useEffect(() => {
    if (!tex.trim() || tex.length > 4096) return
    let active = true
    renderers.math().then(({ typeset }) => {
      if (active && target.current && typeset(tex, display, target.current)) setReady(true)
    }, () => { /* Keep the source if the local chunk is unavailable. */ })
    return () => { active = false }
  }, [tex, display])
  const formula = <span ref={target} title={source} className={display ? 'block max-h-[70vh] overflow-auto' : 'inline-block max-w-full overflow-x-auto align-middle'} />
  if (!lang) return (
    <>
      {formula}
      {!ready ? source : display && (
        <span className="block text-ui-sm text-muted">
          <button type="button" className="cursor-pointer py-1 hover:text-text" aria-expanded={show} onClick={() => setShow(!show)}>{show ? 'Hide source' : 'Show source'}</button>
          {show && <code className="block overflow-auto whitespace-pre">{source}</code>}
        </span>
      )}
    </>
  )
  return (
    <div className="min-w-0">
      {formula}
      <Source collapsed={ready} source={source} lang={lang} />
    </div>
  )
}
