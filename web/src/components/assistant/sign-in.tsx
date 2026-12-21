import type { Terminal } from '@xterm/xterm'
import { type CSSProperties, type FormEvent, type ReactNode, type RefObject, useEffect, useId, useRef, useState } from 'react'
import { TerminalPane } from '@/components/terminal-pane'
import { Button, buttonVariants } from '@/components/ui/button'
import { ArrowLeft, Check, Copy, ExternalLink } from '@/components/icons'
import { Callout } from '@/components/ui/callout'
import { Spinner } from '@/components/ui/spinner'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { IconSwap } from '@/components/ui/text-swap'
import { well } from '@/components/ui/code'
import { useXterm } from '@/components/xterm-host'
import type { Api } from '@/lib/api'
import type { AssistantAgent } from '@/lib/assistant-types'
import { copyText } from '@/lib/clipboard'
import { useTimedFlag } from '@/lib/hooks'
import { knowsSignInPages, lastLine, readScreenURL, readSignInPrompt, vendorURL } from '@/lib/sign-in-prompt'
import { cn } from '@/lib/utils'
import { type Attachment, connectAttach } from '@/routes/terminal/attach'

const vendor: Record<string, string> = { claude: 'Claude', codex: 'Codex' }

const grownRows = 12

/** The box height that shows what `terminal` printed, at least `grownRows` rows, given the box's current chrome. */
function grownHeight(terminal: Terminal, box: HTMLElement | null): number | undefined {
  const screen = terminal.element?.querySelector<HTMLElement>('.xterm-screen')
  if (!box || !screen?.offsetHeight || !terminal.rows) return undefined
  const cell = screen.offsetHeight / terminal.rows
  const used = terminal.buffer.active.baseY + terminal.buffer.active.cursorY + 1
  return box.clientHeight - screen.offsetHeight + Math.max(grownRows, used + 1) * cell
}

/**
 * Runs the agent's sign-in in the assistant's own container, so the login it writes is the assistant's alone.
 */
export function AssistantSignIn({ agent, client, onDone, onBack, terminal = true }: { agent: AssistantAgent; client: Api; onDone: () => void; onBack?: () => void; terminal?: boolean }) {
  return (
    <SignInTerminal
      agent={agent}
      socket={() => client.assistantLoginSocket(agent.name)}
      onDone={onDone}
      back={onBack && { label: 'Choose another agent', onBack }}
      terminal={terminal}
      paste={agent.name === 'claude'}
    >
      Sign in to {agent.display_name} for the assistant. The sign-in runs in the assistant's own sandbox and is kept there, apart from your sessions, which cannot read or change it.
    </SignInTerminal>
  )
}

/** Input into the sign-in's terminal from outside it, such as the Ctrl-C a cancel sends. */
export type SignInInput = { send: (data: string) => void }

/** Copies the sign-in link and says so in place. */
function CopyLink({ url, source }: { url: string; source: RefObject<HTMLElement | null> }) {
  const [copied, confirm] = useTimedFlag(1800)
  return (
    <Button size="sm" variant="secondary" onClick={() => void copyText(url, source.current, { quiet: true }).then((done) => done && confirm())}>
      <IconSwap swapped={copied} from={<Copy />} to={<Check className="text-state-done" />} />
      {copied ? 'Copied' : 'Copy link'}
    </Button>
  )
}

/**
 * Runs an agent's sign-in on the terminal `socket` opens. Above the terminal: the sign-in page the terminal printed, when it is on the
 * vendor's own host, to open or copy, and with `paste` a field that types a pasted code into the terminal and keeps nothing.
 * The terminal shows from the start unless `terminal` is false, which only Claude's sign-in honours, since another agent's device code
 * is read from the terminal.
 */
