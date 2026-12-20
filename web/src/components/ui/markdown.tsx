import { createContext, memo, useContext, useLayoutEffect, useMemo, useRef } from 'react'
import type * as React from 'react'
import { javascript } from '@codemirror/lang-javascript'
import { json } from '@codemirror/lang-json'
import { python } from '@codemirror/lang-python'
import { StreamLanguage, type Language } from '@codemirror/language'
import { go } from '@codemirror/legacy-modes/mode/go'
import { rust } from '@codemirror/legacy-modes/mode/rust'
import { shell } from '@codemirror/legacy-modes/mode/shell'
import { toml } from '@codemirror/legacy-modes/mode/toml'
import { yaml } from '@codemirror/legacy-modes/mode/yaml'
import { classHighlighter, highlightCode } from '@lezer/highlight'
import type { Element, ElementContent, Root } from 'hast'
import { lexer, Marked } from 'marked'
import ReactMarkdown, { type Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import remarkMath from 'remark-math-extended'
import type {} from 'remark-parse'
import type { Processor } from 'unified'
import { ChatImage, chatUrlTransform, LinkedImage } from '@/components/ui/chat-image'
import { FileCode } from '@/components/icons'
import { Code, CodeBlock, codeWell } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Diagram, Equation } from '@/components/ui/rich-blocks'
import { playEntrance, type Entrance } from '@/lib/motion'
import { routeFromQuery } from '@/lib/url-state'
import { cn } from '@/lib/utils'
import { FileLink } from '@/routes/files/path-link'
import { findPaths, parsePath } from '@/routes/files/paths'
import { useStore } from '@/store'
import type { Route } from '@/store/ui'

const stream = (mode: Parameters<typeof StreamLanguage.define>[0]) => () => StreamLanguage.define(mode)

const languages: Record<string, () => Language> = {
  js: () => javascript().language,
  jsx: () => javascript({ jsx: true }).language,
  ts: () => javascript({ typescript: true }).language,
  tsx: () => javascript({ typescript: true, jsx: true }).language,
  json: () => json().language,
  py: () => python().language,
  go: stream(go),
  rs: stream(rust),
  sh: stream(shell),
  toml: stream(toml),
  yaml: stream(yaml),
}

const aliases: Record<string, string> = {
  javascript: 'js',
  typescript: 'ts',
  python: 'py',
  golang: 'go',
  rust: 'rs',
  bash: 'sh',
  shell: 'sh',
  zsh: 'sh',
  console: 'sh',
  yml: 'yaml',
}

const loaded = new Map<string, Language>()

function languageFor(name: string): Language | undefined {
  const key = aliases[name] ?? name
  const make = languages[key]
  if (!make) return undefined
  let language = loaded.get(key)
  if (!language) {
    language = make()
    loaded.set(key, language)
  }
  return language
}

export function Highlighted({ code, lang }: { code: string; lang: string }) {
  const parts = useMemo(() => {
    const language = languageFor(lang)
    if (!language) return null
    const out: React.ReactNode[] = []
    highlightCode(code, language.parser.parse(code), classHighlighter, (text, classes) => {
      out.push(classes ? <span key={out.length} className={classes}>{text}</span> : text)
    }, () => out.push('\n'))
    return out
  }, [code, lang])
  return <>{parts ?? code}</>
}

/** Opens a dashboard route a link names; a surface such as the assistant's phone sheet may close itself too. */
export const OpenRoute = createContext<(route: Route) => void>((route) => useStore.getState().navigate(route.name, route.params))

/** The route a same-origin dashboard link, such as `?run=<id>`, names. */
function dashboardRoute(href: string | undefined): Route | undefined {
  if (!href) return undefined
  let url: URL
  try {
    url = new URL(href, window.location.href)
  } catch {
    return undefined
  }
  if (url.origin !== window.location.origin || !(url.searchParams.has('run') || url.searchParams.has('page'))) return undefined
  const route = routeFromQuery(url.searchParams)
  const watch = url.searchParams.get('watch')
  return route.name === 'settings' && watch ? { ...route, params: { ...route.params, watch } } : route
}

export function Link({ href, children }: { href?: string; children?: React.ReactNode }) {
  const open = useContext(OpenRoute)
  const route = dashboardRoute(href)
  const className = 'text-accent underline-offset-2 hover:underline'
  if (!route) return <a href={href} target="_blank" rel="noreferrer" className={className}>{children}</a>
  return (
    <a
      href={href}
      className={className}
      onClick={(event) => {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return
        event.preventDefault()
        open(route)
      }}
    >
      {children}
    </a>
  )
}

const dashboardLink = /\[([^\]\n]+)\]\((\?[^)\s]+)\)/g

