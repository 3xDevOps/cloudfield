import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { isHostedActive, useTaskPreview } from './state'
import { useRef, useState } from 'react'
import { AssistantComposer } from '@/components/assistant/composer'
import { destination, choiceKey, hostedTerms, readChoice, saveChoice, selectChoice } from './choice'
import { DictationButton } from '@/components/dictation/dictation-button'
import { insertTranscript, withoutTranscript } from '@/components/dictation/text'
import type * as apiModule from '@/lib/api'
import { api, type DictationStreamParams, type DictationStreamResult } from '@/lib/api'
import { useStore } from '@/store'
import { alice, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const hardwareRate = 48_000
const track = Object.assign(new EventTarget(), { stop: vi.fn() })
const getUserMedia = vi.fn(async () => ({ getTracks: () => [track] }))
let worklet: FakeWorklet | null = null

class FakeWorklet {
  constructor() {
    worklet = this
  }
  port = {
    onmessage: null as ((event: { data: unknown }) => void) | null,
    // One second of a quiet tone, then the end of the recording.
    postMessage: () => {
      this.port.onmessage?.({ data: new Float32Array(hardwareRate).fill(0.25) })
      this.port.onmessage?.({ data: 'done' })
    },
  }
  connect() {}
}

class FakeContext {
  sampleRate = hardwareRate
  destination = {}
  audioWorklet = { addModule: async () => {} }
  createMediaStreamSource = () => ({ connect() {} })
  createAnalyser = () => ({ fftSize: 0, getFloatTimeDomainData: (frame: Float32Array) => frame.fill(0.2) })
  resume = async () => {}
  close = async () => {}
}

beforeEach(() => {
  track.stop.mockClear()
  getUserMedia.mockClear()
  vi.mocked(api.dictationTranscribe).mockReset()
  vi.mocked(api.dictationStream).mockReset()
  vi.stubGlobal('AudioContext', FakeContext)
  vi.stubGlobal('AudioWorkletNode', FakeWorklet)
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: { getUserMedia } })
  URL.createObjectURL = () => 'blob:recorder'
  URL.revokeObjectURL = () => {}
  useStore.setState({
    staleSince: null,
    workspaces: { [workspace.id]: { ...workspace, name: 'cloudfield' } },
    activeWorkspace: workspace.id,
    capabilities: { gateway: 'local', methods: ['*'], ws: [] },
    info: { ...serverInfo, member: alice, features: ['dictation'] },
    assistantDraft: 'fix the bug',
  })
})

afterEach(() => vi.unstubAllGlobals())

function mount() {
  const Composer = () => {
    const textarea = useRef<HTMLTextAreaElement>(null)
    return <AssistantComposer textarea={textarea} running={false} />
  }
  render(<Composer />)
  return screen.getByRole('textbox', { name: 'Message the assistant' }) as HTMLTextAreaElement
}

function TaskDraft({ fieldKey = 0 }: { fieldKey?: number }) {
  const textarea = useRef<HTMLTextAreaElement>(null)
  const [task, setTask] = useState('fix the bug')
  const { value, onPreview } = useTaskPreview(textarea, task, setTask)
  return (
    <>
      <textarea key={fieldKey} ref={textarea} value={value} onChange={(event) => setTask(event.target.value)} />
      <DictationButton textarea={textarea} taskValue={task} onInsert={setTask} onPreview={onPreview} />
      <output data-testid="saved">{task}</output>
      <button type="button" onClick={() => setTask('replacement')}>Replace</button>
    </>
  )
}

function wav(base64: string): DataView {
  return new DataView(Uint8Array.from(atob(base64), (c) => c.charCodeAt(0)).buffer)
}

describe('DictationButton', () => {
  it('records, sends a 16 kHz mono WAV and puts the text at the caret without sending', async () => {
    vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: ' hello world ' })
    const box = mount()
    expect(getUserMedia).not.toHaveBeenCalled()
    box.setSelectionRange(4, 4)

    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    const stop = await screen.findByRole('button', { name: 'Dictate', pressed: true })
    expect(screen.getByRole('status').textContent).toMatch(/^Recording/)
    expect(getUserMedia).toHaveBeenCalledTimes(1)
    const send = screen.getByRole('button', { name: /^Send/ }) as HTMLButtonElement
    expect(send.disabled).toBe(true)
    fireEvent.keyDown(box, { key: 'Enter' })
    fireEvent.click(stop)

    await waitFor(() => expect(box.value).toBe('fix hello world the bug'))
    expect(track.stop).toHaveBeenCalled()
    const [clip] = vi.mocked(api.dictationTranscribe).mock.calls[0]
    const header = wav(clip.audio_base64)
    expect(String.fromCharCode(...new Uint8Array(header.buffer, 0, 4))).toBe('RIFF')
    expect(header.getUint16(22, true)).toBe(1)
    expect(header.getUint32(24, true)).toBe(16_000)
    expect(header.getUint16(34, true)).toBe(16)
    expect(header.getUint32(40, true)).toBe(16_000 * 2)
    expect(clip.hints).toContain('cloudfield')
    expect(clip).not.toHaveProperty('provider')
    await waitFor(() => expect(document.activeElement).toBe(box))
    expect(box.selectionStart).toBe('fix hello world'.length)
    expect(api.assistantPrompt).not.toHaveBeenCalled()
    expect(api.dictationStream).not.toHaveBeenCalled()
  })

  it('shows nothing while the server lacks the dictation feature', () => {
    useStore.setState({ info: { ...serverInfo, member: alice } })
    mount()
    expect(screen.queryByRole('button', { name: 'Dictate' })).toBeNull()
  })

  it('shows the server error as it came', async () => {
    const refusal = 'dictation.transcribe: dictation is busy: 3 requests queued; try again'
    vi.mocked(api.dictationTranscribe).mockRejectedValue(new Error(refusal))
    const box = mount()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    fireEvent.click(await screen.findByRole('button', { name: 'Dictate', pressed: true }))

    expect((await screen.findByRole('alert')).textContent).toBe(refusal)
    expect(box.value).toBe('fix the bug')
  })

  it.each(['cfd-server', 'cloudfield-server'])('sets the %s install command apart in the server error', async (binary) => {
    const command = `sudo ${binary} dictation install`
    vi.mocked(api.dictationTranscribe).mockRejectedValue(new Error(`dictation is not installed; run: ${command}`))
    mount()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    fireEvent.click(await screen.findByRole('button', { name: 'Dictate', pressed: true }))

    expect((await screen.findByText(command)).tagName).toBe('CODE')
  })

  it('names a refused microphone by the browser error', async () => {
    getUserMedia.mockRejectedValueOnce(new DOMException('Permission denied', 'NotAllowedError'))
    mount()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    expect((await screen.findByRole('alert')).textContent).toContain('Microphone: NotAllowedError: Permission denied')
  })

  it('never submits the form it sits in', async () => {
    vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'add tests' })
    const submit = vi.fn((event: React.FormEvent) => event.preventDefault())
    const Form = () => {
      const textarea = useRef<HTMLTextAreaElement>(null)
      return (
        <form onSubmit={submit}>
          <textarea aria-label="Task" ref={textarea} defaultValue="" />
          <DictationButton textarea={textarea} onInsert={(next) => { textarea.current!.value = next }} />
        </form>
      )
    }
    render(<Form />)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    fireEvent.click(await screen.findByRole('button', { name: 'Dictate', pressed: true }))
    await waitFor(() => expect((screen.getByRole('textbox', { name: 'Task' }) as HTMLTextAreaElement).value).toBe('add tests'))
    expect(submit).not.toHaveBeenCalled()
  })

  it('follows the caret the member left when they edit the box while recording', async () => {
    vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'quickly' })
    const box = mount()
    box.setSelectionRange(4, 4)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    const stop = await screen.findByRole('button', { name: 'Dictate', pressed: true })
    fireEvent.change(box, { target: { value: 'please fix the bug' } })
    box.focus()
    box.setSelectionRange(18, 18)
    fireEvent.click(stop)
    await waitFor(() => expect(box.value).toBe('please fix the bug quickly'))
  })

  it('stops from the keyboard after a tap released while the mic was starting', async () => {
    vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'done' })
    const box = mount()
    box.setSelectionRange(11, 11)
    const mic = screen.getByRole('button', { name: 'Dictate', pressed: false })
    fireEvent.pointerDown(mic, { button: 0, pointerId: 1 })
    fireEvent.pointerUp(mic, { button: 0, pointerId: 1 })
    const stop = await screen.findByRole('button', { name: 'Dictate', pressed: true })
    fireEvent.click(stop, { detail: 0 })
    await waitFor(() => expect(box.value).toBe('fix the bug done'))
  })

  it('leaves an Escape pressed elsewhere to its owner', async () => {
    mount()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    await screen.findByRole('button', { name: 'Dictate', pressed: true })
    act(() => {
      fireEvent.keyDown(document.body, { key: 'Escape' })
    })
    expect(track.stop).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Dictate', pressed: true })).toBeTruthy()
  })

  it('drops the recording on Escape', async () => {
    const box = mount()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    await screen.findByRole('button', { name: 'Dictate', pressed: true })
    act(() => {
      fireEvent.keyDown(box, { key: 'Escape' })
    })
    expect(track.stop).toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Dictate', pressed: false })).toBeTruthy()
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  it('drops the recording from a tap on Cancel dictation beside the button', async () => {
    const box = mount()
    expect(screen.queryByRole('button', { name: 'Cancel dictation' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    await screen.findByRole('button', { name: 'Dictate', pressed: true })
    fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    expect(track.stop).toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Dictate', pressed: false })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Cancel dictation' })).toBeNull()
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
    expect(box.value).toBe('fix the bug')
  })
})

