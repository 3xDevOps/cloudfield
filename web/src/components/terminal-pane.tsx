import { useEffect, useLayoutEffect, useState, useRef } from 'react'
import type * as React from 'react'
import {
  Camera,
  ChevronDown,
  ChevronUp,
  ClipboardCopy,
  ClipboardPaste,
  ImageUp,
  Minus,
  Plus,
  RotateCcw,
  ScanText,
  Search,
  SlidersHorizontal,
  X,
} from '@/components/icons'
import type { XtermController } from '@/components/xterm-host'
import { Button } from '@/components/ui/button'
import { HeadTools } from '@/components/ui/head-tools'
import { Input } from '@/components/ui/input'
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuShortcut, MenuTrigger } from '@/components/ui/menu'
import { Spinner } from '@/components/ui/spinner'
import { type TerminalImageController, useTerminalImage } from '@/components/terminal-image'
import { TerminalKeys, useTextSizeStepper } from '@/components/terminal-keys'
import { ControlLight, type ControlAppearance } from '@/components/control-light'
import { type TerminalFit, useTerminalFit } from '@/components/terminal-fit'
import { useTerminalPan } from '@/components/terminal-pan'
import { coarsePointer, phoneScreen, useMediaQuery } from '@/lib/hooks'
import { formatKeys } from '@/lib/keybindings'
import { copyScreen, copySelection } from '@/lib/term-clipboard'
import { defaultTerminalFontSize, maxTerminalFontSize, minTerminalFontSize } from '@/lib/term-font'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

export interface TerminalReadSurface {
  copySelection(): void
  copyScreen(): void
  findNext(term: string): boolean | Promise<boolean>
  findPrevious(term: string): boolean | Promise<boolean>
  cancelFind(): void
  focus(): void
}

/** Keeps the menu open so the size can be stepped more than once. */
const stay = (event: Event) => event.preventDefault()

/** The clipboard fallback focuses a helper field, which the open menu's focus trap would refuse. */
const afterClose = (action: () => void) => () => window.setTimeout(action)

const keys = {
  find: formatKeys('Control+Shift+F'),
  smaller: formatKeys('$mod+-'),
  larger: formatKeys('$mod+='),
  reset: formatKeys('$mod+0'),
}

/** The text size, stepped from a menu that stays open so it can be stepped more than once. */
function SizeItems({ terminal, phone, fit }: { terminal: boolean; phone: boolean; fit: TerminalFit }) {
  const fontSize = useStore((state) => state.terminalFontSize)
  const setFontSize = useStore((state) => state.setTerminalFontSize)
  const stepper = useTextSizeStepper(fit)
  return phone ? (
    <>
      <MenuLabel>Text size {stepper.size}{stepper.fitWidth && ', fitted to width'}</MenuLabel>
      <MenuItem icon={<Minus />} disabled={!terminal || !stepper.canSmaller} onSelect={(event) => { stay(event); stepper.smaller() }}>Smaller text</MenuItem>
      <MenuItem icon={<Plus />} disabled={!terminal || !stepper.canLarger} onSelect={(event) => { stay(event); stepper.larger() }}>Larger text</MenuItem>
      <MenuItem icon={<RotateCcw />} disabled={!terminal || stepper.fitWidth} onSelect={(event) => { stay(event); stepper.fit() }}>Fit to width</MenuItem>
    </>
  ) : (
    <>
      <MenuLabel>Text size {fontSize}px</MenuLabel>
      <MenuItem icon={<Minus />} disabled={!terminal || fontSize <= minTerminalFontSize} onSelect={(event) => { stay(event); setFontSize(fontSize - 1) }}>
        Smaller text
        <MenuShortcut>{keys.smaller}</MenuShortcut>
      </MenuItem>
      <MenuItem icon={<Plus />} disabled={!terminal || fontSize >= maxTerminalFontSize} onSelect={(event) => { stay(event); setFontSize(fontSize + 1) }}>
        Larger text
        <MenuShortcut>{keys.larger}</MenuShortcut>
      </MenuItem>
      <MenuItem icon={<RotateCcw />} disabled={!terminal || fontSize === defaultTerminalFontSize} onSelect={(event) => { stay(event); setFontSize(defaultTerminalFontSize) }}>
        Reset text size
        <MenuShortcut>{keys.reset}</MenuShortcut>
      </MenuItem>
    </>
  )
}

/**
 * Find, Copy, Paste, Upload image and the text size on the surface, then every tool in the Terminal tools menu. Short
 * of room the surface ones fold in the order Upload, Paste, Copy, size; Find never folds.
 */
