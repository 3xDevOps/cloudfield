import { type ReactNode, useEffect, useRef, useState } from 'react'
import { closeBrackets, closeBracketsKeymap } from '@codemirror/autocomplete'
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands'
import { HighlightStyle, LanguageDescription, syntaxHighlighting } from '@codemirror/language'
import { languages } from '@codemirror/language-data'
import { searchKeymap } from '@codemirror/search'
import { Compartment, countColumn, EditorState, StateEffect, StateField, Transaction } from '@codemirror/state'
import {
  Decoration,
  drawSelection,
  EditorView,
  highlightActiveLineGutter,
  highlightSpecialChars,
  keymap,
  lineNumbers,
  MatchDecorator,
  rectangularSelection,
  ViewPlugin,
  type DecorationSet,
  type ViewUpdate,
} from '@codemirror/view'
import { tags } from '@lezer/highlight'
import { Callout } from '@/components/ui/callout'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { FilePatch } from '@/routes/diff/patch-view'
import { parsePatch } from '@/routes/diff/parse'
import { pressed, wordWrap } from '@/routes/files/pane'
import type { FileTarget } from '@/routes/files/paths'
import { baseName, sourceKey, type WorkspaceSource } from '@/routes/files/sources'
import { TextMenu, textMenu } from '@/routes/files/text-menu'
import { plainAbove } from '@/routes/files/viewers/registry'
import { useStore } from '@/store'

export const editorHighlight = HighlightStyle.define([
  { tag: [tags.keyword, tags.modifier], color: 'var(--accent-text)' },
  { tag: tags.heading, color: 'var(--accent-text)', fontWeight: '600' },
  { tag: [tags.link, tags.url, tags.propertyName, tags.labelName], color: 'var(--accent-text)' },
  { tag: [tags.string, tags.regexp, tags.inserted], color: 'var(--syntax-string)' },
  { tag: [tags.number, tags.bool, tags.null, tags.atom, tags.escape, tags.unit, tags.constant(tags.name), tags.changed], color: 'var(--syntax-constant)' },
  { tag: [tags.comment, tags.quote], color: 'var(--text-muted)', fontStyle: 'italic' },
  { tag: [tags.operator, tags.punctuation, tags.meta], color: 'var(--text-muted)' },
  {
    tag: [tags.typeName, tags.className, tags.namespace, tags.macroName, tags.function(tags.variableName), tags.function(tags.propertyName), tags.function(tags.definition(tags.variableName))],
    color: 'var(--syntax-function)',
  },
  { tag: [tags.invalid, tags.deleted], color: 'var(--syntax-invalid)' },
  { tag: tags.strong, fontWeight: '600' },
  { tag: tags.emphasis, fontStyle: 'italic' },
  { tag: tags.strikethrough, textDecoration: 'line-through' },
])

