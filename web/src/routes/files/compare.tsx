import { useEffect, useRef, useState } from 'react'
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { syntaxHighlighting } from '@codemirror/language'
import { getChunks, MergeView, unifiedMergeView } from '@codemirror/merge'
import { Compartment, EditorState } from '@codemirror/state'
import { EditorView, keymap, lineNumbers } from '@codemirror/view'
import { useElementSize } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { editorHighlight, editorTheme, languageFor, wrapLines } from '@/routes/files/document'
import { TextMenu, textMenu } from '@/routes/files/text-menu'
import { plainAbove } from '@/routes/files/viewers/registry'

/** Below this the two versions share one column. */
const sideBySide = 640

const compareTheme = EditorView.theme({
  '&.cm-merge-a .cm-changedLine, .cm-deletedChunk': { backgroundColor: 'var(--color-diff-del-bg)' },
  '&.cm-merge-b .cm-changedLine': { backgroundColor: 'var(--color-diff-add-bg)' },
  '&.cm-merge-a .cm-changedText, .cm-deletedChunk .cm-deletedText': { background: 'var(--color-diff-del-bg)' },
  '&.cm-merge-b .cm-changedText': { background: 'var(--color-diff-add-bg)' },
  '&.cm-merge-a .cm-changedLineGutter, .cm-deletedLineGutter': { background: 'var(--diff-del)' },
  '&.cm-merge-b .cm-changedLineGutter': { background: 'var(--diff-add)' },
  '.cm-deletedChunk': { paddingLeft: '12px' },
})

const language = new Compartment()

/** The file on disk beside the member's edits: theirs read-only, mine
 * editable. A narrow pane shows mine with theirs inline. */
export function Compare({ path, mine, theirs, onChange }: { path: string; mine: string; theirs: string; onChange: (content: string) => void }) {
  const [measure, size] = useElementSize<HTMLDivElement>()
  const host = useRef<HTMLDivElement>(null)
  const [mineView, setMineView] = useState<EditorView | null>(null)
  const latest = useRef({ mine, onChange })
  latest.current = { mine, onChange }
  const unified = size.width < sideBySide
  const measured = size.width > 0

  useEffect(() => {
    if (!host.current || !measured) return
    const shared = [lineNumbers(), syntaxHighlighting(editorHighlight), language.of([]), wrapLines(), editorTheme, compareTheme]
    const editable = [
      history(),
      textMenu,
      keymap.of([...defaultKeymap, ...historyKeymap]),
      EditorView.contentAttributes.of({ 'aria-label': 'Your edits' }),
      EditorView.updateListener.of((update) => {
        if (update.docChanged) latest.current.onChange(update.state.doc.toString())
      }),
    ]
    const view = unified
      ? new EditorView({ parent: host.current, doc: latest.current.mine, extensions: [...shared, ...editable, unifiedMergeView({ original: theirs, mergeControls: false })] })
      : new MergeView({
        parent: host.current,
        a: { doc: theirs, extensions: [...shared, EditorState.readOnly.of(true), EditorView.editable.of(false), EditorView.contentAttributes.of({ 'aria-label': 'On disk', tabindex: '0' })] },
        b: { doc: latest.current.mine, extensions: [...shared, ...editable] },
      })
    const edited = view instanceof MergeView ? view.b : view
    setMineView(edited)
    const first = getChunks(edited.state)?.chunks[0]
    if (first) edited.dispatch({ effects: EditorView.scrollIntoView(Math.min(first.fromB, edited.state.doc.length), { y: 'center' }) })
    let live = true
    if (Math.max(theirs.length, latest.current.mine.length) <= plainAbove) {
      void languageFor(path)?.load().then((support) => {
        if (live) for (const editor of view instanceof MergeView ? [view.a, view.b] : [view]) editor.dispatch({ effects: language.reconfigure(support) })
      }, () => {})
    }
    return () => {
      live = false
      setMineView(null)
      view.destroy()
    }
  }, [measured, unified, theirs, path])

  const swatch = (color: string) => <span aria-hidden className={cn('size-2 shrink-0 rounded-full', color)} />
  return (
    <div ref={measure} className="flex min-h-0 flex-1 flex-col">
      {unified ? (
        <div className="flex shrink-0 items-center gap-3 border-b border-seam px-3 py-1 text-ui-xs text-muted">
          <p className="flex items-center gap-1.5">{swatch('bg-diff-del')}On disk, read-only</p>
          <p className="flex items-center gap-1.5">{swatch('bg-diff-add')}Your edits</p>
        </div>
      ) : (
        <div className="flex shrink-0 border-b border-seam text-ui-xs text-muted">
          <p className="flex-1 border-l-2 border-diff-del px-3 py-1">On disk, read-only</p>
          <p className="flex-1 border-l-2 border-diff-add px-3 py-1">Your edits</p>
        </div>
      )}
      <div ref={host} className="min-h-0 flex-1 overflow-auto" />
      <TextMenu view={mineView} />
    </div>
  )
}
