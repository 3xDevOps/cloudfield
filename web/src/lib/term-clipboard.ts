import type { Terminal } from '@xterm/xterm'
import { toast } from 'sonner'

/**
 * Terminal clipboard wiring, shared by the run terminal and the workspace
 * shell pane. Plain paste is deliberately left to xterm/the browser: unlike
 * an async clipboard read, the native paste event continues to work on
 * Windows when clipboard-read permission is absent.
 *
 * Image clipboard data is the one exception. Browsers do not make image
 * files available to xterm, so a registered image handler claims native
 * image paste events and receives the actual File objects. Text-only paste
 * events are never claimed.
 */

export type ClipboardImageHandler = (files: File[]) => Promise<void>

type TerminalInput = HTMLTextAreaElement & {
  addEventListener: HTMLTextAreaElement['addEventListener']
}

type Registration = {
  handler: ClipboardImageHandler
  input: TerminalInput | null
  onPaste: (event: Event) => void
}

const registrations = new WeakMap<Terminal, Registration>()

const IMAGE_TYPES: Record<string, true> = {
  'image/png': true,
  'image/jpeg': true,
  'image/gif': true,
  'image/webp': true,
}

type CopyTarget = { term: Terminal; host: HTMLElement }

// Most recently used last.
const copyTargets: CopyTarget[] = []

/**
 * Native copy reaches xterm only while its own input has the focus, so this
 * serves the copies xterm did not handle.
 */
export function registerTerminalCopy(term: Terminal, host: HTMLElement): () => void {
  const entry: CopyTarget = { term, host }
  const forget = () => {
    const at = copyTargets.indexOf(entry)
    if (at !== -1) copyTargets.splice(at, 1)
  }
  const used = () => {
    forget()
    copyTargets.push(entry)
  }
  const onCopy = (rawEvent: Event) => {
    const event = rawEvent as ClipboardEvent
    const target = event.target
    if (event.defaultPrevented || !event.clipboardData) return
    if (
      target instanceof HTMLElement &&
      (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)
    ) return
    if (document.getSelection()?.isCollapsed === false) return
    const tile = document.activeElement?.closest('[data-tile]')
    const eligible = copyTargets.filter(
      (other) =>
        (!tile || tile === other.host.closest('[data-tile]')) &&
        other.host.getClientRects().length > 0 &&
        !other.host.closest('[inert]') &&
        other.term.hasSelection(),
    )
    if (eligible.at(-1) !== entry) return
    event.clipboardData.setData('text/plain', term.getSelection())
    event.preventDefault()
  }
  copyTargets.push(entry)
  host.addEventListener('focusin', used)
  const onSelection = term.onSelectionChange(() => {
    if (term.hasSelection()) used()
  })
  document.addEventListener('copy', onCopy)
  return () => {
    host.removeEventListener('focusin', used)
    onSelection.dispose()
    document.removeEventListener('copy', onCopy)
    forget()
  }
}

function terminalInput(term: Terminal): TerminalInput | null {
  const input = (term as Terminal & { textarea?: HTMLTextAreaElement | null }).textarea
  return input ?? null
}

function isImageType(type: string): boolean {
  return IMAGE_TYPES[type.toLowerCase()] === true
}

function imageFiles(data: DataTransfer | null): File[] {
  return clipboardFiles(data, isImageType)
}

export function clipboardFiles(data: DataTransfer | null, accept: (type: string) => boolean = () => true): File[] {
  if (!data) return []
  const files = Array.from(data.files ?? []).filter((file) => accept(file.type))
  if (files.length) return files

  // Some Chromium clipboard providers expose the image only as a DataTransfer
  // item, not through `files`.
  return Array.from(data.items ?? [])
    .filter((item) => item.kind === 'file' && accept(item.type))
    .map((item) => item.getAsFile())
    .filter((file): file is File => file !== null)
}

function errorMessage(error: unknown): string {
  if (typeof error === 'object' && error !== null && 'message' in error) {
    const message = error.message
    if (typeof message === 'string' && message) return message
  }
  return 'clipboard access was denied'
}