export const editorTheme = EditorView.theme({
  '&': { height: '100%', fontSize: '12px', backgroundColor: 'var(--canvas)', color: 'var(--text)' },
  '.cm-scroller': { overflow: 'auto', fontFamily: 'var(--font-code)' },
  '.cm-content': { padding: '8px 0', minHeight: '100%' },
  '.cm-line': { padding: '0 12px', lineHeight: '20px' },
  '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--text)' },
  // Opaque, so text scrolled sideways under the line numbers does not show through them.
  '.cm-gutters': { backgroundColor: 'var(--canvas)', border: 'none', color: 'var(--icon-faint)' },
  // Room between the numbers and the first glyph of text scrolled sideways, which would read as a stray character.
  '.cm-lineNumbers .cm-gutterElement': { paddingRight: '8px' },
  '.cm-activeLineGutter': { backgroundColor: 'transparent', color: 'var(--text)' },
  '.cm-activeLine': { backgroundColor: 'color-mix(in srgb, var(--hover) 60%, transparent)' },
  // Selected text is sky, as in the terminal; --selection is the fill of a selected row, too faint to show a range.
  '.cm-selectionBackground, &.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground': {
    backgroundColor: 'color-mix(in srgb, var(--accent-mark) var(--tone-ring), transparent)',
  },
  '.cm-line.cm-marked-line': { backgroundColor: 'var(--selection)' },
  '.cm-panels': { backgroundColor: 'var(--chrome)', color: 'var(--text)', borderColor: 'var(--seam)' },
  '@media (pointer: coarse)': {
    '.cm-panels': { maxHeight: '60%', overflowY: 'auto' },
    '.cm-panels .cm-panel.cm-search': { display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px', padding: '8px', fontSize: '13px' },
    '.cm-panels .cm-panel.cm-search > *': { margin: '0' },
    '.cm-panels .cm-panel.cm-search .cm-textfield': { boxSizing: 'border-box', minWidth: '0', maxWidth: '100%', height: '44px', fontSize: '16px', backgroundColor: 'var(--canvas)', color: 'var(--text)', border: '1px solid var(--control-border)' },
    '.cm-panels .cm-panel.cm-search .cm-textfield[name=search]': { order: '-2', width: 'calc(100% - 50px)' },
    '.cm-panels .cm-panel.cm-search .cm-button': { minWidth: '44px', minHeight: '44px', padding: '0 8px', fontSize: '13px', background: 'var(--raised)', color: 'var(--text)', border: '1px solid var(--seam)' },
    '.cm-panels .cm-panel.cm-search label': { display: 'inline-flex', alignItems: 'center', gap: '4px', minHeight: '44px', fontSize: '13px' },
    '.cm-panels .cm-panel.cm-search input[type=checkbox]': { width: '18px', height: '18px' },
    '.cm-panels .cm-panel.cm-search button[name=close]': { position: 'static', order: '-1', minWidth: '44px', minHeight: '44px' },
  },
})

const markAt = StateEffect.define<number | null>()
const lineMark = Decoration.line({ class: 'cm-marked-line' })

/** The start of the line a link opened the file at. It follows edits. Like the caret's line, it is not marked while
 * text on it is selected, which its background would hide. */
const markedLine = StateField.define<number | null>({
  create: () => null,
  update(at, transaction) {
    for (const effect of transaction.effects) if (effect.is(markAt)) return effect.value
    return at === null ? null : transaction.newDoc.lineAt(transaction.changes.mapPos(at)).from
  },
  provide: (field) =>
    EditorView.decorations.compute([field, 'selection'], (state) => {
      const at = state.field(field)
      if (at === null) return Decoration.none
      const line = state.doc.lineAt(at)
      const selected = state.selection.ranges.some((range) => !range.empty && range.from <= line.to && range.to > line.from)
      return selected ? Decoration.none : Decoration.set(lineMark.range(at))
    }),
})

const caretLine = Decoration.line({ class: 'cm-activeLine' })

/** highlightActiveLine, but not while text is selected: a line's background paints over the selection. */
const activeLine = EditorView.decorations.compute(['selection'], ({ doc, selection }) =>
  selection.ranges.some((range) => !range.empty) ? Decoration.none : Decoration.set(selection.ranges.map((range) => caretLine.range(doc.lineAt(range.head).from)), true))

const language = new Compartment()

const indents = new MatchDecorator({
  regexp: /^[ \t]+/g,
  // Hanging, not padding, which would move the edge tab stops are measured from.
  decorate: (add, from, _to, match, view) => add(from, from, Decoration.line({ attributes: { style: `text-indent: min(${countColumn(match[0], view.state.tabSize)}ch, 50%) hanging` } })),
})

/** A wrapped line's later rows start under its text, not at its indent, and never past half the row. */
const indentWrapped = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet
    constructor(view: EditorView) {
      this.decorations = indents.createDeco(view)
    }
    update(update: ViewUpdate) {
      this.decorations = indents.updateDeco(update, this.decorations)
    }
  },
  { decorations: (plugin) => plugin.decorations },
)

const wrapping = new Compartment()
const wrapped = (on: boolean) => (on ? [EditorView.lineWrapping, indentWrapped] : [])