function TerminalTools({
  controller,
  image,
  phone,
  fit,
  readingSurface,
  onCaptures,
}: {
  controller: XtermController
  image: TerminalImageController
  phone: boolean
  fit: TerminalFit
  readingSurface?: React.RefObject<TerminalReadSurface | null>
  onCaptures?: (returnTo: HTMLElement | null) => void
}) {
  const trigger = useRef<HTMLButtonElement>(null)
  // Find's field keeps the keyboard; the closing menu must not hand it back to its trigger.
  const finding = useRef(false)
  const terminal = controller.terminal
  const fontSize = useStore((state) => state.terminalFontSize)
  const stepper = useTextSizeStepper(fit)
  const copy = () => {
    if (readingSurface) readingSurface.current?.copySelection()
    else if (terminal) void copySelection(terminal)
  }
  const paste = () => void image.pasteClipboard()
  const find = () => controller.setFindOpen(true)

  return (
    <div className="flex shrink-0 items-center gap-0.5">
      <Button variant="ghost" size="icon" label={readingSurface ? 'Find in recorded output' : 'Find'} hint={`Find / ${keys.find}`} aria-pressed={controller.findOpen} className="hidden @3xs/head:inline-flex" onClick={find}>
        <Search />
      </Button>
      <Button variant="ghost" size="icon" label="Copy selection" className="hidden @lg/head:inline-flex" aria-disabled={!terminal || undefined} onClick={() => { if (terminal) copy() }}>
        <ClipboardCopy />
      </Button>
      <Button variant="ghost" size="icon" label="Paste" className="hidden @xl/head:inline-flex" aria-disabled={!terminal || !!readingSurface || undefined} onClick={() => { if (terminal && !readingSurface) paste() }}>
        <ClipboardPaste />
      </Button>
      <Button variant="ghost" size="icon" label="Upload image" className="hidden @2xl/head:inline-flex" aria-disabled={!image.canUpload || undefined} onClick={() => { if (image.canUpload) image.openPicker() }}>
        <ImageUp />
      </Button>
      <Menu>
        <MenuTrigger asChild>
          <Button variant="ghost" size="sm" aria-label={`Text size ${phone ? stepper.size : `${fontSize}px`}`} className="hidden px-1.5 font-normal tabular-nums @md/head:inline-flex">
            {phone ? stepper.size : `${fontSize}px`}
          </Button>
        </MenuTrigger>
        <MenuContent align="end">
          <SizeItems terminal={!!terminal} phone={phone} fit={fit} />
        </MenuContent>
      </Menu>
      {/* Not modal: Find takes the keyboard into its field before the menu has finished closing. */}
      <Menu modal={false}>
        <MenuTrigger asChild>
          <Button ref={trigger} variant="ghost" size="icon" label="Terminal tools">
            <SlidersHorizontal />
          </Button>
        </MenuTrigger>
        <MenuContent align="end" className="md:w-60" onCloseAutoFocus={(event) => {
          if (!finding.current) return
          finding.current = false
          event.preventDefault()
        }}>
          <MenuItem icon={<Search />} onSelect={() => { finding.current = true; find() }}>
            {readingSurface ? 'Find in recorded output' : 'Find'}
            <MenuShortcut>{keys.find}</MenuShortcut>
          </MenuItem>
          <MenuSeparator />
          <SizeItems terminal={!!terminal} phone={phone} fit={fit} />
          <MenuSeparator />
          <MenuItem icon={<ClipboardCopy />} disabled={!terminal} onSelect={afterClose(copy)}>Copy selection</MenuItem>
          <MenuItem
            icon={<ScanText />}
            disabled={!terminal}
            onSelect={afterClose(() => {
              if (readingSurface) readingSurface.current?.copyScreen()
              else if (terminal) void copyScreen(terminal)
            })}
          >
            Copy screen
          </MenuItem>
          <MenuItem icon={<ClipboardPaste />} disabled={!terminal || !!readingSurface} onSelect={afterClose(paste)}>Paste</MenuItem>
          <MenuItem icon={<ImageUp />} disabled={!image.canUpload} onSelect={image.openPicker}>Upload image…</MenuItem>
          {onCaptures && (
            <>
              <MenuSeparator />
              <MenuItem icon={<Camera />} onSelect={() => onCaptures(trigger.current)}>Captures…</MenuItem>
            </>
          )}
        </MenuContent>
      </Menu>
    </div>
  )
}

