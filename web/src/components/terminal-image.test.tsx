import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { Terminal } from '@xterm/xterm'
import { toast } from 'sonner'
import { api } from '@/lib/api'
import { useStore } from '@/store'
import {
  type TerminalImageController,
  useTerminalImage,
  validateTerminalImage,
} from './terminal-image'

function Chooser({ image }: { image: TerminalImageController }) {
  return <button type="button" aria-label="Upload image to terminal" disabled={!image.canUpload} onClick={image.openPicker} />
}

function imageFile(name = 'screen.png', type = 'image/png', size = 4): File {
  return new File([new Uint8Array(size)], name, { type })
}

function Probe({
  terminal,
  imageTargetKey = 'main',
  imageUploadEnabled = true,
}: {
  terminal: Terminal
  imageTargetKey?: string
  imageUploadEnabled?: boolean
}) {
  const image = useTerminalImage({
    terminal,
    imageTargetKey,
    imageUploadEnabled,
    focusTerminal: () => {},
  })
  return (
    <>
      <Chooser image={image} />
      <button type="button" onClick={() => void image.pasteClipboard()}>Paste</button>
      {image.dialog}
    </>
  )
}

function choose(file: File) {
  const input = document.querySelector('input[type="file"]') as HTMLInputElement | null
  if (!input) throw new Error('file input missing')
  Object.defineProperty(input, 'files', { configurable: true, value: [file] })
  fireEvent.change(input)
}
function nativePaste(input: HTMLTextAreaElement, files: File[]): ClipboardEvent {
  const event = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
  Object.defineProperty(event, 'clipboardData', {
    value: { files, items: [] } as unknown as DataTransfer,
  })
  act(() => {
    input.dispatchEvent(event)
  })
  return event
}


beforeEach(() => {
  useStore.setState({
    capabilities: {
      gateway: 'remote',
      methods: ['terminal.image'],
      ws: [],
    },
  })
})

afterEach(() => {
  document.querySelectorAll('textarea').forEach((textarea) => textarea.remove())
  vi.restoreAllMocks()
})