/** Long lines wrap while the member's word wrap is on; a change reconfigures
 * the editor in place, so its caret, scroll and history stay. Alt+Z answers
 * only in the editor's text, so every other field keeps the character macOS
 * types with it. */
export const wrapLines = () => [
  wrapping.of(wrapped(useStore.getState().editorWrap)),
  ViewPlugin.define(
    (view) => ({
      destroy: useStore.subscribe((state, previous) => {
        if (state.editorWrap !== previous.editorWrap) view.dispatch({ effects: wrapping.reconfigure(wrapped(state.editorWrap)) })
      }),
    }),
    {
      eventHandlers: {
        keydown(event) {
          if (!pressed(event, wordWrap)) return false
          useStore.getState().toggleEditorWrap()
          return true
        },
      },
    },
  ),
]

/** Each language's parser is a chunk of its own, fetched when a file needs it. */
export function languageFor(path: string) {
  const name = baseName(path).replace(/\.jsonc$/i, '.json')
  return LanguageDescription.matchFilename(languages, name) ?? LanguageDescription.matchFilename(languages, name.toLowerCase())
}

export function Notice({ children, alert = false }: { children: ReactNode; alert?: boolean }) {
  return (
    <p role={alert ? 'alert' : undefined} className={alert ? 'flex min-h-0 flex-1 items-center justify-center p-4 text-ui text-state-failed' : 'flex min-h-0 flex-1 items-center justify-center p-4 text-ui text-muted'}>
      {children}
    </p>
  )
}

export function EditableDocument({
  path,
  document,
  draft,
  canEdit,
  reveal,
  onChange,
  onSave,
  onView,
}: {
  path: string
  document?: { content: string; truncated: boolean; loading?: boolean }
  draft?: { content: string }
  canEdit: boolean
  /** The line to scroll to and mark. A new object asks again for the same line. */
  reveal?: FileTarget | null
  onChange: (content: string) => void
  onSave: () => void
  onView?: (view: EditorView | null) => void
}) {
  const host = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView | null>(null)
  const [mounted, setMounted] = useState<EditorView | null>(null)
  const syncing = useRef(false)
  const saveRef = useRef(onSave)
  saveRef.current = onSave
  const content = draft?.content ?? document?.content ?? ''

  useEffect(() => {
    if (!host.current || !document || document.loading || document.truncated) return
    const editor = new EditorView({
      state: EditorState.create({
        doc: content,
        extensions: [
          lineNumbers(),
          highlightActiveLineGutter(),
          highlightSpecialChars(),
          history(),
          drawSelection(),
          rectangularSelection(),
          syntaxHighlighting(editorHighlight),
          EditorView.contentAttributes.of({ 'aria-label': `Edit ${path}` }),
          closeBrackets(),
          language.of([]),
          keymap.of([...closeBracketsKeymap, ...defaultKeymap, ...historyKeymap, ...searchKeymap, indentWithTab, { key: 'Mod-s', run: () => { saveRef.current(); return true } }]),
          activeLine,
          markedLine,
          wrapLines(),
          textMenu,
          EditorView.editable.of(canEdit),
          // Without one a read-only editor takes no focus, and so none of its keys.
          EditorView.contentAttributes.of(canEdit ? {} : { tabindex: '0' }),
          EditorState.readOnly.of(!canEdit),
          editorTheme,
          EditorView.updateListener.of((update) => {
            if (update.docChanged && !syncing.current) onChange(update.state.doc.toString())
          }),
        ],
      }),
      parent: host.current,
    })
    view.current = editor
    setMounted(editor)
    onView?.(editor)
    return () => {
      onView?.(null)
      editor.destroy()
      view.current = null
      setMounted(null)
    }
  }, [canEdit, document?.loading, document?.truncated, onChange, path])

  useEffect(() => {
    const editor = view.current
    if (!editor) return
    const current = editor.state.doc.toString()
    if (current === content) return
    // Only the span that differs is replaced, so a file reread while it is
    // open keeps the caret and the marked line where they were. It stays out
    // of history: Undo must not take back what the agent wrote.
    let from = 0
    while (from < current.length && from < content.length && current[from] === content[from]) from++
    let to = current.length
    let end = content.length
    while (to > from && end > from && current[to - 1] === content[end - 1]) {
      to--
      end--
    }
    syncing.current = true
    editor.dispatch({ changes: { from, to, insert: content.slice(from, end) }, annotations: Transaction.addToHistory.of(false) })
    syncing.current = false
  }, [content])

  useEffect(() => {
    if (!mounted || mounted.state.doc.length > plainAbove) return
    let live = true
    void languageFor(path)?.load().then((support) => {
      if (live) mounted.dispatch({ effects: language.reconfigure(support) })
    }, () => {})
    return () => {
      live = false
    }
  }, [mounted, path])

  useEffect(() => {
    if (!mounted || !reveal) return
    if (reveal.line) {
      const { doc } = mounted.state
      const line = doc.line(Math.min(reveal.line, doc.lines))
      // The server cuts a long line around its match, so the match is found through the cut.
      const cut = reveal.match ? line.text.indexOf(reveal.match.text) : -1
      const anchor = cut >= 0 ? line.from + cut + reveal.match!.start : Math.min(line.from + Math.max(reveal.column ?? 1, 1) - 1, line.to)
      mounted.dispatch({
        selection: { anchor, head: cut >= 0 ? line.from + cut + reveal.match!.end : anchor },
        effects: [markAt.of(line.from), EditorView.scrollIntoView(anchor, { y: 'center' })],
      })
    }
    mounted.focus()
  }, [mounted, reveal])

  if (!document || document.loading) return <Notice>Loading file…</Notice>
  if (document.truncated) return <Notice>The server returned an incomplete file. Reload before editing.</Notice>
  return (
    <>
      <div ref={host} className="min-h-0 flex-1 overflow-hidden" aria-label="File editor" />
      <TextMenu view={mounted} find />
    </>
  )
}