function reportPasteFailure(detail: string): void {
  toast.error(`Paste unavailable: ${detail}`)
}

async function dispatchImages(handler: ClipboardImageHandler, files: File[]): Promise<void> {
  try {
    await handler(files)
  } catch (error) {
    toast.error(`Pasting image failed: ${errorMessage(error)}`)
  }
}

/**
 * Register the image half of terminal clipboard handling.
 *
 * The listener is capture-phase so it runs before xterm's own paste listener.
 * It claims only native paste events containing supported image files; plain
 * text remains native. A second registration for the same terminal replaces
 * the first one, which prevents stale run/target handlers from surviving a
 * terminal reuse.
 */
export function registerClipboardImages(
  term: Terminal,
  handler: ClipboardImageHandler,
): () => void {
  const previous = registrations.get(term)
  previous?.input?.removeEventListener('paste', previous.onPaste, true)
  const input = terminalInput(term)
  const registration: Registration = {
    handler,
    input,
    onPaste: () => {},
  }
  registration.onPaste = (rawEvent) => {
    const event = rawEvent as ClipboardEvent
    const files = imageFiles(event.clipboardData)
    if (!files.length) return

    event.preventDefault()
    event.stopImmediatePropagation()
    void dispatchImages(registration.handler, files)
  }
  input?.addEventListener('paste', registration.onPaste, true)
  registrations.set(term, registration)

  let active = true
  return () => {
    if (!active) return
    active = false
    input?.removeEventListener('paste', registration.onPaste, true)
    if (registrations.get(term) === registration) registrations.delete(term)
  }
}

/**
 * The clipboard half of xterm's key handling, returned as a predicate rather
 * than installed directly: xterm keeps one custom key handler, and the host
 * composes this with the zoom and find shortcuts.
 */
export function clipboardKeys(term: Terminal): (ev: KeyboardEvent) => boolean {
  return (ev) => {
    if (ev.type !== 'keydown') return true
    if (
      ev.ctrlKey &&
      ev.shiftKey &&
      !ev.altKey &&
      !ev.metaKey &&
      ev.code === 'KeyC'
    ) {
      ev.preventDefault()
      void copySelection(term)
      return false
    }
    if (
      ev.ctrlKey &&
      ev.shiftKey &&
      !ev.altKey &&
      !ev.metaKey &&
      ev.code === 'KeyV'
    ) {
      // Keep the native event alive. This is the critical Windows path:
      // read()/readText() may be denied or absent, while xterm's paste event
      // still has access to the clipboard. A registered capture listener
      // claims image events; text remains native and cannot be delivered twice.
      return true
    }
    if (
      ev.ctrlKey &&
      !ev.shiftKey &&
      !ev.altKey &&
      !ev.metaKey &&
      ev.code === 'KeyC' &&
      term.hasSelection()
    ) {
      // A selection means the user wants it copied. Without one, Ctrl+C is
      // the interrupt and must reach the terminal untouched.
      ev.preventDefault()
      void copySelection(term)
      return false
    }
    return true
  }
}

/** Copy the terminal's selection, reporting whether it reached a clipboard. */
export async function copySelection(term: Terminal): Promise<boolean> {
  const text = term.getSelection()
  if (!text) {
    toast.error('Nothing selected: drag over text to select it, or use Copy screen')
    return false
  }
  return copyTerminalText(text)
}

/**
 * Copy the rows on screen. A drag selection is what copy normally needs, and
 * touch has no drag over a terminal, so this is how a phone gets the output
 * it is looking at out of the terminal. An empty screen says so rather than
 * leaving a tap with no answer at all.
 */