describe('terminal image upload', () => {
  it('disables the chooser until the terminal is writable and attached', () => {
    const terminal = {
      textarea: document.createElement('textarea'),
      paste: vi.fn(),
    } as unknown as Terminal
    render(<Probe terminal={terminal} imageUploadEnabled={false} />)
    const button = screen.getByRole('button', { name: 'Upload image to terminal' }) as HTMLButtonElement
    expect(button.disabled).toBe(true)
  })

  it('still pastes text from the Paste item while images are unavailable, even beside a picture of it', async () => {
    const office = { types: ['text/plain', 'image/png'], getType: async (type: string) => (type === 'text/plain' ? new Blob(['npm test'], { type }) : new Blob([new Uint8Array(4)], { type })) }
    vi.stubGlobal('navigator', { ...navigator, clipboard: { read: async () => [office], readText: async () => 'not this read' } })
    const terminal = {
      textarea: document.createElement('textarea'),
      paste: vi.fn(),
      focus: vi.fn(),
    } as unknown as Terminal
    render(<Probe terminal={terminal} imageUploadEnabled={false} />)
    fireEvent.click(screen.getByRole('button', { name: 'Paste' }))
    await waitFor(() => expect(terminal.paste).toHaveBeenCalledWith('npm test'))
    vi.unstubAllGlobals()
  })

  it('says how to paste an image alone from the Paste item while images are unavailable', async () => {
    const failed = vi.spyOn(toast, 'error')
    const shot = { types: ['image/png'], getType: async (type: string) => new Blob([new Uint8Array(4)], { type }) }
    vi.stubGlobal('navigator', { ...navigator, clipboard: { read: async () => [shot], readText: async () => '' } })
    const terminal = {
      textarea: document.createElement('textarea'),
      paste: vi.fn(),
      focus: vi.fn(),
    } as unknown as Terminal
    render(<Probe terminal={terminal} imageUploadEnabled={false} />)
    fireEvent.click(screen.getByRole('button', { name: 'Paste' }))
    await waitFor(() => expect(failed).toHaveBeenCalledWith('Pasting image failed: take control of this terminal and wait for it to connect, then paste again'))
    expect(terminal.paste).not.toHaveBeenCalled()
    vi.unstubAllGlobals()
  })

  it('rejects unsupported and oversized files before upload', () => {
    expect(validateTerminalImage(imageFile('x.svg', 'image/svg+xml'))).toContain('PNG')
    expect(validateTerminalImage(imageFile('x.png', 'image/png', 8 * 1024 * 1024 + 1))).toContain('8 MiB')
  })

  it('inserts the quoted remote path without submitting the shell command, then hands the terminal the keyboard', async () => {
    const textarea = document.createElement('textarea')
    document.body.append(textarea)
    const terminal = {
      textarea,
      paste: vi.fn(),
    } as unknown as Terminal
    const focus = vi.fn(() => textarea.focus())
    vi.spyOn(api, 'uploadTerminalImage').mockResolvedValue({ path: "/home/member/a'b.png" })
    function FocusProbe() {
      const image = useTerminalImage({ terminal, imageTargetKey: 'main', focusTerminal: focus })
      return (
        <>
          <Chooser image={image} />
          {image.dialog}
        </>
      )
    }
    render(<FocusProbe />)
    fireEvent.click(screen.getByRole('button', { name: 'Upload image to terminal' }))
    choose(imageFile())
    fireEvent.click(screen.getByRole('button', { name: 'Upload and insert' }))

    await waitFor(() => expect(terminal.paste).toHaveBeenCalledOnce())
    expect(terminal.paste).toHaveBeenCalledWith("'/home/member/a'\\''b.png'")
    await waitFor(() => expect(document.activeElement).toBe(textarea))
    expect(focus).toHaveBeenCalledOnce()
  })

  it('drops a late response after the terminal identity changes', async () => {
    const terminal = {
      textarea: document.createElement('textarea'),
      paste: vi.fn(),
    } as unknown as Terminal
    const pending = Promise.withResolvers<{ path: string }>()
    vi.spyOn(api, 'uploadTerminalImage').mockReturnValue(pending.promise)
    const view = render(<Probe terminal={terminal} />)
    fireEvent.click(screen.getByRole('button', { name: 'Upload image to terminal' }))
    choose(imageFile())
    fireEvent.click(screen.getByRole('button', { name: 'Upload and insert' }))
    view.rerender(<Probe terminal={terminal} imageTargetKey="next" />)
    pending.resolve({ path: '/home/member/late.png' })
    await waitFor(() => expect(terminal.paste).not.toHaveBeenCalled())
  })
  it('opens a native image paste in the current terminal target', async () => {
    const textarea = document.createElement('textarea')
    document.body.append(textarea)
    const terminal = {
      textarea,
      paste: vi.fn(),
    } as unknown as Terminal
    render(<Probe terminal={terminal} />)

    const event = nativePaste(textarea, [imageFile()])

    await waitFor(() => expect(screen.getByText('screen.png')).toBeDefined())
    expect(event.defaultPrevented).toBe(true)
    expect(terminal.paste).not.toHaveBeenCalled()
  })

  it('removes native image handling when the target is disabled or unmounted', () => {
    const textarea = document.createElement('textarea')
    document.body.append(textarea)
    const terminal = {
      textarea,
      paste: vi.fn(),
    } as unknown as Terminal
    const view = render(<Probe terminal={terminal} />)

    view.rerender(<Probe terminal={terminal} imageUploadEnabled={false} />)
    const disabledEvent = nativePaste(textarea, [imageFile()])
    expect(disabledEvent.defaultPrevented).toBe(false)
    expect(screen.queryByText('screen.png')).toBeNull()

    view.unmount()
    const unmountedEvent = nativePaste(textarea, [imageFile()])
    expect(unmountedEvent.defaultPrevented).toBe(false)
  })
})