export function DiffDocument({ selection, client, epoch }: { selection: WorkspaceSource & { path: string }; client: Api; epoch: number }) {
  const key = sourceKey(selection, selection.path)
  const state = useStore((s) => s.fileDiffs[key])
  const setFileDiff = useStore((s) => s.setFileDiff)
  const identityEpoch = useStore((s) => s.identityEpoch)
  const requestID = useRef(0)
  const stored = useStore((s) => s.diffWrap)
  const coarse = useMediaQuery(coarsePointer)
  const wrap = stored ?? coarse
  useEffect(() => {
    if (state || !selection.runID) return
    setFileDiff(key, { patch: '', truncated: false, loading: true, error: undefined })
    const pending = useStore.getState().fileDiffs[key]
    const requestToken = ++requestID.current
    const requestIdentityEpoch = identityEpoch
    const stale = () =>
      requestID.current !== requestToken ||
      useStore.getState().identityEpoch !== requestIdentityEpoch ||
      useStore.getState().fileDiffs[key] !== pending
    void client.filesDiff(selection.runID, selection.path, selection.repo)
      .then((result) => {
        if (!stale()) setFileDiff(key, { ...result, loading: false, error: undefined })
      })
      .catch((err) => {
        if (!stale()) setFileDiff(key, { patch: '', truncated: false, loading: false, error: message(err) })
      })
  }, [client, epoch, identityEpoch, key, selection.path, selection.repo, selection.runID, setFileDiff, state])
  if (!state || state.loading) return <Notice>Loading diff…</Notice>
  if (state.error) return <Notice alert>{state.error}</Notice>
  const files = parsePatch(state.patch)
  return (
    <div className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain pb-2">
      {state.truncated && (
        <Callout tone="warning" className="m-2">The server returned an incomplete diff. Refresh before reviewing it.</Callout>
      )}
      {files.length === 0 ? <Notice>No changes.</Notice> : files.map((file) => <FilePatch key={file.path} file={file} wrap={wrap} lineNumbers card />)}
    </div>
  )
}