export async function copyScreen(term: Terminal): Promise<boolean> {
  const buffer = term.buffer.active
  const lines: string[] = []
  for (let row = 0; row < term.rows; row++) {
    const y = buffer.viewportY + row
    const line = buffer.getLine(y)
    const next = row + 1 < term.rows ? buffer.getLine(y + 1) : undefined
    const wrapsOn = next?.isWrapped
    // A wide character that did not fit leaves a blank cell before the wrap, which xterm's own copy drops too.
    const pushedOn = wrapsOn && next?.getCell(0)?.getWidth() === 2 && line?.getCell(term.cols - 1)?.getChars() === ''
    const text = line?.translateToString(!wrapsOn, 0, pushedOn ? term.cols - 1 : undefined) ?? ''
    if (line?.isWrapped && lines.length) lines[lines.length - 1] += text
    else lines.push(text)
  }
  while (lines.length > 0 && lines[lines.length - 1] === '') lines.pop()
  const text = lines.join('\n')
  if (!text) {
    toast.error('Nothing to copy: this screen is empty')
    return false
  }
  return copyTerminalText(text)
}

export async function copyTerminalText(text: string): Promise<boolean> {
  if (!text) return false
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Denied at call time; the execCommand fallback is the page's only
      // other route to the clipboard.
    }
  }

  const previousFocus = document.activeElement
  const helper = document.createElement('textarea')
  helper.value = text
  helper.setAttribute('readonly', '')
  helper.style.position = 'fixed'
  helper.style.opacity = '0'
  document.body.appendChild(helper)
  helper.select()
  let copied = false
  try {
    copied = document.execCommand('copy')
  } catch {
    copied = false
  }
  helper.remove()
  if (previousFocus instanceof HTMLElement && previousFocus.isConnected) previousFocus.focus()
  if (!copied) toast.error('Copy unavailable: allow clipboard access or use your browser copy command')
  return copied
}

type ClipboardItemLike = {
  types: readonly string[]
  getType: (type: string) => Promise<Blob>
}

function fileExtension(type: string): string {
  return type === 'image/jpeg' ? 'jpg' : type.slice('image/'.length)
}

async function filesFromItems(items: readonly ClipboardItemLike[]): Promise<File[]> {
  const files: File[] = []
  for (const item of items) {
    const type = item.types.find(isImageType)
    if (!type) continue
    const blob = await item.getType(type)
    files.push(new File([blob], `clipboard.${fileExtension(type)}`, { type }))
  }
  return files
}

/**
 * Paste from the toolbar (or another explicit UI action). Images are read
 * first when the image-capable API exists; text is the fallback. `preferText`
 * reverses that for a terminal that cannot take images, since an Office copy
 * carries a picture of its text too. The optional
 * handler is useful while a UI is transitioning between targets, while a
 * registered handler is used by default.
 */
export async function pasteClipboard(
  term: Terminal,
  imageHandler?: ClipboardImageHandler,
  { preferText = false } = {},
): Promise<void> {
  const handler = imageHandler ?? registrations.get(term)?.handler
  const registration = registrations.get(term)
  term.focus()
  const clipboard = navigator.clipboard
  if (!clipboard) {
    reportPasteFailure('use Ctrl+V in the terminal or allow clipboard access')
    return
  }

  let imageReadError: unknown = null
  if (clipboard.read) {
    try {
      const items = await clipboard.read()
      const textItem = preferText ? items.find((item) => item.types.includes('text/plain')) : undefined
      if (textItem) {
        term.paste(await (await textItem.getType('text/plain')).text())
        term.focus()
        return
      }
      const files = await filesFromItems(items)
      if (files.length) {
        if (!handler) {
          reportPasteFailure('no image handler is registered for this terminal')
          return
        }
        if (registrations.get(term) !== registration) return
        await dispatchImages(handler, files)
        term.focus()
        return
      }
    } catch (error) {
      imageReadError = error
    }
  }

  if (clipboard.readText) {
    try {
      const text = await clipboard.readText()
      if (text) term.paste(text)
      term.focus()
      return
    } catch (error) {
      reportPasteFailure(
        imageReadError
          ? `${errorMessage(imageReadError)}; use Ctrl+V in the terminal or allow clipboard access`
          : `${errorMessage(error)}; use Ctrl+V in the terminal or allow clipboard access`,
      )
      term.focus()
      return
    }
  }

  reportPasteFailure(
    imageReadError
      ? `${errorMessage(imageReadError)}; use Ctrl+V in the terminal or allow clipboard access`
      : 'this browser does not expose clipboard read; use Ctrl+V in the terminal',
  )
  term.focus()
}