function FindBar({
  search,
  onClose,
  onNavigate,
}: {
  search: (Pick<TerminalReadSurface, 'findNext' | 'findPrevious'> & { cancelFind?: () => void }) | null
  onClose: () => void
  onNavigate?: () => void
}) {
  const [term, setTerm] = useState('')
  const [missing, setMissing] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const request = useRef(0)

  useEffect(() => {
    input.current?.focus()
    input.current?.select()
  }, [])

  const find = async (direction: 'next' | 'previous') => {
    if (!search || !term) {
      setMissing(false)
      return
    }
    const revision = ++request.current
    const found = await (direction === 'next' ? search.findNext(term) : search.findPrevious(term))
    if (revision !== request.current) return
    if (found) onNavigate?.()
    setMissing(!found)
  }

  return (
    <div
      role="search"
      aria-label="Find terminal output"
      className="absolute top-2 right-2 z-20 flex w-[min(22rem,calc(100%-1rem))] animate-overlay-in items-center gap-0.5 rounded-panel bg-raised p-1 shadow-overlay motion-reduce:animate-none"
    >
      <Input
        ref={input}
        aria-label="Find in terminal"
        aria-invalid={missing || undefined}
        placeholder="Find"
        value={term}
        className="h-7 min-w-0 flex-1"
        onChange={(event) => {
          setTerm(event.target.value)
          request.current++
          search?.cancelFind?.()
          setMissing(false)
        }}
        onKeyDown={(event) => {
          if (event.key === 'Escape') {
            event.preventDefault()
            onClose()
            return
          }
          if (event.key !== 'Enter') return
          event.preventDefault()
          find(event.shiftKey ? 'previous' : 'next')
        }}
      />
      {missing && (
        <span
          role="status"
          className="shrink-0 whitespace-nowrap px-1 text-ui-sm text-state-failed"
        >
          No matches
        </span>
      )}
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        label="Find previous"
        onClick={() => find('previous')}
      >
        <ChevronUp />
      </Button>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        label="Find next"
        onClick={() => find('next')}
      >
        <ChevronDown />
      </Button>
      <Button type="button" variant="ghost" size="icon-sm" label="Close find" onClick={onClose}>
        <X />
      </Button>
    </div>
  )
}

