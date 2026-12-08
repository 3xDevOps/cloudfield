import { useContext, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { redo, redoDepth, selectAll, undo, undoDepth } from '@codemirror/commands'
import { openSearchPanel } from '@codemirror/search'
import type { EditorState } from '@codemirror/state'
import type { EditorView } from '@codemirror/view'
import { toast } from 'sonner'
import { Menu, MenuCheckboxItem, MenuContent, MenuItem, MenuSeparator, MenuShortcut, MenuTrigger } from '@/components/ui/menu'
import { copyText } from '@/lib/clipboard'
import { message } from '@/lib/format'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { formatKeys, mac } from '@/lib/keybindings'
import { GoToFile, goToFile, wordWrap } from '@/routes/files/pane'
import { useStore } from '@/store'

const selectedText = (state: EditorState) =>
  state.selection.ranges.filter((range) => !range.empty).map((range) => state.sliceDoc(range.from, range.to)).join(state.lineBreak)

const hint = (keys: string) => <MenuShortcut>{formatKeys(keys)}</MenuShortcut>

/** A text editor's right-click menu. A right click outside the selection
 * first moves the caret there. Shift and a right click keeps the browser's
 * own menu, and touch keeps its long-press menu. */
export function TextMenu({ view }: { view: EditorView | null }) {
  const [at, setAt] = useState<{ x: number; y: number } | null>(null)
  const coarse = useMediaQuery(coarsePointer)
  const openGoToFile = useContext(GoToFile)
  const wrap = useStore((s) => s.editorWrap)
  const toggleWrap = useStore((s) => s.toggleEditorWrap)

  useEffect(() => {
    if (!view || coarse) return
    const content = view.contentDOM
    let pointer = false
    const down = (event: MouseEvent) => {
      if (event.button !== 2) return
      pointer = true
      if (event.shiftKey) return
      const pos = view.posAtCoords({ x: event.clientX, y: event.clientY })
      if (pos !== null && !view.state.selection.ranges.some((range) => !range.empty && range.from <= pos && pos <= range.to)) view.dispatch({ selection: { anchor: pos } })
      // The browser would otherwise select the word under the pointer.
      event.preventDefault()
      view.focus()
    }
    const open = (event: MouseEvent) => {
      const fromPointer = pointer
      pointer = false
      if ((fromPointer && event.shiftKey) || (event as PointerEvent).pointerType === 'touch') return
      event.preventDefault()
      const caret = fromPointer ? null : view.coordsAtPos(view.state.selection.main.head)
      setAt(caret ? { x: caret.left, y: caret.bottom } : { x: event.clientX, y: event.clientY })
    }
    content.addEventListener('mousedown', down)
    content.addEventListener('contextmenu', open)
    return () => {
      content.removeEventListener('mousedown', down)
      content.removeEventListener('contextmenu', open)
    }
  }, [view, coarse])

  if (!view || !at) return null
  const { state } = view
  const selected = state.selection.ranges.some((range) => !range.empty)
  const editable = !state.readOnly
  const copy = () => copyText(selectedText(view.state), null, { quiet: true })
  const cut = async () => {
    const text = selectedText(view.state)
    if ((await copy()) && selectedText(view.state) === text) view.dispatch(view.state.replaceSelection(''), { userEvent: 'delete.cut', scrollIntoView: true })
  }
  const paste = async () => {
    try {
      const text = await navigator.clipboard.readText()
      view.dispatch(view.state.replaceSelection(text), { userEvent: 'input.paste', scrollIntoView: true })
    } catch (err) {
      toast.error(`Could not paste: ${typeof navigator.clipboard?.readText === 'function' ? message(err) : 'the browser gives this page no clipboard access'}`, {
        description: `Press ${formatKeys('$mod+V')} to paste instead.`,
      })
    }
  }

  // In the page's body: the editor's container query makes it the box a fixed anchor would be placed in.
  return createPortal(
    <Menu key={`${at.x},${at.y}`} open modal={false} onOpenChange={(open) => !open && setAt(null)}>
      <MenuTrigger asChild>
        <span aria-hidden className="pointer-events-none fixed size-0" style={{ left: at.x, top: at.y }} />
      </MenuTrigger>
      <MenuContent
        aria-label="Text actions"
        aria-labelledby={undefined}
        align="start"
        sideOffset={0}
        onCloseAutoFocus={(event) => {
          event.preventDefault()
          // An item that moved focus on purpose, into Find or Go to file, keeps it.
          if (!document.activeElement || document.activeElement === document.body) view.focus()
        }}
      >
        {editable && <MenuItem disabled={!selected} onSelect={() => void cut()}>Cut{hint('$mod+X')}</MenuItem>}
        <MenuItem disabled={!selected} onSelect={() => void copy()}>Copy{hint('$mod+C')}</MenuItem>
        {editable && <MenuItem onSelect={() => void paste()}>Paste{hint('$mod+V')}</MenuItem>}
        <MenuSeparator />
        <MenuItem onSelect={() => selectAll(view)}>Select all{hint('$mod+A')}</MenuItem>
        {editable && (
          <>
            <MenuSeparator />
            <MenuItem disabled={undoDepth(state) === 0} onSelect={() => undo(view)}>Undo{hint('$mod+Z')}</MenuItem>
            <MenuItem disabled={redoDepth(state) === 0} onSelect={() => redo(view)}>Redo{hint(mac ? '$mod+Shift+Z' : '$mod+Y')}</MenuItem>
          </>
        )}
        <MenuSeparator />
        <MenuItem onSelect={() => openSearchPanel(view)}>Find and replace{hint('$mod+F')}</MenuItem>
        {openGoToFile && (
          <MenuItem
            onSelect={() => {
              // Go to file returns focus to what had it when it opened.
              view.focus()
              openGoToFile()
            }}
          >
            Go to file{hint(goToFile)}
          </MenuItem>
        )}
        <MenuSeparator />
        <MenuCheckboxItem checked={wrap} onCheckedChange={toggleWrap}>Word wrap{hint(wordWrap)}</MenuCheckboxItem>
      </MenuContent>
    </Menu>,
    document.body,
  )
}
