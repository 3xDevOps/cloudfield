import { useEffect, useRef } from 'react'
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { MergeView, unifiedMergeView } from '@codemirror/merge'
import { EditorState } from '@codemirror/state'
import { EditorView, keymap, lineNumbers } from '@codemirror/view'
import { useElementSize } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { editorTheme } from '@/routes/files/document'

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

/** The file on disk beside the member's edits: theirs read-only, mine
 * editable. A narrow pane shows mine with theirs inline. */
export function Compare({ mine, theirs, onChange }: { mine: string; theirs: string; onChange: (content: string) => void }) {
  const [measure, size] = useElementSize<HTMLDivElement>()
  const host = useRef<HTMLDivElement>(null)
  const latest = useRef({ mine, onChange })
  latest.current = { mine, onChange }
  const unified = size.width < sideBySide
  const measured = size.width > 0

  useEffect(() => {
    if (!host.current || !measured) return
    const shared = [lineNumbers(), editorTheme, compareTheme]
    const editable = [
      history(),
      keymap.of([...defaultKeymap, ...historyKeymap]),
      EditorView.contentAttributes.of({ 'aria-label': 'Your edits' }),
      EditorView.updateListener.of((update) => {
        if (update.docChanged) latest.current.onChange(update.state.doc.toString())
      }),
    ]
    if (unified) {
      const view = new EditorView({ parent: host.current, doc: latest.current.mine, extensions: [...shared, ...editable, unifiedMergeView({ original: theirs, mergeControls: false })] })
      return () => view.destroy()
    }
    const view = new MergeView({
      parent: host.current,
      a: { doc: theirs, extensions: [...shared, EditorState.readOnly.of(true), EditorView.editable.of(false), EditorView.contentAttributes.of({ 'aria-label': 'On disk' })] },
      b: { doc: latest.current.mine, extensions: [...shared, ...editable] },
    })
    return () => view.destroy()
  }, [measured, unified, theirs])

  return (
    <div ref={measure} className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 border-b border-seam text-ui-xs">
        <p className="flex-1 px-3 py-1 text-diff-del">On disk, read-only</p>
        <p className={cn('flex-1 px-3 py-1 text-diff-add', !unified && 'border-l border-seam')}>Your edits</p>
      </div>
      <div ref={host} className="min-h-0 flex-1 overflow-auto" />
    </div>
  )
}