export function SignInTerminal({ agent, socket, onDone, back, reattaches, onAttached, onExit, initialLine, input, ended: over = false, terminal: terminalFirst = true, paste = false, grow = false, footer, className, terminalClassName, children }: {
  agent: { name: string; display_name: string }
  socket: () => string
  onDone?: () => void
  back?: { label: string; onBack: () => void }
  /** The socket reattaches to the running sign-in, so a dropped one reconnects instead of ending it. */
  reattaches?: boolean
  onAttached?: () => void
  /** The terminal's process ended. */
  onExit?: () => void
  /** Typed once, at the first attach. */
  initialLine?: string
  input?: RefObject<SignInInput | null>
  /** The server ended the sign-in and its page shows how: a refused attach is not shown again, nor tried again. */
  ended?: boolean
  terminal?: boolean
  paste?: boolean
  /** From tablet width the terminal starts at 12 rows and grows with what it printed. */
  grow?: boolean
  /** Replaces Close and Done; `exited` is whether the terminal's process ended, `finishing` whether a code was sent and the sign-in still runs. */
  footer?: (exited: boolean, finishing: boolean) => ReactNode
  className?: string
  /** The terminal's box, whose height the fit addon sizes the terminal from. */
  terminalClassName?: string
  /** What the sign-in is for; nothing once its page shows how it ended. */
  children?: ReactNode
}) {
  const attachment = useRef<Attachment | null>(null)
  // A new function each render must not reconnect the sign-in.
  const socketURL = useRef(socket)
  socketURL.current = socket
  const output = useRef<Uint8Array[]>([])
  const live = useRef<Terminal | null>(null)
  const [url, setURL] = useState<{ url?: string; linked?: boolean }>({})
  const [code, setCode] = useState('')
  // The terminal's key bar pads itself above the keyboard that this field raised, so it goes while the field has focus.
  const [pasting, setPasting] = useState(false)
  const [refused, setRefused] = useState<string>()
  const [ended, setEnded] = useState(false)
  const [shown, setShown] = useState(terminalFirst || agent.name !== 'claude')
  // A replay is a rendered screen without link targets, so its URL is read
  // from the terminal's rows once drawn; one printed live, from the stream.
  const [liveURL, setLiveURL] = useState<string>()
  const [screenURL, setScreenURL] = useState<string>()
  const replayed = useRef(false)
  const box = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState<number>()
  const growing = useRef(grow)
  growing.current = grow
  const drawn = useRef((_terminal: Terminal, _replay: boolean) => {})
  drawn.current = (shown, replay) => {
    if (replay) setScreenURL(readScreenURL(shown.buffer.active, shown.cols, agent.name))
    if (growing.current) setHeight(grownHeight(shown, box.current))
  }
  const [said, setSaid] = useState('')
  const [sent, setSent] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [dropped, setDropped] = useState(false)
  const attachedHere = useRef(onAttached)
  attachedHere.current = onAttached
  const exited = useRef(onExit)
  exited.current = onExit
  const typed = useRef(false)
  const line = useRef(initialLine)
  line.current = initialLine
  const urlText = useRef<HTMLElement>(null)
  const codeField = useId()
  const [refusedLink, setRefusedLink] = useState<string>()
  const controller = useXterm({
    onData: (data) => attachment.current?.send(data),
    onResize: (cols, rows) => attachment.current?.resize(cols, rows),
    // The terminal opens the same links the sign-in button does, and no other.
    onLink: (uri) => {
      if (vendorURL(uri, agent.name)) return false
      setRefusedLink(uri)
      return true
    },
  })
  const { terminal, geometry } = controller
  useEffect(() => {
    let wasAttached = false
    let decoder = new TextDecoder()
    let text = ''
    let liveText = ''
    const attached = connectAttach(() => socketURL.current(), {
      onData: (chunk, kind) => {
        output.current.push(chunk)
        const decoded = decoder.decode(chunk, { stream: true })
        text += decoded
        if (kind === 'live') {
          liveText += decoded
          setLiveURL(readSignInPrompt(liveText, agent.name).url)
        }
        setURL(readSignInPrompt(text, agent.name))
        setSaid(lastLine(text))
        const shown = live.current
        if (kind === 'replay-end') replayed.current = true
        shown?.write(chunk, () => drawn.current(shown, kind === 'replay-end'))
      },
      onAttached: () => {
        wasAttached = true
        setDropped(false)
        attachedHere.current?.()
        output.current = []
        decoder = new TextDecoder()
        text = ''
        liveText = ''
        live.current?.reset()
        setLiveURL(undefined)
        setScreenURL(undefined)
        replayed.current = false
        setSaid('')
        setRefused(undefined)
        if (line.current && !typed.current) {
          typed.current = true
          attached.send(line.current)
        }
      },
      // A reconnect after the sign-in finished while disconnected would
      // start another sign-in and delete the one just made, unless the
      // socket only ever reattaches.
      onState: (state) => {
        if (state === 'live' || !wasAttached) return
        if (reattaches) setDropped(true)
        else if (state === 'reconnecting') {
          attached.close()
          setEnded(true)
        }
      },
      onRefused: (detail) => setRefused(detail),
      onWriteDenied: (detail) => setRefused(detail ?? 'Terminal input was denied'),
      // A reconnect after the sign-in exits would start another one.
      onExit: () => {
        attached.close()
        setEnded(true)
        exited.current?.()
      },
      geometry,
      wantsWrite: () => true,
    })
    attachment.current = attached
    return () => {
      attachment.current = null
      attached.close()
    }
  }, [agent.name, geometry, attempt, reattaches])
  // A terminal made shorter, as by the keyboard, keeps its last rows in view.
  useEffect(() => {
    if (!terminal) return
    const resized = terminal.onResize(() => terminal.scrollToBottom())
    return () => resized.dispose()
  }, [terminal])
  useEffect(() => {
    if (!input) return
    input.current = { send: (data) => attachment.current?.send(data) }
    return () => { input.current = null }
  }, [input])
  useEffect(() => {
    if (!terminal) return
    for (const chunk of output.current) terminal.write(chunk)
    terminal.write('', () => drawn.current(terminal, replayed.current))
    live.current = terminal
    return () => {
      live.current = null
    }
  }, [terminal])
  // What the sign-in printed last is its real outcome or error.
  const settled = ended || over || refused !== undefined
  const link = url.linked ? url.url : liveURL ?? screenURL
  const forced = url.url !== undefined && link === undefined
  const name = vendor[agent.name] ?? agent.display_name
  const sendCode = (event: FormEvent) => {
    event.preventDefault()
    // Separate frames, as a paste and then Enter arrive from the terminal.
    attachment.current?.send(code.trim())
    attachment.current?.send('\r')
    setCode('')
    // Whether the code worked, the sign-in says only in its output.
    setShown(true)
    setSent(true)
  }
  const retry = () => {
    setURL({})
    setCode('')
    setRefused(undefined)
    setEnded(false)
    setSent(false)
    setAttempt((n) => n + 1)
  }
  return (
    <section data-sign-in-terminal="" aria-label={`Sign in to ${agent.display_name}`} className={cn('flex min-h-0 flex-col gap-3', className)}>
      {back && (
        <div>
          <Button size="sm" variant="ghost" onClick={() => {
            // The sign-in outlives its socket, and while it runs no other agent's can start.
            if (!ended) attachment.current?.send('\x03')
            back.onBack()
          }}><ArrowLeft />{back.label}</Button>
        </div>
      )}
      {children && <p className="text-ui">{children}</p>}
      {refused && !over && (
        <Callout tone="failed" role="alert" title="The sign-in could not start" actions={<Button size="sm" variant="secondary" onClick={retry}>Try again</Button>}>
          <code className="font-code break-words">{refused}</code>
        </Callout>
      )}
      {!settled && (
        <div className={cn(well, 'relative px-3 py-2.5')}>
        {/* Between a sent code and the outcome the panel keeps its height, so the terminal below does not jump. */}
        {sent && (
          <div className="absolute inset-0 flex flex-wrap items-center justify-center gap-x-3 gap-y-1 px-3 py-2.5">
            <p role="status" className="flex items-center gap-2 text-ui-sm text-muted"><Spinner />Finishing the sign-in…</p>
            <Button size="sm" variant="ghost" onClick={() => setSent(false)}>Send another code</Button>
          </div>
        )}
        <div className={cn('flex flex-col gap-3', sent && 'invisible')}>
          {link && !dropped ? (
            <div className="flex flex-wrap items-center gap-2">
              <code ref={urlText} title={link} className="min-w-0 flex-1 basis-48 truncate font-code text-ui-sm text-muted">{link}</code>
              <span className="flex flex-wrap gap-2">
                <a className={buttonVariants({ size: 'sm' })} href={link} target="_blank" rel="noopener noreferrer"><ExternalLink />Open sign-in page</a>
                <CopyLink url={link} source={urlText} />
              </span>
            </div>
          ) : (
            <p role="status" className="flex items-center gap-2 text-ui-sm text-muted">
              {(dropped || !url.url) && <Spinner />}
              {dropped ? 'Reconnecting to the sign-in…' : url.url ? 'Open the link the sign-in printed in the terminal below.' : 'Starting the sign-in…'}
            </p>
          )}
          {paste && (
            <form className="flex flex-col gap-1" onSubmit={sendCode}>
              <Label htmlFor={codeField}>Paste code</Label>
              <span className="flex gap-2">
                <Input id={codeField} value={code} disabled={!said} autoComplete="off" spellCheck={false} placeholder="Code from the sign-in page" className="min-w-0 flex-1" onFocus={() => setPasting(true)} onBlur={() => setPasting(false)} onChange={(event) => setCode(event.target.value)} />
                <Button variant="secondary" type="submit" disabled={!code.trim() || dropped}>Send</Button>
              </span>
            </form>
          )}
        </div>
        </div>
      )}
      {refusedLink && (
        <p role="status" className="text-ui-sm break-words text-muted">
          {knowsSignInPages(agent.name)
            ? <>Not opened, as it is not a {name} sign-in page: </>
            : <>Not opened: Cloudfield opens only the sign-in pages it knows, and it knows none for {name}. Copy the link from the terminal: </>}
          <code className="font-code">{refusedLink}</code>
        </p>
      )}
      {/* The terminal draws on a canvas, so what the sign-in said last is also read out. */}
      {sent && <p className="sr-only" aria-live="polite">{said}</p>}
      {(shown || settled || forced) && (
        // The fit addon sizes the terminal from this box, so its height must not follow the terminal's.
        <div
          ref={box}
          style={grow && height ? { '--grown-height': `${height}px` } as CSSProperties : undefined}
          className={cn('h-[min(32rem,70dvh)] min-h-64', grow && 'max-md:h-auto md:h-[var(--grown-height,16rem)] md:max-h-[min(32rem,60dvh)]', terminalClassName)}
        >
          <TerminalPane controller={controller} keys={!pasting} />
        </div>
      )}
      {footer ? footer(ended, sent && !settled) : (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant={ended ? 'primary' : 'secondary'} onClick={onDone}>{ended ? 'Done' : 'Close'}</Button>
          {!settled && !shown && !forced && <Button size="sm" variant="ghost" onClick={() => setShown(true)}>Show terminal</Button>}
        </div>
      )}
    </section>
  )
}