/** Plain text whose `[text](?run=...)` dashboard links open in the app; nothing else is read as markdown. */
export function LinkedText({ text }: { text: string }) {
  const parts: React.ReactNode[] = []
  let at = 0
  for (const match of text.matchAll(dashboardLink)) {
    parts.push(text.slice(at, match.index), <Link key={match.index} href={match[2]}>{match[1]}</Link>)
    at = match.index + match[0].length
  }
  parts.push(text.slice(at))
  return <>{parts}</>
}

// Reject currency before the math tokenizer claims the intervening links,
// pictures or inline code. Single dollars must hug the equation.
function chatMath(this: Processor) {
  remarkMath.call(this)
  const dollar = this.data('micromarkExtensions')?.at(-1)?.text?.[36]
  if (!dollar || Array.isArray(dollar)) return
  const tokenize = dollar.tokenize
  dollar.tokenize = function (effects, ok, nok) {
    const start = this.events.length
    return tokenize.call(this, effects, (next) => {
      const raw = this.sliceSerialize(this.events[start]![1])
      const digit = next !== null && next >= 48 && next <= 57
      return !raw.startsWith('$$') && (digit || /^\$\s|\s\$$|`/.test(raw)) ? nok(next) : ok(next)
    }, nok)
  }
}

const Plain = createContext(false)
const BlockSource = createContext('')

const CodeElement: Components['code'] = ({ className, children, node }) => {
  const plain = useContext(Plain)
  const source = useContext(BlockSource)
  const text = String(children ?? '')
  const lang = /language-([\w-]+)/.exec(className ?? '')?.[1]
  if (!lang && !text.includes('\n')) return <Code>{children}</Code>
  const code = text.replace(/\n$/, '')
  const kind = lang?.toLowerCase()
  if (kind === 'mermaid' || kind === 'math' || kind === 'latex' || kind === 'tex') {
    const offset = node?.position?.end.offset ?? source.length
    const raw = source.slice(node?.position?.start.offset, offset)
    if (className?.includes('math-inline')) {
      const display = raw.startsWith('$$')
      return <Equation key={raw} tex={text} source={raw} display={display} />
    }
    if (className?.includes('math-display')) {
      // The parser treats TeX on the opening $$ line as fence metadata.
      // Preserve it, and don't typeset even valid fragments before the close.
      const dollars = raw.startsWith('$$')
      if (dollars && !raw.slice(2).trimEnd().endsWith('$$')) return <CodeBlock>{raw}</CodeBlock>
      const opening = dollars ? raw.slice(2, raw.indexOf('\n')).trim() : ''
      // A closing pair on the last content line is part of the parsed body.
      const body = dollars ? text.trimEnd().replace(/\$\$$/, '') : text
      const tex = opening ? `${opening}\n${body}` : body
      return <Equation key={raw} tex={tex} source={raw} display lang="math" />
    }
    // A partial fence can already be valid Mermaid or TeX. Keep showing the
    // source until the closing fence arrives, even if the stream is interrupted.
    const fence = /^(`{3,}|~{3,})/.exec(raw)?.[1]
    const end = raw.slice(raw.lastIndexOf('\n') + 1).trim()
    if (fence && end.startsWith(fence) && /^(`+|~+)$/.test(end)) {
      return kind === 'mermaid'
        ? <Diagram key={code} source={code} />
        : <Equation key={code} tex={code} source={code} display lang={kind} />
    }
  }
  return <CodeFigure code={code} lang={lang} plain={plain} />
}

/** A fenced block: a head with its language and Copy, then the lines beside their numbers. */
function CodeFigure({ code, lang, plain }: { code: string; lang?: string; plain: boolean }) {
  const body = useRef<HTMLElement>(null)
  const lines = code.split('\n').length
  return (
    <figure data-slot="code-figure" className={cn(codeWell, 'overflow-hidden rounded-panel')}>
      <figcaption className="flex h-9 min-w-0 items-center gap-2 border-b border-seam pr-1 pl-3 text-ui-sm text-muted">
        <FileCode aria-hidden className="size-3.5 shrink-0" />
        <span className="min-w-0 flex-1 truncate font-code">{lang}</span>
        <CopyButton text={code} label="Copy the code" source={body} />
      </figcaption>
      <div className="flex overflow-x-auto py-2 font-code text-ui-sm leading-5">
        {lines > 1 && (
          <span aria-hidden className="sticky left-0 w-8.5 shrink-0 bg-soft text-right whitespace-pre text-muted select-none">
            {Array.from({ length: lines }, (_, line) => line + 1).join('\n')}
          </span>
        )}
        <pre className="flex-1 pr-3 pl-4 whitespace-pre text-text">
          <code ref={body} data-lang={lang}>{plain ? code : <Highlighted code={code} lang={lang ?? ''} />}</code>
        </pre>
      </div>
    </figure>
  )
}

const components: Components = {
  pre: ({ children }) => <>{children}</>,
  code: CodeElement,
  img: ChatImage,
  a: ({ href, children }) => {
    const file = href ? parsePath(href) : null
    const link = file ? <FileLink target={file} explicit>{children}</FileLink> : <Link href={href}>{children}</Link>
    return <LinkedImage.Provider value>{link}</LinkedImage.Provider>
  },
  data: ({ value, children }) => <FileLink target={parsePath(String(value))!}>{children}</FileLink>,
}

/** Wraps each path that prose or inline code names in a `data` element, which
 * renders as a FileLink. Links and code blocks keep their text. */
function markPaths(parent: Root | Element) {
  parent.children = parent.children.flatMap((child): ElementContent[] => {
    if (child.type === 'element' && child.tagName !== 'a') {
      if (child.tagName === 'pre') {
        // remark-math puts the display delimiters' position on the parent only.
        const code = child.children[0]
        if (code?.type === 'element') code.position ??= child.position
      } else if (child.tagName !== 'code' || !String(child.properties.className).includes('math-inline')) {
        markPaths(child)
      }
    }
    if (child.type !== 'text') return [child as ElementContent]
    const out: ElementContent[] = []
    let at = 0
    for (const match of findPaths(child.value)) {
      const path = child.value.slice(match.start, match.end)
      out.push(
        { type: 'text', value: child.value.slice(at, match.start) },
        { type: 'element', tagName: 'data', properties: { value: path }, children: [{ type: 'text', value: path }] },
      )
      at = match.end
    }
    out.push({ type: 'text', value: child.value.slice(at) })
    return out
  })
}

const rehypePaths = () => markPaths

const Block = memo(function Block({ source, open, components }: { source: string; open: boolean; components: Components }) {
  if (open && displayStart.exec(source)?.[1] === '\\[' && !source.trimEnd().endsWith('\\]')) return <CodeBlock>{source}</CodeBlock>
  return (
    <Plain.Provider value={open}>
      <BlockSource.Provider value={source}>
        <ReactMarkdown remarkPlugins={[remarkGfm, chatMath]} rehypePlugins={[rehypePaths]} components={components} urlTransform={components.img === ChatImage ? chatUrlTransform : undefined}>{source}</ReactMarkdown>
      </BlockSource.Provider>
    </Plain.Provider>
  )
})

const blockEnter: Entrance = { motion: { duration: '--duration-300', easing: '--ease-enter' }, rise: 6 }

// Keep multiline display math together even when a line looks like a Markdown
// heading, list item or paragraph break. Remark still parses the actual syntax.
const displayStart = /^ {0,3}(\$\$(?=[^$\n]*\n)|\\\[(?=[ \t]*\n))/
const blocksLexer = new Marked({ extensions: [{
  name: 'displayMath',
  level: 'block',
  start: (source) => source.search(/\n {0,3}(?:\$\$[^$\n]*|\\\[[ \t]*)\n/),
  tokenizer(source) {
    const delimiter = displayStart.exec(source)?.[1]
    if (!delimiter) return
    const close = delimiter === '$$' ? /\n[^$\n]*\$\$[ \t]*(?:\n|$)/ : /\n {0,3}\\\][ \t]*(?:\n|$)/
    const end = close.exec(source)
    // An unpaired opener (including a shell's $$) cannot own later paragraphs.
    const raw = end ? source.slice(0, end.index + end[0].length) : source.split(/\n[ \t]*\n/, 1)[0]!
    return { type: 'displayMath', raw }
  },
}] })

function splitBlocks(text: string) {
  const tokens = text.includes('$$') || text.includes('\\[') ? blocksLexer.lexer(text) : lexer(text)
  return tokens.map((token) => token.raw).filter((raw) => raw.trim())
}

/** While `live`, each block that appears after the first render fades in and rises, and code in the last block stays unhighlighted until another block follows. A `muted` text is the agent's own reasoning. `overrides` replaces how elements render; keep it stable, or every block renders again. */
export function Markdown({ text, live = false, muted = false, overrides }: { text: string; live?: boolean; muted?: boolean; overrides?: Components }) {
  const blocks = useMemo(() => splitBlocks(text), [text])
  const merged = useMemo(() => ({ ...components, ...overrides }), [overrides])
  const root = useRef<HTMLDivElement>(null)
  const shown = useRef<number | null>(null)
  useLayoutEffect(() => {
    const children = root.current?.children
    if (!children) return
    if (live && shown.current !== null) {
      for (let index = shown.current; index < children.length; index++) playEntrance(children[index]!, blockEnter)
    }
    shown.current = children.length
  })
  return (
    <div ref={root} data-slot="markdown" className={cn('markdown break-words', muted ? 'text-ui-sm text-muted' : 'text-prose text-text')}>
      {blocks.map((raw, index) => <Block key={index} source={raw} open={live && index === blocks.length - 1} components={merged} />)}
    </div>
  )
}