export function TerminalPane({
  controller,
  className,
  children,
  toolbarEnd,
  imageTarget,
  imageTargetKey,
  imageUploadEnabled,
  writable = true,
  keys = true,
  replaying = false,
  scaled = false,
  surface,
  readingSurface,
  controlAppearance,
  takeoverProgress,
  tabs,
  notice,
  onCaptures,
  away,
}: {
  controller: XtermController
  className?: string
  children?: React.ReactNode
  toolbarEnd?: React.ReactNode
  /** Run ID for a run terminal or shell; omit for the member environment. */
  imageTarget?: string
  /** Active terminal identity, used to reject late uploads after tab changes. */
  imageTargetKey?: string
  imageUploadEnabled?: boolean
  /** Whether what is typed here reaches the shell. A mirror shows no keys. */
  writable?: boolean
  /** Whether a touch screen shows the key bar, which pads itself above the keyboard. */
  keys?: boolean
  /** Whether replay is still parsing and the terminal surface must stay hidden. */
  replaying?: boolean
  /** Draws the grid at the text size that fits the pane's width: for a desktop mirror, whose grid is its controller's. */
  scaled?: boolean
  /** Run-only overlay; the shared xterm host keeps its measured geometry. */
  surface?: React.ReactNode
  /** Redirect tools and mute input while the visible surface is recorded output. */
  readingSurface?: React.RefObject<TerminalReadSurface | null>
  /** Acknowledged local lease state; omitted on surfaces without shared control. */
  controlAppearance?: ControlAppearance
  takeoverProgress?: number
  tabs?: React.ReactNode
  notice?: React.ReactNode
  onCaptures?: (returnTo: HTMLElement | null) => void
  /** Hidden behind another terminal of the same frame, so its toolbar does not show. */
  away?: boolean
}) {
  const image = useTerminalImage({
    terminal: controller.terminal,
    imageTarget,
    imageTargetKey,
    imageUploadEnabled: readingSurface ? false : imageUploadEnabled,
    focusTerminal: controller.focusTerminal,
  })
  const coarse = useMediaQuery(coarsePointer)
  const phone = useMediaQuery(phoneScreen)
  useTerminalPan(controller.terminal, (phone || scaled) && !replaying && !readingSurface)
  const fit = useTerminalFit(controller.terminal, phone || scaled, scaled)
  // A modifier left armed after losing write access would turn the next
  // typed character into a control code nobody pressed.
  const clearModifiers = controller.clearModifiers
  const terminal = controller.terminal
  useEffect(() => {
    if (!writable || readingSurface) clearModifiers()
  }, [clearModifiers, readingSurface, writable])
  useLayoutEffect(() => {
    if (!terminal) return
    // Authority and replay still suppress all input. Reading only blocks DOM
    // input: the live parser must be able to answer terminal queries.
    terminal.options.disableStdin = !writable || replaying
    if (!writable || replaying || readingSurface) terminal.blur()
    const host = terminal.element?.parentElement
    if (!readingSurface || !host) return
    const block = (event: Event) => {
      event.preventDefault()
      event.stopImmediatePropagation()
    }
    const blur = () => terminal.blur()
    const events = ['keydown', 'keypress', 'keyup', 'beforeinput', 'input', 'paste', 'compositionstart', 'compositionupdate', 'compositionend']
    for (const event of events) host.addEventListener(event, block, true)
    host.addEventListener('focus', blur, true)
    return () => {
      for (const event of events) host.removeEventListener(event, block, true)
      host.removeEventListener('focus', blur, true)
    }
  }, [terminal, writable, replaying, readingSurface])
  const closeFind = () => {
    if (readingSurface) {
      readingSurface.current?.cancelFind()
      readingSurface.current?.focus()
    } else controller.focusTerminal()
    controller.setFindOpen(false)
  }
  return (
    <div className="@container/terminal-pane relative flex h-full min-h-0 flex-col overflow-hidden">
      <HeadTools label="Terminal toolbar" away={away} className={cn('relative', controlAppearance && 'isolate overflow-clip')}>
        {controlAppearance && (
          <ControlLight appearance={replaying || readingSurface ? 'hidden' : controlAppearance} takeoverProgress={takeoverProgress} />
        )}
        {/* Sized by its content, so the tabs and the presence words share a shortfall. */}
        {tabs && <div className="flex min-w-0 flex-auto items-center gap-0.5">{tabs}</div>}
        {!tabs && <div className="min-w-0 flex-1" />}
        <TerminalTools controller={controller} image={image} phone={phone} fit={fit} readingSurface={readingSurface} onCaptures={onCaptures} />
        {toolbarEnd}
      </HeadTools>
      {notice}
      {/* Dark in either theme: programs in the terminal are told its background is black (internal/ptyhost). */}
      <div className="dark relative z-0 flex min-h-0 min-w-0 flex-1">
        <div
          ref={controller.hostRef}
          inert={replaying || !!readingSurface}
          className={cn(
            'min-h-0 min-w-0 flex-1 overflow-x-auto overflow-y-hidden bg-canvas text-text [&>.xterm]:p-2',
            className,
          )}
          style={{
            overflowY: phone || scaled ? 'auto' : 'hidden',
            overscrollBehaviorY: 'none',
            visibility: replaying || readingSurface ? 'hidden' : undefined,
          }}
        />
        {surface}
        {controller.findOpen && (
          <FindBar
            search={readingSurface ? {
              findNext: (term) => readingSurface.current?.findNext(term) ?? false,
              findPrevious: (term) => readingSurface.current?.findPrevious(term) ?? false,
              cancelFind: () => readingSurface.current?.cancelFind(),
            } : controller.search}
            onNavigate={controller.noteViewportInteraction}
            onClose={closeFind}
          />
        )}
      </div>
      {coarse && writable && keys && !readingSurface && <TerminalKeys controller={controller} fit={phone ? fit : undefined} />}
      {children}
      {replaying && !readingSurface && <TerminalSpinner label="Restoring terminal history" className="z-30" />}
      {image.dialog}
    </div>
  )
}

/** Covers the xterm host, which stays blank until an attach acks: a pill on the terminal's own fill, faded in after 200ms so a fast attach never flashes it. */
export function TerminalSpinner({ label, className }: { label: string; className?: string }) {
  return (
    <div role="status" aria-label={label} className={cn('dark absolute inset-0 z-20 grid place-items-center bg-canvas', className)}>
      <span className="flex h-8 max-w-[calc(100%-2rem)] animate-fade-in items-center gap-2 rounded-full bg-raised pr-3.5 pl-3 text-ui text-text shadow-overlay [animation-delay:var(--duration-200)] [animation-fill-mode:backwards] motion-reduce:animate-none">
        <Spinner />
        <span className="min-w-0 truncate">{label}</span>
      </span>
    </div>
  )
}
