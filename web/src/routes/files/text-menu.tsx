import { useContext, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { redo, redoDepth, selectAll, undo, undoDepth } from '@codemirror/commands'
import { openSearchPanel } from '@codemirror/search'
import { type EditorState, Prec } from '@codemirror/state'
import { type EditorView, ViewPlugin } from '@codemirror/view'
import { toast } from 'sonner'
import { Menu, MenuCheckboxItem, MenuContent, MenuItem, MenuSeparator, MenuShortcut, MenuTrigger } from '@/components/ui/menu'
import { message } from '@/lib/format'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { formatKeys, mac } from '@/lib/keybindings'
import { GoToFile, goToFile, wordWrap } from '@/routes/files/pane'
import { useStore } from '@/store'

type Point = { x: number; y: number }

const selectedText = (state: EditorState) =>
  state.selection.ranges.filter((range) => !range.empty).map((range) => state.sliceDoc(range.from, range.to)).join(state.lineBreak)

const hint = (keys: string) => <MenuShortcut>{formatKeys(keys)}</MenuShortcut>

/** Runs a clipboard call. One the browser refuses, or has no API for, says why and which key works instead. */
async function clipboard(verb: string, keys: string, call: () => Promise<void>) {
  try {
    await call()
    return true
  } catch (err) {
    // A TypeError is the API itself missing: a plain-HTTP address, or a browser without clipboard reading.
    toast.error(`Could not ${verb}: ${err instanceof TypeError ? 'the browser gives this page no clipboard access' : message(err)}`, {
      description: `Press ${formatKeys(keys)} to ${verb} instead.`,
    })
    return false
  }
}

const menuPlugin = ViewPlugin.fromClass(
  class {
    open: ((at: Point) => void) | null = null
    pointer = false
  },
  {
    eventHandlers: {
      mousedown(event, view) {
        // On macOS Control and a click is a right click.
        if (!this.open || !(event.button === 2 || (mac && event.button === 0 && event.ctrlKey))) return false
        this.pointer = true
        if (event.shiftKey) return false
        const pos = view.posAtCoords({ x: event.clientX, y: event.clientY })
        if (pos !== null && !view.state.selection.ranges.some((range) => !range.empty && range.from <= pos && pos <= range.to)) view.dispatch({ selection: { anchor: pos } })
        view.focus()
        return true
      },
      contextmenu(event, view) {
        const fromPointer = this.pointer
        this.pointer = false
        if (!this.open || (fromPointer && event.shiftKey) || (event as PointerEvent).pointerType === 'touch') return false
        const caret = fromPointer ? null : view.coordsAtPos(view.state.selection.main.head)
        this.open(caret ? { x: caret.left, y: caret.bottom } : { x: event.clientX, y: event.clientY })
        return true
      },
    },
  },
)

/** An editor's hook for its TextMenu. Ahead of CodeMirror's own mouse
 * handling, so a right click never starts a mouse selection; CodeMirror
 * leaves out widgets that give their events to the browser. */
export const textMenu = Prec.highest(menuPlugin)

/** A text editor's right-click menu. A right click outside the selection
 * first moves the caret there. Shift and a right click keeps the browser's
 * own menu, and touch keeps its long-press menu. */
export function TextMenu({ view, find = false }: { view: EditorView | null; find?: boolean }) {
  const [at, setAt] = useState<Point | null>(null)
  const coarse = useMediaQuery(coarsePointer)
  const openGoToFile = useContext(GoToFile)
  const wrap = useStore((s) => s.editorWrap)
  const toggleWrap = useStore((s) => s.toggleEditorWrap)

  useEffect(() => {
    const plugin = view?.plugin(menuPlugin)
    if (!plugin || coarse) return
    plugin.open = setAt
    return () => {
      plugin.open = null
    }
  }, [view, coarse])

  if (!view || !at) return null
  const { state } = view
  const selected = state.selection.ranges.some((range) => !range.empty)
  const editable = !state.readOnly
  const write = (verb: string, keys: string) => {
    const text = selectedText(view.state)
    return clipboard(verb, keys, () => navigator.clipboard.writeText(text))
  }
  const cut = async () => {
    const text = selectedText(view.state)
    if ((await write('cut', '$mod+X')) && selectedText(view.state) === text) view.dispatch(view.state.replaceSelection(''), { userEvent: 'delete.cut', scrollIntoView: true })
  }
  const paste = () =>
    clipboard('paste', '$mod+V', async () => {
      const text = await navigator.clipboard.readText()
      view.dispatch(view.state.replaceSelection(text), { userEvent: 'input.paste', scrollIntoView: true })
    })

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
        // Every label starts after Word wrap's check, as it does in a desktop editor's menu.
        className="[&_[role=menuitem]]:pl-7"
        onCloseAutoFocus={(event) => {
          event.preventDefault()
          // An item that moved focus on purpose, into Find or Go to file, keeps it.
          if (!document.activeElement || document.activeElement === document.body) view.focus()
        }}
      >
        {editable && <MenuItem disabled={!selected} onSelect={() => void cut()}>Cut{hint('$mod+X')}</MenuItem>}
        <MenuItem disabled={!selected} onSelect={() => void write('copy', '$mod+C')}>Copy{hint('$mod+C')}</MenuItem>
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
        {(find || openGoToFile) && <MenuSeparator />}
        {find && <MenuItem onSelect={() => openSearchPanel(view)}>Find and replace{hint('$mod+F')}</MenuItem>}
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