describe('hosted dictation', () => {
  const features = ['dictation.deepgram.versioned']
  const scope = destination('alice@one', 'one', alice.id)!
  const pair = { expected_server_id: 'one', expected_member_id: alice.id }
  const hostedInfo = { ...serverInfo, dictation_server_id: 'one', features, dictation_terms_version: 2 }
  const stream = vi.mocked(api.dictationStream)
  const mic = () => screen.getByRole('button', { name: 'Dictate', pressed: false })
  const start = () => fireEvent.click(screen.getByRole('button', { name: 'Use hosted and start' }))
  const stop = async () => fireEvent.click(await screen.findByRole('button', { name: 'Dictate', pressed: true }))

  function connect(methods = ['*'], gateway = 'local', binding = true) {
    const caps = { gateway, dictation_binding: binding, methods, ws: [] }
    useStore.setState({
      hydrated: true, connection: 'live', streamDead: false, hydrationError: null,
      capabilities: caps, dictationReady: { identity: 'alice@one', server: 'one', member: alice.id, caps },
    })
  }

  beforeEach(() => {
    connect()
    for (const id of [scope, 'alice@one', 'bob@one', 'alice@two']) localStorage.removeItem(choiceKey(id))
    useStore.setState({ identityKey: 'alice@one', info: hostedInfo })
    stream.mockResolvedValue({ committed: 'done', tentative: '' })
  })

  it.each([{ provider: 'deepgram', terms: hostedTerms }, 'deepgram', { provider: 'other', terms: hostedTerms }, { provider: 'deepgram' }, { provider: 'deepgram', terms: 0 }])(
    'asks before recording with stored value %j', async (value) => {
      localStorage.setItem(choiceKey('alice@one'), JSON.stringify(value))
      mount()
      const button = mic()
      button.focus()
      fireEvent.click(button)
      fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
      await waitFor(() => expect(document.activeElement).toBe(button))
      expect(localStorage.getItem(choiceKey('alice@one'))).toBe(JSON.stringify(value))
      expect(getUserMedia).not.toHaveBeenCalled()
      expect(stream).not.toHaveBeenCalled()
    },
  )

  it.each(['Use hosted', 'Use hosted and start'])('returns to the opener before retrying %s', async (action) => {
    mount()
    const opener = action === 'Use hosted' ? screen.getByRole('button', { name: 'Dictation options' }) : mic()
    const confirm = () => {
      fireEvent.click(opener)
      fireEvent.click(screen.getByRole('button', { name: action }))
    }
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error() })
    try {
      confirm()
      await waitFor(() => expect(document.activeElement).toBe(opener))
      expect(screen.getByRole('alert').textContent).toContain("Your browser couldn't confirm your dictation choice. Check site storage and your current choice, then try again.")
      expect(getUserMedia).not.toHaveBeenCalled()
      expect(stream).not.toHaveBeenCalled()
      expect(api.dictationTranscribe).not.toHaveBeenCalled()
      expect(readChoice(scope)).toBeNull()
    } finally {
      put.mockRestore()
    }
    confirm()
    expect(readChoice(scope)).toEqual({ provider: 'deepgram', terms: hostedTerms })
    expect(screen.queryByRole('alert')).toBeNull()
    if (action === 'Use hosted') expect(getUserMedia).not.toHaveBeenCalled()
    else await waitFor(() => expect(getUserMedia).toHaveBeenCalledTimes(1))
  })

  const both = { ...hostedInfo, features: [...features, 'dictation', 'dictation.local'] }
  const optionsButton = () => screen.getByRole('button', { name: 'Dictation options' })
  const clickButton = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
  const blocked = () => { throw new Error() }

  it.each(['Save choice', 'Use local and start'])('waits for another press after %s applies only in this tab', async (action) => {
    useStore.setState({ info: both })
    saveChoice('alice@one', { provider: 'deepgram', terms: 0 })
    const clips = vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'done' })
    mount()
    const opener = action === 'Save choice' ? optionsButton() : mic()
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(blocked)
    try {
      fireEvent.click(opener)
      fireEvent.click(screen.getByRole('radio', { name: 'Local server' }))
      clickButton(action)
      await waitFor(() => expect(document.activeElement).toBe(opener))
      expect(screen.getByRole('alert').textContent).toContain('Your browser couldn’t confirm the save. This choice applies only in this tab. Another tab can change it.')
      expect(getUserMedia).not.toHaveBeenCalled()
      if (action === 'Save choice') {
        fireEvent.click(optionsButton())
        const dialog = screen.getByRole('dialog')
        const status = dialog.querySelector('[role="status"]')?.textContent
        expect(status).toContain('Your browser couldn’t confirm the save.')
        expect(dialog.textContent).toContain('Press Save choice to retry.')
        expect(dialog.textContent).not.toContain('This browser remembers')
        fireEvent.click(screen.getByRole('radio', { name: 'Hosted, Deepgram (US)' }))
        expect(dialog.textContent).toContain('To retry, select Local server and press Save choice.')
        expect(dialog.querySelector('[role="status"]')?.textContent).toBe(status)
        clickButton('Use hosted')
        await waitFor(() => expect(document.activeElement).toBe(optionsButton()))
        expect(screen.getByRole('alert').textContent).toContain("couldn't confirm")
        expect(getUserMedia).not.toHaveBeenCalled()
      }
      fireEvent.click(mic())
      await stop()
      await waitFor(() => expect(clips).toHaveBeenCalledTimes(1))
      expect(clips.mock.calls[0][0]).not.toHaveProperty('provider')
    } finally {
      put.mockRestore()
      act(() => { selectChoice('alice@one', scope, null) })
    }
  })

  it('shows the last choice while the server reconnects', async () => {
    useStore.setState({ info: both })
    mount()
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(blocked)
    try {
      fireEvent.click(optionsButton())
      clickButton('Save choice')
      expect(await screen.findByRole('alert')).toBeTruthy()
    } finally {
      put.mockRestore()
    }
    act(() => useStore.setState({ info: { ...both, dictation_server_id: undefined } }))
    expect(screen.getByRole('alert').textContent).toContain('couldn’t confirm the save')
    fireEvent.click(optionsButton())
    expect(screen.getByRole('dialog').textContent).toContain('Server not identified')
    expect(screen.getByRole('dialog').textContent).toContain('when the server reconnects')
    clickButton('Reset now')
    expect(screen.getByRole('dialog').textContent).toContain('Choice reset.')
    expect(screen.getByRole('dialog').textContent).not.toContain('Server not identified')
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it('updates the choice notice across composers', async () => {
    useStore.setState({ info: both })
    mount()
    render(<TaskDraft />)
    const [first, second] = screen.getAllByRole('button', { name: 'Dictation options' })
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(blocked)
    try {
      fireEvent.click(first)
      clickButton('Save choice')
      expect(await screen.findByRole('alert')).toBeTruthy()
    } finally {
      put.mockRestore()
    }
    fireEvent.click(second)
    clickButton('Save choice')
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it.each([true, false])('keeps Reset available until saved with local available %s', async (local) => {
    if (local) useStore.setState({ info: both })
    saveChoice(scope, { provider: 'local' })
    mount()
    fireEvent.click(optionsButton())
    const put = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(blocked)
    const warning = 'Press Reset now to retry. Your browser couldn’t confirm the save. This choice applies only in this tab. Another tab can change it. An earlier choice may return after reload. Check that site storage is allowed and has space.'
    try {
      for (let attempt = 0; attempt < 2; attempt++) {
        clickButton('Reset now')
        expect(document.activeElement).toBe(screen.getByText('Reset in this tab only. Save unconfirmed.'))
        const dialog = screen.getByRole('dialog')
        expect(dialog.querySelectorAll('[role="status"]')).toHaveLength(1)
        expect(dialog.querySelector('[role="status"]')?.textContent).toBe(warning + (local
          ? ' The microphone will use local dictation. Cancel won’t undo the reset.' : ' Hosted dictation will ask before using the microphone.'))
        expect(dialog.textContent).not.toMatch(/Choice reset|This browser remembers|Reset takes effect/)
        expect(dialog.querySelector('[role="alert"]')).toBeNull()
        if (!local) expect(dialog.textContent).not.toContain('Choose an option')
      }
      clickButton(local ? 'Cancel' : 'Close')
      await waitFor(() => expect(document.activeElement).toBe(optionsButton()))
      expect(screen.queryByRole('alert')).toBeNull()
      if (local) act(() => useStore.setState({ info: { ...both, features: ['dictation', 'dictation.local'] } }))
      fireEvent.click(optionsButton())
      expect(screen.getByRole('dialog').textContent).toContain(warning)
    } finally {
      put.mockRestore()
    }
    clickButton('Reset now')
    expect(document.activeElement).toBe(screen.getByText('No saved choice'))
    expect(screen.getByRole('dialog').textContent).toContain('Choice reset.')
    expect(screen.getByRole('dialog').textContent).not.toContain(warning)
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it.each([true, false])('handles unavailable storage with hosted available %s', async (hosted) => {
    if (!hosted) useStore.setState({ info: { ...hostedInfo, features: ['dictation'] } })
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(blocked)
    try {
      mount()
      fireEvent.click(mic())
      if (hosted) {
        const dialog = screen.getByRole('dialog')
        expect(dialog.textContent).not.toContain('details have changed')
        expect(dialog.textContent).toContain('Review the hosted dictation details to continue.')
        expect(dialog.textContent).toContain("Saved choice: couldn't be confirmed")
        expect(getUserMedia).not.toHaveBeenCalled()
      } else {
        await waitFor(() => expect(getUserMedia).toHaveBeenCalledTimes(1))
        expect(screen.queryByRole('dialog')).toBeNull()
        expect(screen.queryByRole('alert')).toBeNull()
      }
    } finally {
      get.mockRestore()
    }
  })

  it('requires a new selection when details change and both providers are available', () => {
    saveChoice('alice@one', { provider: 'deepgram', terms: 0 })
    useStore.setState({ info: { ...hostedInfo, features: [...features, 'dictation', 'dictation.local'] } })
    mount()
    fireEvent.click(mic())
    expect(screen.queryByRole('radio', { checked: true })).toBeNull()
    expect(screen.getByRole('button', { name: 'Choose an option' }).hasAttribute('disabled')).toBe(true)
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it('asks when the saved provider is unavailable', () => {
    saveChoice('alice@one', { provider: 'local' })
    mount()
    fireEvent.click(mic())
    expect(screen.getByRole('dialog')).toBeTruthy()
    act(() => useStore.setState({ info: { ...serverInfo, features: ['dictation'] } }))
    expect(screen.queryByRole('dialog')).toBeNull()
    act(() => saveChoice('alice@one', { provider: 'deepgram', terms: hostedTerms }))
    fireEvent.click(mic())
    expect(screen.getByRole('button', { name: 'Use local and start' })).toBeTruthy()
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it('resets from options independently of other browser preferences', async () => {
    mount()
    const options = () => screen.getByRole('button', { name: 'Dictation options' })
    fireEvent.click(options())
    fireEvent.click(screen.getByRole('button', { name: 'Use hosted' }))
    await waitFor(() => expect(document.activeElement).toBe(options()))
    fireEvent.click(options())
    fireEvent.click(screen.getByRole('button', { name: 'Reset now' }))
    expect(document.activeElement).toBe(screen.getByText('No saved choice'))
    expect(readChoice(scope)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Use hosted' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    window.dispatchEvent(new StorageEvent('storage', { key: 'cloudfield.ui' }))
    fireEvent.click(mic())
    expect(screen.getByRole('dialog')).toBeTruthy()
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it.each(['remote', 'unknown', 'local'])('requires a compatible gateway with %s', (gateway) => {
    connect(['*'], gateway, gateway !== 'local')
    mount()
    expect(screen.queryByRole('button', { name: 'Dictate' })).toBeNull()
  })

  it('accepts a direct server after a complete read', () => {
    connect(['*'], 'server', false)
    mount()
    fireEvent.click(mic())
    expect(screen.getByRole('dialog')).toBeTruthy()
    act(() => useStore.setState({ dictationReady: null }))
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('offers hosted dictation when the member is current', () => {
    useStore.setState({ staleSince: 0 })
    mount()
    expect(screen.queryByRole('button', { name: 'Dictate' })).toBeNull()
    act(() => useStore.setState({ staleSince: null }))
    fireEvent.click(mic())
    expect(screen.getByRole('dialog')).toBeTruthy()
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it.each([
    { features: ['dictation.deepgram'], dictation_terms_version: 2 },
    { features, dictation_terms_version: undefined },
    { features, dictation_terms_version: 1 },
    { features, dictation_terms_version: 3 },
  ])('requires a matching server disclosure for %j', (offer) => {
    saveChoice(scope, { provider: 'deepgram', terms: 2 })
    useStore.setState({ info: { ...hostedInfo, ...offer } })
    mount()
    expect(screen.queryByRole('button', { name: 'Dictate' })).toBeNull()
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it('waits for composition to finish before opening the microphone', async () => {
    saveChoice(scope, { provider: 'deepgram', terms: 2 })
    const box = mount()
    fireEvent.compositionStart(box)
    fireEvent.click(mic())
    expect((await screen.findByRole('alert')).textContent).toContain('Finish typing the current word, then try dictation again.')
    expect(getUserMedia).not.toHaveBeenCalled()
  })

  it.each(['member', 'choice', 'refresh', 'version', 'server id', 'member id', 'read'])('checks the %s again after microphone permission', async (change) => {
    let allow = (_: { getTracks: () => typeof track[] }) => {}
    getUserMedia.mockImplementationOnce(() => new Promise((resolve) => { allow = resolve }))
    mount()
    fireEvent.click(mic())
    start()
    if (change === 'member') act(() => useStore.setState({ identityKey: 'bob@one' }))
    else if (change === 'server id') act(() => useStore.setState({ info: { ...hostedInfo, dictation_server_id: 'two' } }))
    else if (change === 'member id') act(() => useStore.setState({ info: { ...hostedInfo, member: { ...alice, id: 'other' } } }))
    else if (change === 'read') act(() => {
      useStore.setState({ dictationReady: null })
      connect()
    })
    else if (change === 'version') act(() => useStore.setState({ info: { ...hostedInfo, dictation_terms_version: 3 } }))
    else if (change === 'refresh') act(() => {
      useStore.setState({ staleSince: 0 })
      useStore.setState({ staleSince: null })
    })
    else localStorage.removeItem(choiceKey(scope))
    await act(async () => allow({ getTracks: () => [track] }))
    expect(track.stop).toHaveBeenCalled()
    expect(stream).not.toHaveBeenCalled()
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  it('saves the confirmed selection while showing the hosted preview', async () => {
    stream.mockResolvedValue({ committed: 'small', tentative: 'red' })
    render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    box.setSelectionRange(4, 7)
    fireEvent.click(mic())
    start()
    await waitFor(() => expect(stream).toHaveBeenCalled())
    expect(screen.getByTestId('saved').textContent).toBe('fix the bug')
    act(() => worklet?.port.onmessage?.({ data: new Float32Array(hardwareRate) }))
    await waitFor(() => expect(box.value).toBe('fix small red bug'), { timeout: 2500 })
    expect(screen.getByTestId('saved').textContent).toBe('fix small bug')
    fireEvent.keyDown(box, { key: 'Escape' })
    await waitFor(() => expect(box.value).toBe('fix the bug'))
    expect(screen.getByTestId('saved').textContent).toBe('fix the bug')
  })

  it.each(['refresh', 'disconnect', 'epoch', 'member', 'server', 'identity', 'revoked', 'reconnect'])(
    'checks the hosted destination during %s', async (change) => {
      let open = () => {}
      stream.mockImplementationOnce(async () => {
        await new Promise<void>((resolve) => { open = resolve })
        return { committed: 'late', tentative: 'words' }
      })
      if (change === 'reconnect') stream.mockRejectedValueOnce(new Error())
      const box = mount()
      fireEvent.click(mic())
      start()
      await waitFor(() => expect(stream).toHaveBeenCalledTimes(1))
      const before = useStore.getState()
      expect(box.value).toContain('Listening…')
      expect(before.assistantDraft).toBe('fix the bug')
      act(() => {
        useStore.setState({
          dictationReady: null,
          ...(change === 'disconnect' && { connection: 'offline' as const }),
          ...(change === 'epoch' && { connectionEpoch: before.connectionEpoch + 1 }),
          ...(change === 'member' && { info: { ...hostedInfo, member: { ...alice, id: 'another' } } }),
          ...(change === 'server' && { info: { ...hostedInfo, dictation_server_id: 'two' } }),
          ...(change === 'identity' && { identityKey: null }),
          ...(change === 'revoked' && { unreachable: 'device-revoked' as const }),
        })
        if (change === 'reconnect') useStore.setState({ connection: 'offline' })
        useStore.setState(before)
      })
      await act(async () => { open() })
      const packet = { ...stream.mock.calls[0][0], seq: 1, cancel: true }
      expect(stream.mock.calls.slice(1)).toEqual(change === 'refresh' || change === 'reconnect' ? [[packet]] : [])
      expect(box.value).toBe('fix the bug')
      expect(track.stop).toHaveBeenCalled()
    },
  )

  it.each(['track', 'reset', 'method', 'refresh', 'composition', 'version'])('keeps only confirmed words on interruption by %s', async (cause) => {
    stream.mockResolvedValue({ committed: 'small', tentative: 'red' })
    const box = mount()
    box.setSelectionRange(4, 7)
    fireEvent.click(mic())
    start()
    await waitFor(() => expect(stream).toHaveBeenCalled())
    act(() => worklet?.port.onmessage?.({ data: new Float32Array(hardwareRate) }))
    await waitFor(() => expect(box.value).toBe('fix small red bug'), { timeout: 2500 })
    expect(useStore.getState().assistantDraft).toBe('fix the bug')
    act(() => {
      if (cause === 'refresh') useStore.setState({ staleSince: 0 })
      if (cause === 'version') useStore.setState({ info: { ...hostedInfo, dictation_terms_version: 3 } })
      if (cause === 'composition') fireEvent.compositionStart(box)
      if (cause === 'track') track.dispatchEvent(new Event('ended'))
      if (cause === 'reset') {
        localStorage.removeItem(choiceKey(scope))
        window.dispatchEvent(new StorageEvent('storage', { key: choiceKey(scope) }))
      }
      if (cause === 'method') useStore.setState({ capabilities: { gateway: 'local', methods: ['dictation.transcribe'], ws: [] } })
    })
    if (cause === 'refresh' || cause === 'method') {
      expect(box.value).toBe('fix the bug')
      expect(stream.mock.calls.some(([packet]) => packet.cancel)).toBe(false)
      expect(track.stop).toHaveBeenCalled()
      return
    }
    expect((await screen.findByRole('alert')).textContent).toContain('Confirmed words were kept.')
    if (cause === 'reset') expect(screen.getByRole('alert').textContent).toContain('Your dictation choice changed.')
    if (cause === 'track') expect(screen.getByRole('alert').textContent).toContain('The microphone stopped.')
    expect(stream.mock.calls.every(([params]) => params.terms_version === 2)).toBe(true)
    expect(box.value).toBe('fix small bug')
    expect(track.stop).toHaveBeenCalled()
    expect(stream.mock.calls.filter(([params]) => !params.cancel)).toHaveLength(2)
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  it('leaves a replacement draft in place while finishing', async () => {
    let finish!: (answer: DictationStreamResult) => void
    stream.mockImplementation(({ final }) => final
      ? new Promise((resolve) => { finish = resolve })
      : Promise.resolve({ committed: '', tentative: '' }))
    const box = mount()
    fireEvent.click(mic())
    start()
    await stop()
    await waitFor(() => expect(finish).toBeDefined())
    act(() => useStore.getState().setAssistantDraft('another draft'))
    await act(async () => finish({ committed: 'done', tentative: '' }))
    expect((await screen.findByRole('alert')).textContent).toContain('Check the draft. Words may be missing or unconfirmed.')
    expect(box.value).toBe('another draft')
    expect(screen.queryByText('Dictation inserted')).toBeNull()
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  it('announces insertion only after the field reflects the final words', async () => {
    const textarea = { current: document.createElement('textarea') }
    const insert = vi.fn((value: string) => {
      if (value === 'Listening…') textarea.current.value = value
    })
    render(<DictationButton textarea={textarea} onInsert={insert} />)
    fireEvent.click(mic())
    start()
    await stop()
    await waitFor(() => expect(insert).toHaveBeenCalledWith('done'))
    expect(screen.queryByText('Dictation inserted')).toBeNull()
  })

  it('keeps hosted activity set while a clip finishes without a preview', async () => {
    connect(['dictation.transcribe'])
    const pending = Promise.withResolvers<{ text: string }>()
    vi.mocked(api.dictationTranscribe).mockReturnValue(pending.promise)
    const textarea = { current: document.createElement('textarea') }
    render(<DictationButton textarea={textarea} onInsert={vi.fn()} />)
    fireEvent.click(mic())
    expect(isHostedActive(textarea)).toBe(false)
    start()
    expect(isHostedActive(textarea)).toBe(true)
    await stop()
    await waitFor(() => expect(api.dictationTranscribe).toHaveBeenCalledOnce())
    expect(isHostedActive(textarea)).toBe(true)
    await act(async () => pending.resolve({ text: 'done' }))
    await waitFor(() => expect(isHostedActive(textarea)).toBe(false))
  })

  it('drops a pending clip when the server changes at the same address', async () => {
    connect(['dictation.transcribe'])
    let finish!: (answer: { text: string }) => void
    vi.mocked(api.dictationTranscribe).mockImplementation(() => new Promise((resolve) => { finish = resolve }))
    const box = mount()
    fireEvent.click(mic())
    start()
    await stop()
    await waitFor(() => expect(finish).toBeDefined())
    act(() => useStore.setState({ info: { ...hostedInfo, dictation_server_id: 'two' } }))
    await act(async () => finish({ text: 'done' }))
    expect(box.value).toBe('fix the bug')
    expect(api.dictationTranscribe).toHaveBeenCalledTimes(1)
  })

  it('keeps a new selection while a hosted clip finishes', async () => {
    connect(['dictation.transcribe', 'assistant.prompt'])
    let finish!: (answer: { text: string }) => void
    vi.mocked(api.dictationTranscribe).mockImplementation(() => new Promise((resolve) => { finish = resolve }))
    const box = mount()
    box.setSelectionRange(4, 7)
    fireEvent.click(mic())
    start()
    await stop()
    await waitFor(() => expect(finish).toBeDefined())
    box.setSelectionRange(0, 3)
    await act(async () => finish({ text: 'done' }))
    expect((await screen.findByRole('alert')).textContent).toContain('Check the draft. Words may be missing or unconfirmed.')
    expect([box.value, box.selectionStart, box.selectionEnd]).toEqual(['fix the bug', 0, 3])
  })

  it('finishes a local recording once with its original provider', async () => {
    useStore.setState({ info: { ...hostedInfo, features: [...features, 'dictation', 'dictation.local'] } })
    saveChoice('alice@one', { provider: 'local' })
    const clips = vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'done' })
    const box = mount()
    box.setSelectionRange(11, 11)
    fireEvent.click(mic())
    await screen.findByRole('button', { name: 'Dictate', pressed: true })
    act(() => {
      saveChoice('alice@one', null)
      saveChoice('alice@one', { provider: 'deepgram', terms: hostedTerms })
      track.dispatchEvent(new Event('ended'))
      track.dispatchEvent(new Event('ended'))
    })
    await waitFor(() => expect(box.value).toBe('fix the bug done'))
    expect(clips).toHaveBeenCalledTimes(1)
    expect(clips.mock.calls[0][0]).not.toHaveProperty('provider')
    expect(track.stop).toHaveBeenCalledTimes(1)
    expect(stream).not.toHaveBeenCalled()
  })

  it('uses the advertised provider with only the stream method', async () => {
    connect(['dictation.stream'])
    mount()
    fireEvent.click(mic())
    start()
    await stop()
    await waitFor(() => expect(stream.mock.calls.at(-1)?.[0]).toMatchObject({ provider: 'deepgram', final: true }))
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  it('requires an identity for the provider and keeps local dictation available', async () => {
    useStore.setState({ identityKey: null })
    mount()
    expect(screen.queryByRole('button', { name: 'Dictate' })).toBeNull()
    act(() => useStore.setState({ info: { ...hostedInfo, features: [...features, 'dictation', 'dictation.local', 'dictation.live'] } }))
    fireEvent.click(mic())
    await waitFor(() => expect(stream).toHaveBeenCalled())
    expect(stream.mock.calls[0][0].provider).toBeUndefined()
  })

  it.each(['recording', 'prefix', 'finishing', 'replacement', 'reset'])('respects the current selection and draft during %s', async (phase) => {
    stream.mockImplementation(async ({ seq, cancel }) => {
      if (seq > 1 && !cancel) throw new Error('Stream ended')
      return seq === 1 ? { committed: 'small', tentative: 'red' } : { committed: '', tentative: '' }
    })
    const box = mount()
    box.setSelectionRange(4, 7)
    fireEvent.click(mic())
    start()
    await screen.findByRole('button', { name: 'Dictate', pressed: true })
    const speak = () => act(() => worklet?.port.onmessage?.({ data: new Float32Array(hardwareRate).fill(0.25) }))
    speak()
    await waitFor(() => expect(box.value).toBe('fix small red bug'), { timeout: 2500 })
    expect(useStore.getState().assistantDraft).toBe('fix the bug')
    if (phase === 'finishing') await stop()
    else {
      act(() => {
        if (phase === 'reset') useStore.setState((s) => ({ assistantGeneration: s.assistantGeneration + 1 }))
        else if (phase === 'replacement') useStore.getState().setAssistantDraft('another draft')
        else useStore.getState().setAssistantDraft(phase === 'prefix' ? 'now ' + box.value : box.value + '!')
      })
      expect(track.stop).toHaveBeenCalled()
      expect(stream.mock.calls.filter(([packet]) => packet.cancel)).toHaveLength(1)
    }
    const reason = phase === 'finishing' ? 'Stream ended' : 'Check the draft. Words may be missing or unconfirmed.'
    const kept = phase === 'replacement' || phase === 'reset' ? '' : 'Confirmed words were kept. Check the text before sending.'
    expect((await screen.findByRole('alert', {}, { timeout: 2500 })).textContent).toBe(reason + kept)
    if (phase === 'replacement') expect(box.value).toBe('another draft')
    else if (phase === 'reset') expect(box.value).toBe('fix the bug')
    else {
      const text = phase === 'finishing' ? 'fix small bug' : phase === 'prefix' ? 'now fix small bug' : 'fix small bug!'
      const caret = phase === 'prefix' ? 13 : 9
      await waitFor(() => expect([box.value, box.selectionStart, box.selectionEnd]).toEqual([text, caret, caret]))
    }
    expect(useStore.getState().assistantDraft).toBe(box.value)
    expect(stream.mock.calls.filter(([params]) => !params.cancel)).toHaveLength(phase === 'finishing' ? 3 : 2)
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
    expect(api.assistantPrompt).not.toHaveBeenCalled()
  })

  it.each(['unmount', 'capabilities', 'textarea', 'local', 'empty final', 'cancel', 'Escape', 'server', 'member', 'shifted text', 'new draft'])(
    'handles a partial result on %s', async (action) => {
      stream.mockImplementation(async ({ seq, final }) => seq && !final
        ? { committed: 'small', tentative: 'red' }
        : { committed: '', tentative: '' })
      const textarea = { current: document.createElement('textarea') }
      textarea.current.value = 'fix the bug'
      textarea.current.setSelectionRange(4, 7)
      const insert = vi.fn((value: string) => { textarea.current.value = value })
      const preview = vi.fn((value: string) => { textarea.current.value = value })
      const view = render(<DictationButton textarea={textarea} onInsert={insert} onPreview={preview} />)
      fireEvent.click(mic())
      start()
      await screen.findByRole('button', { name: 'Dictate', pressed: true })
      act(() => worklet?.port.onmessage?.({ data: new Float32Array(hardwareRate).fill(0.25) }))
      await waitFor(() => expect(textarea.current.value).toBe('fix small red bug'), { timeout: 2500 })
      expect(preview).toHaveBeenCalledWith('fix Listening… bug')
      expect(preview).toHaveBeenLastCalledWith('fix small red bug')
      expect(insert).not.toHaveBeenCalled()
      if (action === 'unmount') view.unmount()
      if (action === 'capabilities') act(() => useStore.setState({ capabilities: { gateway: 'local', methods: [], ws: [] } }))
      if (action === 'textarea') {
        textarea.current = textarea.current.cloneNode() as HTMLTextAreaElement
        textarea.current.value = 'fix small red bug!'
        view.rerender(<DictationButton textarea={textarea} onInsert={insert} />)
      }
      if (action === 'local') {
        act(() => useStore.setState({ info: { ...hostedInfo, features: [...features, 'dictation', 'dictation.local'] } }))
        expect(insert).not.toHaveBeenCalled()
        await stop()
      }
      if (action === 'empty final') await stop()
      if (action === 'cancel' || action === 'Escape') {
        const button = screen.getByRole('button', { name: 'Cancel dictation' })
        if (action === 'cancel') fireEvent.click(button)
        else fireEvent.keyDown(button, { key: 'Escape' })
        await waitFor(() => expect([textarea.current.value, textarea.current.selectionStart, textarea.current.selectionEnd]).toEqual(['fix the bug', 4, 7]))
      } else if (action === 'member' || action === 'server') {
        act(() => useStore.setState({ identityKey: action === 'member' ? 'bob@one' : 'alice@two' }))
        expect(insert).not.toHaveBeenCalled()
      } else if (action === 'shifted text' || action === 'new draft') {
        if (action === 'shifted text') {
          textarea.current.value = 'new small red bug'
          await stop()
          await waitFor(() => expect(mic()).toBeDefined())
        } else view.rerender(<DictationButton textarea={{ current: textarea.current }} onInsert={insert} />)
        expect(insert).not.toHaveBeenCalled()
      } else {
        await waitFor(() => expect(textarea.current.value).toBe(action === 'textarea' ? 'fix small bug!' : action === 'capabilities' ? 'fix the bug' : 'fix small bug'))
      }
      expect(api.dictationTranscribe).not.toHaveBeenCalled()
    },
  )

  it.each(['cancel', 'identity', 'unmount'])('ignores a pending result after %s', async (action) => {
    let reject!: (err: Error) => void
    stream.mockImplementation(({ final }) => final
      ? new Promise((_, fail) => { reject = fail })
      : Promise.resolve({ committed: '', tentative: '' }))
    const textarea = { current: document.createElement('textarea') }
    textarea.current.value = 'draft'
    const insert = vi.fn((value: string) => { textarea.current.value = value })
    const view = render(<DictationButton textarea={textarea} onInsert={insert} />)
    fireEvent.click(mic())
    start()
    await stop()
    await waitFor(() => expect(reject).toBeDefined())
    if (action === 'cancel') fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    else if (action === 'identity') act(() => useStore.setState({ identityKey: 'bob@one' }))
    else view.unmount()
    insert.mockClear()
    await act(async () => reject(new Error('Stream ended')))
    expect(insert).not.toHaveBeenCalled()
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  it('discloses before microphone access, then streams and cancels without sending private names', async () => {
    const box = mount()
    box.setSelectionRange(11, 11)
    fireEvent.pointerDown(mic(), { button: 0, pointerId: 1 })
    fireEvent.pointerUp(mic(), { button: 0, pointerId: 1 })
    fireEvent.click(mic(), { detail: 1 })
    const dialog = screen.getByRole('dialog')
    expect(dialog.textContent).toContain('Deepgram in the US')
    expect(dialog.textContent).toContain('fixed public glossary')
    expect(dialog.querySelectorAll('a')).toHaveLength(2)
    expect(document.activeElement).toBe(dialog)
    fireEvent.keyDown(dialog, { key: 'Enter', repeat: true })
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(getUserMedia).not.toHaveBeenCalled()
    expect(stream).not.toHaveBeenCalled()

    fireEvent.click(mic())
    start()
    await stop()
    await waitFor(() => expect(box.value).toBe('fix the bug done'))
    const session = stream.mock.calls[0][0].session
    expect(stream.mock.calls[0][0]).toEqual({ ...pair, provider: 'deepgram', terms_version: 2, session, seq: 0 })
    expect(stream.mock.calls[1][0]).toEqual({ ...pair, provider: 'deepgram', terms_version: 2, session, seq: 1, final: true, audio_base64: expect.any(String) })

    fireEvent.click(mic())
    await waitFor(() => expect(box.value).toContain('Listening…'))
    const second = stream.mock.calls[2][0].session
    expect(second).not.toBe(session)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    await waitFor(() => expect(stream.mock.calls.at(-1)![0]).toEqual({ ...pair, provider: 'deepgram', terms_version: 2, session: second, seq: 1, cancel: true }))
    act(() => useStore.setState({ identityKey: 'bob@one' }))
    expect(screen.queryByRole('button', { name: 'Dictate' })).toBeNull()
    act(() => useStore.setState({ identityKey: 'alice@one', info: { ...hostedInfo, dictation_server_id: 'two' },
      dictationReady: { ...useStore.getState().dictationReady!, server: 'two' } }))
    fireEvent.click(mic())
    expect(screen.getByRole('dialog')).toBeTruthy()
    expect(getUserMedia).toHaveBeenCalledTimes(2)
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
    expect(api.assistantPrompt).not.toHaveBeenCalled()
  })

  it.each(['opening', 'finishing'])('stops on a refusal while %s, without replaying the audio as a clip', async (when) => {
    const refusal = 'Deepgram dictation is unavailable; try again later'
    stream.mockImplementation(async (params) => {
      if (when === 'opening' ? params.seq === 0 : params.final) throw new Error(refusal)
      return { committed: '', tentative: '' }
    })
    const box = mount()
    fireEvent.click(mic())
    start()
    if (when === 'finishing') await stop()
    expect((await screen.findByRole('alert')).textContent).toBe(refusal)
    expect(track.stop).toHaveBeenCalled()
    expect(box.value).toBe('fix the bug')
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  it('remembers a local choice per identity and requires disclosure again before using hosted clips', async () => {
    const info = { ...hostedInfo, features: [...features, 'dictation', 'dictation.local', 'dictation.live'] }
    useStore.setState({ info })
    connect(['dictation.transcribe', 'assistant.prompt'])
    const clips = vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'done' })
    mount()
    fireEvent.click(mic())
    expect(screen.queryByRole('dialog')).toBeNull()
    await stop()
    await waitFor(() => expect(clips).toHaveBeenCalledTimes(1))
    expect(clips.mock.calls[0][0].hints).toContain('cloudfield')
    expect(clips.mock.calls[0][0]).not.toHaveProperty('provider')

    fireEvent.click(screen.getByRole('button', { name: 'Dictation options' }))
    expect(screen.getByRole('radio', { name: 'Local server', checked: true })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Save choice' }))
    expect(readChoice(scope)).toEqual({ provider: 'local' })
    expect(readChoice('alice@two')).toBeNull()
    expect(getUserMedia).toHaveBeenCalledTimes(1)
    fireEvent.click(mic())
    await stop()
    await waitFor(() => expect(clips).toHaveBeenCalledTimes(2))
    expect(clips.mock.calls[1][0]).not.toHaveProperty('provider')

    fireEvent.click(screen.getByRole('button', { name: 'Dictation options' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Hosted, Deepgram (US)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Use hosted' }))
    expect(getUserMedia).toHaveBeenCalledTimes(2)
    fireEvent.click(mic())
    await stop()
    await waitFor(() => expect(clips).toHaveBeenCalledTimes(3))
    expect(clips.mock.calls[2][0]).toEqual({ ...pair, provider: 'deepgram', terms_version: 2, session: expect.stringMatching(/^[0-9a-f-]{36}$/), audio_base64: expect.any(String) })
    expect(stream).not.toHaveBeenCalled()
  })
})

describe('DictationButton with live text', () => {
  const stream = vi.mocked(api.dictationStream)
  const words = (params: DictationStreamParams): Promise<DictationStreamResult> =>
    Promise.resolve(params.seq === 0 ? { committed: '', tentative: '' } : { committed: 'hello', tentative: `world ${params.seq}` })
  const speak = (seconds: number) => act(() => worklet?.port.onmessage?.({ data: new Float32Array(hardwareRate * seconds).fill(0.25) }))
  const greyed = () => document.querySelector('[data-slot="dictation-veil"] [data-slot="dictation-live"]')?.textContent ?? null
  const typed = (box: HTMLTextAreaElement) => {
    const event = new InputEvent('beforeinput', { inputType: 'insertText', data: 'x', bubbles: true, cancelable: true })
    box.dispatchEvent(event)
    return !event.defaultPrevented
  }

  async function record(box: HTMLTextAreaElement, end = 4) {
    box.setSelectionRange(4, end)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    const stop = await screen.findByRole('button', { name: 'Dictate', pressed: true })
    speak(1)
    await act(() => vi.advanceTimersByTimeAsync(1000))
    await waitFor(() => expect(box.value).toBe(end === 4 ? 'fix hello world 1 the bug' : 'fix hello world 1 bug'))
    return stop
  }

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'], shouldAdvanceTime: true })
    useStore.setState({ info: { ...serverInfo, member: alice, features: ['dictation', 'dictation.live'] } })
  })

  afterEach(() => vi.useRealTimers())

  it.each([
    [undefined, 'one', 'opening'],
    ['one', undefined, 'recording'],
    ['one', 'two', 'recording'],
    ['one', 'two', 'replacement'],
  ] as const)('checks the local preview from %s to %s during %s', async (from, to, phase) => {
    const identityKey = useStore.getState().identityKey
    const info = { ...serverInfo, member: alice, features: ['dictation', 'dictation.live'] }
    useStore.setState({ identityKey: 'local-preview', info: { ...info, dictation_server_id: from } })
    stream.mockImplementation(words)
    const box = mount()
    try {
      if (phase === 'opening') {
        box.setSelectionRange(4, 7)
        fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
        await waitFor(() => expect(box.value).toBe('fix Listening… bug'))
      } else await record(box, 7)
      if (phase === 'replacement') act(() => useStore.getState().setAssistantDraft('another draft'))
      const calls = stream.mock.calls.length
      act(() => useStore.setState({ info: { ...info, dictation_server_id: to } }))
      await act(() => vi.advanceTimersByTimeAsync(1000))
      const expected = phase === 'replacement' ? 'another draft' : 'fix the bug'
      expect(box.value).toBe(expected)
      expect(useStore.getState().assistantDraft).toBe(expected)
      if (phase !== 'replacement') await waitFor(() => expect([box.selectionStart, box.selectionEnd]).toEqual([4, 7]))
      expect(track.stop).toHaveBeenCalledOnce()
      expect(stream).toHaveBeenCalledTimes(calls)
      expect(api.dictationTranscribe).not.toHaveBeenCalled()
    } finally {
      cleanup()
      useStore.setState({ identityKey })
    }
  })

  it('restores the assistant draft on leaving local live dictation', async () => {
    stream.mockImplementation(words)
    const box = mount()
    await record(box, 7)
    act(() => useStore.setState({ staleSince: 1 }))
    expect(track.stop).not.toHaveBeenCalled()
    act(() => useStore.setState({ staleSince: null }))
    cleanup()
    expect(useStore.getState().assistantDraft).toBe('fix the bug')
  })

  it('restores a local selection when the recorder leaves the composer', async () => {
    stream.mockImplementation(words)
    function Composer({ active }: { active: boolean }) {
      const textarea = useRef<HTMLTextAreaElement>(null)
      const [value, setValue] = useState('fix the bug')
      return <>
        <textarea ref={textarea} value={value} onChange={(event) => setValue(event.target.value)} />
        {active && <DictationButton textarea={textarea} onInsert={setValue} />}
      </>
    }
    const view = render(<Composer active />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    await record(box, 7)
    view.rerender(<Composer active={false} />)
    expect(box.value).toBe('fix the bug')
    await waitFor(() => expect([box.selectionStart, box.selectionEnd]).toEqual([4, 7]))
  })

  it.each(['live', 'clip', 'refresh', 'switch'])('handles a replacement local task during %s recording', async (mode) => {
    stream.mockImplementation(words)
    const clips = vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'complete' })
    if (mode === 'clip') useStore.setState({ info: { ...serverInfo, member: alice, features: ['dictation'] } })
    render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    if (mode === 'clip') {
      fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
      await screen.findByRole('button', { name: 'Dictate', pressed: true })
      speak(1)
    } else await record(box)
    fireEvent.click(screen.getByText('Replace'))
    expect(box.value).toBe('replacement')
    if (mode === 'refresh' || mode === 'switch') {
      const { info, capabilities, identityKey } = useStore.getState()
      act(() => useStore.setState({ info: null, capabilities: null }))
      expect(track.stop).not.toHaveBeenCalled()
      if (mode === 'switch') {
        act(() => useStore.setState({ info, capabilities, identityKey: 'other@two' }))
        expect(track.stop).toHaveBeenCalledTimes(1)
        expect(clips).not.toHaveBeenCalled()
        expect(box.value).toBe('replacement')
        act(() => useStore.setState({ identityKey }))
        return
      }
      act(() => useStore.setState({ info, capabilities }))
    }
    speak(1)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: true }))
    await waitFor(() => expect(box.value).toBe('replacement complete'))
    expect(screen.getByTestId('saved').textContent).toBe(box.value)
    expect(clips).toHaveBeenCalledTimes(1)
    expect(wav(clips.mock.calls[0][0].audio_base64).getUint32(40, true)).toBe(3 * 16_000 * 2)
  })

  it.each(['stop', 'cancel', 'replace', 'composition', 'interruption', 'tentative'])('updates a local task on %s', async (action) => {
    stream.mockImplementation(async (params) => params.final
      ? { committed: 'hello again', tentative: '' }
      : { committed: action === 'tentative' ? '' : 'hello', tentative: 'world' })
    render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    box.setSelectionRange(4, 7)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    const stop = await screen.findByRole('button', { name: 'Dictate', pressed: true })
    speak(1)
    await act(() => vi.advanceTimersByTimeAsync(1000))
    const saved = action === 'tentative' ? 'fix the bug' : 'fix hello bug'
    expect(box.value).toBe(action === 'tentative' ? 'fix world bug' : 'fix hello world bug')
    expect(screen.getByTestId('saved').textContent).toBe(saved)
    let expected = saved
    if (action === 'stop') {
      fireEvent.click(stop)
      expected = 'fix hello again bug'
    } else if (action === 'cancel') {
      fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
      expected = 'fix the bug'
    } else if (action === 'replace') {
      fireEvent.click(screen.getByText('Replace'))
      expected = 'replacement'
    } else if (action === 'composition') fireEvent.compositionStart(box)
    else act(() => useStore.setState({ info: { ...serverInfo, member: alice, features: ['dictation'] } }))
    await waitFor(() => expect(box.value).toBe(expected))
    expect(screen.getByTestId('saved').textContent).toBe(expected)
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  const finishWord = 'Finish typing the current word to insert your dictation.'

  it.each(['before recording', 'during transcription', 'cancel', 'Escape', 'replacement', 'unmount'])('handles local task composition %s', async (when) => {
    useStore.setState({ info: { ...serverInfo, member: alice, features: ['dictation'] } })
    let finish!: (answer: { text: string }) => void
    vi.mocked(api.dictationTranscribe).mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
    const view = render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    if (when === 'before recording') fireEvent.compositionStart(box)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    const stop = await screen.findByRole('button', { name: 'Dictate', pressed: true })
    speak(1)
    expect(screen.queryByText(finishWord)).toBeNull()
    fireEvent.click(stop)
    await waitFor(() => expect(api.dictationTranscribe).toHaveBeenCalledTimes(1))
    if (when !== 'before recording') fireEvent.compositionStart(box)
    fireEvent.input(box, { target: { value: 'fix 新 bug' }, isComposing: true })
    expect(screen.queryByText(finishWord)).toBeNull()
    await act(async () => finish({ text: 'hello' }))
    const prompt = screen.getByText(finishWord)
    expect(prompt.classList.contains('sr-only')).toBe(false)
    expect(prompt.getAttribute('role')).toBe('status')
    expect(prompt.parentElement?.hasAttribute('data-dictation-word')).toBe(true)
    expect(box.value).toBe('fix 新 bug')
    expect(screen.getByTestId('saved').textContent).toBe(box.value)
    if (when === 'replacement') {
      view.rerender(<TaskDraft fieldKey={1} />)
      fireEvent.compositionEnd(box)
      await act(() => vi.advanceTimersByTimeAsync(10))
      expect(screen.queryByText(finishWord)).toBeNull()
      expect(screen.getByTestId('saved').textContent).toBe('fix 新 bug')
      return
    }
    if (when === 'Escape') fireEvent.keyDown(box, { key: 'Escape' })
    if (when === 'unmount') view.unmount()
    if (when === 'cancel') fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    fireEvent.compositionEnd(box)
    if (when !== 'unmount') {
      fireEvent.input(box, { target: { value: 'fix 新規 bug' } })
      box.setSelectionRange(7, 7)
    }
    await act(() => vi.advanceTimersByTimeAsync(10))
    expect(screen.queryByText(finishWord)).toBeNull()
    const expected = when === 'cancel' || when === 'Escape' ? 'fix 新規 bug' : when === 'unmount' ? 'fix 新 bug' : 'fix 新規 hello bug'
    expect(box.value).toBe(expected)
    if (when !== 'unmount') expect(screen.getByTestId('saved').textContent).toBe(expected)
    expect(getUserMedia).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['recording', 'button', 7, 'fix hello 新 bug', 'fix the 新 bug'],
    ['finishing', 'Escape', 7, '新 fix hello bug', '新 fix the bug'],
    ['recording', 'Escape', 7, '', 'fix the bug'],
    ['finishing', 'button', 4, 'fix hello 新 the bug', 'fix 新 the bug'],
    ['recording', 'button', 4, '', 'fix the bug'],
    ['finishing', 'button', 7, 'fix he新lo bug', 'fix he新lo bug'],
  ] as const)('cancels local composition during %s via %s at %i with "%s"', async (phase, via, end, edit, expected) => {
    let finish!: (answer: DictationStreamResult) => void
    stream.mockImplementation((params) => params.final ? new Promise((resolve) => { finish = resolve }) : words(params))
    render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    const stop = await record(box, end)
    if (phase === 'finishing') {
      fireEvent.click(stop)
      await waitFor(() => expect(finish).toBeDefined())
    }
    fireEvent.compositionStart(box)
    if (edit) fireEvent.input(box, { target: { value: edit }, isComposing: true })
    if (via === 'Escape') fireEvent.keyDown(box, { key: 'Escape' })
    else fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    expect(box.value).toBe(expected)
    fireEvent.compositionEnd(box)
    if (phase === 'finishing') await act(async () => finish({ committed: 'hello again', tentative: '' }))
    await act(() => vi.advanceTimersByTimeAsync(10))
    expect(box.value).toBe(expected)
    expect(screen.getByTestId('saved').textContent).toBe(expected)
  })

  it('keeps the current task when the composing field is replaced', async () => {
    stream.mockImplementation(words)
    const view = render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    await record(box, 7)
    fireEvent.compositionStart(box)
    fireEvent.input(box, { target: { value: 'fix hello 新 bug' }, isComposing: true })
    view.rerender(<TaskDraft fieldKey={1} />)
    fireEvent.compositionEnd(box)
    expect(screen.queryByRole('button', { name: 'Cancel dictation' })).toBeNull()
    expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('fix hello 新 bug')
    expect(screen.getByTestId('saved').textContent).toBe('fix hello 新 bug')
  })

  it.each(['recording', 'finishing'])('settles local composition while %s', async (phase) => {
    let finish!: (answer: DictationStreamResult) => void
    stream.mockImplementation((params) => params.final ? new Promise((resolve) => { finish = resolve }) : words(params))
    vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'hello again' })
    render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    const stop = await record(box)
    if (phase === 'finishing') {
      fireEvent.click(stop)
      await waitFor(() => expect(finish).toBeDefined())
    }
    fireEvent.compositionStart(box)
    expect(box.value).toBe('fix hello the bug')
    fireEvent.input(box, { target: { value: 'fix hello 新 the bug' }, isComposing: true })
    if (phase === 'recording') {
      fireEvent.click(stop)
      await waitFor(() => expect(api.dictationTranscribe).toHaveBeenCalledTimes(1))
      expect(wav(vi.mocked(api.dictationTranscribe).mock.calls[0][0].audio_base64).getUint32(40, true)).toBe(2 * 16_000 * 2)
    } else {
      await act(async () => finish({ committed: 'hello again', tentative: '' }))
      expect(api.dictationTranscribe).not.toHaveBeenCalled()
    }
    expect(box.value).toBe('fix hello 新 the bug')
    expect(await screen.findByText(finishWord)).toBeTruthy()
    box.setSelectionRange(12, 12)
    fireEvent.compositionEnd(box)
    await waitFor(() => expect(box.value).toBe('fix 新 hello again the bug'))
    expect(screen.getByTestId('saved').textContent).toBe(box.value)
    expect(getUserMedia).toHaveBeenCalledTimes(1)
  })

  it('replaces the confirmed local task range once after a stream interruption', async () => {
    stream.mockImplementation((params) => params.seq === 2 ? Promise.reject(new Error('busy')) : words(params))
    vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'hello world' })
    render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    const stop = await record(box)
    speak(1)
    await act(() => vi.advanceTimersByTimeAsync(1000))
    expect(screen.getByTestId('saved').textContent).toBe('fix hello the bug')
    expect(box.value).toBe('fix hello the bug')
    fireEvent.click(stop)
    await waitFor(() => expect(box.value).toBe('fix hello world the bug'))
    expect(screen.getByTestId('saved').textContent).toBe(box.value)
  })

  it.each(['task', 'composer'])('uses one local clip for a %s when live support ends during finish', async (field) => {
    let finish = (_: DictationStreamResult) => {}
    stream.mockImplementation((params) => params.final ? new Promise((resolve) => { finish = resolve }) : words(params))
    const clips = vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'complete' })
    if (field === 'task') render(<TaskDraft />)
    const box = field === 'task' ? screen.getByRole('textbox') as HTMLTextAreaElement : mount()
    const stop = await record(box)
    fireEvent.click(stop)
    await waitFor(() => expect(stream.mock.calls.at(-1)?.[0].final).toBe(true))
    act(() => useStore.setState({ capabilities: { gateway: 'local', methods: ['dictation.transcribe'], ws: [] } }))
    await waitFor(() => expect(box.value).toBe('fix complete the bug'))
    await act(async () => finish({ committed: 'later', tentative: '' }))
    expect(box.value).toBe('fix complete the bug')
    if (field === 'task') expect(screen.getByTestId('saved').textContent).toBe(box.value)
    expect(clips).toHaveBeenCalledTimes(1)
    expect(clips.mock.calls[0][0]).not.toHaveProperty('provider')
    expect(wav(clips.mock.calls[0][0].audio_base64).getUint32(40, true)).toBe(2 * 16_000 * 2)
  })

  it.each(['cancel', 'stop', 'unavailable'])('keeps a local task through live changes until %s', async (action) => {
    stream.mockImplementation(words)
    const clips = vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'complete' })
    render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    const stop = await record(box)
    act(() => useStore.setState({ info: { ...serverInfo, member: alice, features: ['dictation'] } }))
    expect(box.value).toBe('fix hello the bug')
    expect(track.stop).not.toHaveBeenCalled()
    if (action === 'cancel') fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    else if (action === 'stop') fireEvent.click(stop)
    else act(() => useStore.setState({ capabilities: { gateway: 'local', methods: ['dictation.stream'], ws: [] } }))
    const expected = action === 'cancel' ? 'fix the bug' : action === 'stop' ? 'fix complete the bug' : 'fix hello the bug'
    await waitFor(() => expect(track.stop).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(box.value).toBe(expected))
    expect(screen.getByTestId('saved').textContent).toBe(expected)
    expect(clips).toHaveBeenCalledTimes(action === 'stop' ? 1 : 0)
  })

  it.each([true, false])('keeps local task edits during startup with composition %s', async (compose) => {
    stream.mockImplementation(words)
    useStore.setState({ identityKey: 'alice@one' })
    saveChoice('alice@one', null)
    let allow = (_: { getTracks: () => typeof track[] }) => {}
    getUserMedia.mockImplementationOnce(() => new Promise((resolve) => { allow = resolve }))
    render(<TaskDraft />)
    const box = screen.getByRole('textbox') as HTMLTextAreaElement
    if (compose) fireEvent.compositionStart(box)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    fireEvent.change(box, { target: { value: 'new draft' } })
    box.setSelectionRange(4, 4)
    act(() => saveChoice('alice@one', { provider: 'local' }))
    await act(async () => allow({ getTracks: () => [track] }))
    expect(box.value).toBe(compose ? 'new draft' : 'new Listening… draft')
    if (compose) fireEvent.compositionEnd(box)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    expect(box.value).toBe('new draft')
    expect(screen.getByTestId('saved').textContent).toBe(box.value)
    act(() => saveChoice('alice@one', null))
  })

  it('keeps confirmed local words when live dictation becomes unavailable', async () => {
    stream.mockImplementation(words)
    const box = mount()
    await record(box)
    act(() => useStore.setState({ info: { ...serverInfo, member: alice, features: ['dictation'] } }))
    await waitFor(() => expect(box.value).toBe('fix hello the bug'))
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
  })

  it('shows the words greyed at the caret while recording, then puts the final text there', async () => {
    let finish = (_: DictationStreamResult) => {}
    stream.mockImplementation((params) => params.final ? new Promise((resolve) => { finish = resolve }) : words(params))
    const box = mount()
    box.setSelectionRange(4, 4)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    const stop = await screen.findByRole('button', { name: 'Dictate', pressed: true })
    expect(box.value).toBe('fix Listening… the bug')
    expect(greyed()).toBe('Listening…')
    expect(stream.mock.calls[0][0]).toEqual({ session: expect.any(String), seq: 0, hints: expect.arrayContaining(['cloudfield']) })

    speak(1)
    await act(() => vi.advanceTimersByTimeAsync(1000))
    await waitFor(() => expect(box.value).toBe('fix hello world 1 the bug'))
    expect(greyed()).toBe('hello world 1')
    expect(typed(box)).toBe(false)
    expect((screen.getByRole('button', { name: /^Send/ }) as HTMLButtonElement).disabled).toBe(true)

    fireEvent.click(stop)
    expect(await screen.findByText('Finishing…')).toBeTruthy()
    const last = stream.mock.calls.at(-1)![0]
    expect([last.seq, atob(last.audio_base64 ?? '').length, last.final]).toEqual([2, 32_000, true])
    await act(async () => finish({ committed: 'Hello world.', tentative: '' }))

    await waitFor(() => expect(box.value).toBe('fix Hello world. the bug'))
    expect(greyed()).toBeNull()
    expect(typed(box)).toBe(true)
    await waitFor(() => expect(document.activeElement).toBe(box))
    expect(box.selectionStart).toBe('fix Hello world.'.length)
    expect(screen.getByRole('status').textContent).toBe('Dictation inserted')
    expect(api.dictationTranscribe).not.toHaveBeenCalled()
    expect(api.assistantPrompt).not.toHaveBeenCalled()
  })

  it('puts the box back and says so when the final text is empty', async () => {
    stream.mockImplementation((params) => params.final ? Promise.resolve({ committed: '', tentative: '' }) : words(params))
    const box = mount()
    fireEvent.click(await record(box))
    expect(await screen.findByText('No speech was recognized.')).toBeTruthy()
    expect(box.value).toBe('fix the bug')
    expect(greyed()).toBeNull()
  })

  it('puts the box back on Escape and drops the session without waiting', async () => {
    stream.mockImplementation(words)
    const box = mount()
    await record(box)
    act(() => {
      fireEvent.keyDown(box, { key: 'Escape' })
    })
    expect(box.value).toBe('fix the bug')
    expect(greyed()).toBeNull()
    expect(track.stop).toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Dictate', pressed: false })).toBeTruthy()
    await waitFor(() => expect(stream.mock.calls.at(-1)![0]).toEqual({ session: expect.any(String), seq: 2, cancel: true }))
  })

  it('keeps what something else writes into the box while the words are live', async () => {
    stream.mockImplementation((params) => params.final ? Promise.resolve({ committed: 'Hello world.', tentative: '' }) : words(params))
    const box = mount()
    const stop = await record(box)
    act(() => useStore.getState().setAssistantDraft(`${box.value}\n\nRetry: the import`))
    speak(1)
    await act(() => vi.advanceTimersByTimeAsync(1000))
    await waitFor(() => expect(box.value).toBe('fix hello world 2 the bug\n\nRetry: the import'))
    expect(greyed()).toBe('hello world 2')

    act(() => useStore.getState().setAssistantDraft('Retry: the import'))
    fireEvent.click(stop)
    await waitFor(() => expect(box.value).toBe('Retry: the import Hello world.'))
    expect(greyed()).toBeNull()
  })

  it('puts back the selection the words replaced when it is cancelled after something else wrote the box', async () => {
    stream.mockImplementation(words)
    const box = mount()
    box.setSelectionRange(4, 11)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    await screen.findByRole('button', { name: 'Dictate', pressed: true })
    speak(1)
    await act(() => vi.advanceTimersByTimeAsync(1000))
    await waitFor(() => expect(box.value).toBe('fix hello world 1'))
    act(() => useStore.getState().setAssistantDraft(`${box.value}\n\nRetry: the import`))
    act(() => {
      fireEvent.keyDown(box, { key: 'Escape' })
    })
    expect(box.value).toBe('fix the bug\n\nRetry: the import')
  })

  it.each([
    { caret: 4, live: 'fix hello world 1 the bug', written: 'fix hello world 1T', left: 'fix T' },
    { caret: 11, live: 'fix the bug hello world 1', written: 'fix the Thello world 1', left: 'fix the T' },
  ])('takes the words out when something else wrote over the space beside them, leaving "$left"', async ({ caret, live, written, left }) => {
    stream.mockImplementation(words)
    const box = mount()
    box.setSelectionRange(caret, caret)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    await screen.findByRole('button', { name: 'Dictate', pressed: true })
    speak(1)
    await act(() => vi.advanceTimersByTimeAsync(1000))
    await waitFor(() => expect(box.value).toBe(live))
    act(() => useStore.getState().setAssistantDraft(written))
    act(() => {
      fireEvent.keyDown(box, { key: 'Escape' })
    })
    expect(box.value).toBe(left)
  })

  it('shows the pill on at full strength while the microphone starts', async () => {
    let allow = (_: { getTracks: () => typeof track[] }) => {}
    getUserMedia.mockImplementationOnce(() => new Promise((resolve) => { allow = resolve }))
    const box = mount()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    // Button's disabled fade would dim the on fill so the pill reads as unavailable.
    expect((await screen.findByRole('button', { name: 'Dictate', pressed: true })).className.split(' ')).not.toContain('aria-disabled:not-aria-busy:opacity-muted')
    await act(async () => allow({ getTracks: () => [track] }))
    act(() => {
      fireEvent.keyDown(box, { key: 'Escape' })
    })
  })

  it('keeps what was typed while the microphone was starting', async () => {
    stream.mockImplementation(words)
    let allow = (_: { getTracks: () => typeof track[] }) => {}
    getUserMedia.mockImplementationOnce(() => new Promise((resolve) => { allow = resolve }))
    const box = mount()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    fireEvent.change(box, { target: { value: 'fix the bug and the lexer' } })
    box.setSelectionRange(25, 25)
    await act(async () => allow({ getTracks: () => [track] }))
    await waitFor(() => expect(box.value).toBe('fix the bug and the lexer Listening…'))
    act(() => {
      fireEvent.keyDown(box, { key: 'Escape' })
    })
    expect(box.value).toBe('fix the bug and the lexer')
  })

  it.each(['button', 'track'])('transcribes the whole recording after a failed stream request on %s stop', async (source) => {
    stream.mockImplementation((params) => params.seq === 2 ? Promise.reject(new Error('dictation.stream: dictation is busy')) : words(params))
    vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'hello world' })
    const box = mount()
    const stop = await record(box)
    speak(1)
    await act(() => vi.advanceTimersByTimeAsync(1000))
    await waitFor(() => expect(box.value).toBe('fix the bug'))
    expect(greyed()).toBeNull()
    expect(typed(box)).toBe(true)
    expect(screen.getByRole('button', { name: 'Dictate', pressed: true })).toBe(stop)

    if (source === 'track') act(() => track.dispatchEvent(new Event('ended')))
    else fireEvent.click(stop)
    await waitFor(() => expect(box.value).toBe('fix hello world the bug'))
    expect(wav(vi.mocked(api.dictationTranscribe).mock.calls[0][0].audio_base64).getUint32(40, true)).toBe(3 * 16_000 * 2)
    expect(stream).toHaveBeenCalledTimes(3)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('uses the old path when the gateway does not forward dictation.stream', async () => {
    useStore.setState({ capabilities: { gateway: 'local', methods: ['dictation.transcribe', 'assistant.prompt'], ws: [] } })
    vi.mocked(api.dictationTranscribe).mockResolvedValue({ text: 'hello' })
    const box = mount()
    box.setSelectionRange(11, 11)
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    fireEvent.click(await screen.findByRole('button', { name: 'Dictate', pressed: true }))
    await waitFor(() => expect(box.value).toBe('fix the bug hello'))
    expect(stream).not.toHaveBeenCalled()
  })
})

describe('withoutTranscript', () => {
  // `draft` with `said` put at the selection is what dictation wrote; `now` is the box after something else wrote it.
  it.each([
    { name: 'text added after the words', draft: 'fix the bug', at: [4, 4], said: 'hello', now: 'fix hello the bug\n\nRetry', left: 'fix the bug\n\nRetry', caret: [4, 4] },
    { name: 'a replaced selection goes back', draft: 'fix the bug', at: [4, 11], said: 'hello', now: 'fix hello\n\nRetry', left: 'fix the bug\n\nRetry', caret: [4, 11] },
    { name: 'the space after the words taken', draft: 'fix the bug', at: [4, 4], said: 'hello', now: 'fix helloT', left: 'fix T', caret: [4, 4] },
    { name: 'the space before the words taken', draft: 'fix the bug', at: [11, 11], said: 'hello', now: 'fix the Thello', left: 'fix the T', caret: [9, 9] },
    { name: 'text put between that space and the words', draft: 'fix', at: [3, 3], said: 'hello', now: 'fix Thello', left: 'fix T', caret: [5, 5] },
    { name: 'short words that also sit inside another word', draft: 'fix the bug', at: [11, 11], said: 'he', now: 'Fix: the bug he', left: 'Fix: the bug', caret: [12, 12] },
    { name: 'words the draft already holds', draft: 'fix the bug', at: [11, 11], said: 'the', now: 'Review the bug the', left: 'Review the bug', caret: [14, 14] },
    { name: 'the whole box replaced', draft: 'fix the bug', at: [11, 11], said: 'he', now: 'Fix the login', left: 'Fix the login', caret: [13, 13] },
    { name: 'the words themselves changed', draft: 'fix the bug', at: [4, 4], said: 'hello world', now: 'fix hello, world the bug', left: 'fix hello, world the bug', caret: [24, 24] },
  ])('$name', ({ draft, at: [start, end], said, now, left, caret }) => {
    const { body, caret: after } = insertTranscript(draft, said, start, end)
    expect(withoutTranscript({ body, start: after - said.length, end: after }, { value: draft, start, end }, now)).toEqual({ value: left, start: caret[0], end: caret[1] })
  })
})

describe('insertTranscript', () => {
  it('spaces the text from the words around the caret and replaces a selection', () => {
    expect(insertTranscript('fix the bug', 'now', 11, 11)).toEqual({ body: 'fix the bug now', caret: 15 })
    expect(insertTranscript('fix the bug', 'a', 4, 7)).toEqual({ body: 'fix a bug', caret: 5 })
    expect(insertTranscript('', 'hello', 0, 0)).toEqual({ body: 'hello', caret: 5 })
  })

  it('keeps punctuation and brackets attached', () => {
    expect(insertTranscript('keep the old.', 'one', 12, 12)).toEqual({ body: 'keep the old one.', caret: 16 })
    expect(insertTranscript('Done.', 'next', 5, 5)).toEqual({ body: 'Done. next', caret: 10 })
    expect(insertTranscript('call ()', 'it', 6, 6)).toEqual({ body: 'call (it)', caret: 8 })
    expect(insertTranscript('a, b', 'and', 1, 1)).toEqual({ body: 'a and, b', caret: 5 })
  })
})
