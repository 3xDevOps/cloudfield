import { startLive } from '@/components/dictation/live'
import type * as apiModule from '@/lib/api'
import { api, type DictationStreamParams, type DictationStreamResult } from '@/lib/api'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const stream = vi.mocked(api.dictationStream)

/** Audio as the recorder hands it over: what was spoken since the last take, at 16 kHz. */
function microphone() {
  let pending = new Float32Array(0)
  return {
    speak: (seconds: number) => {
      const next = new Float32Array(pending.length + seconds * 16_000)
      next.set(pending)
      next.fill(0.25, pending.length)
      pending = next
    },
    take: () => {
      const out = pending
      pending = new Float32Array(0)
      return out
    },
  }
}

function start(mic = microphone()) {
  const onText = vi.fn()
  const onFail = vi.fn()
  const live = startLive({ take: mic.take, hints: ['cloudfield'], onText, onFail })
  return { mic, live, onText, onFail }
}

function bytes(params: DictationStreamParams): number {
  return params.audio_base64 ? atob(params.audio_base64).length : 0
}

const said = (params: DictationStreamParams): DictationStreamResult =>
  params.final ? { committed: ' fix the importer. ', tentative: '' } : { committed: 'fix', tentative: `the ${params.seq}` }

beforeEach(() => {
  vi.useFakeTimers()
  stream.mockReset()
})

afterEach(() => vi.useRealTimers())

describe('startLive', () => {
  it.each(['deepgram', 'local'])('finishes an empty result with %s', async (provider) => {
    const mic = microphone()
    stream.mockImplementation(async ({ seq, final }) => ({
      committed: seq && !final ? ' hello ' : '',
      tentative: 'there',
    }))
    const live = startLive({
      take: mic.take, onText: vi.fn(), onFail: vi.fn(),
      ...(provider === 'deepgram' ? { expected_server_id: 'one', expected_member_id: 'alice', provider: 'deepgram' as const, terms_version: 2 } : { hints: [] }),
    })
    mic.speak(1)
    await vi.advanceTimersByTimeAsync(1000)
    const expected = provider === 'deepgram' ? 'hello' : ''
    expect(live.confirmed).toBe('hello')
    expect(await live.finish()).toBe(expected)
  })

  it.each([1, 3])('requires current terms before opening with version %i', (terms_version) => {
    expect(() => startLive({
      take: microphone().take, expected_server_id: 'one', expected_member_id: 'alice', provider: 'deepgram', terms_version, onText: vi.fn(), onFail: vi.fn(),
    })).toThrow('Your dictation choice changed.')
    expect(stream).not.toHaveBeenCalled()
  })

  it('checks the recording before each piece and the identity before cleanup', async () => {
    const mic = microphone()
    mic.speak(4)
    let current = true
    stream.mockImplementation(async ({ seq }) => {
      if (seq === 1) current = false
      return { committed: '', tentative: '' }
    })
    const live = startLive({
      take: mic.take, expected_server_id: 'one', expected_member_id: 'alice', provider: 'deepgram', terms_version: 2, onText: vi.fn(), onFail: vi.fn(),
      allowed: () => current, sameIdentity: () => current,
    })
    expect(await live.finish()).toBeNull()
    live.cancel()
    await vi.advanceTimersByTimeAsync(0)
    expect(stream).toHaveBeenCalledTimes(2)
  })

  it.each(['opening first', 'cancel first', 'accepted', 'closed', 'switch'])('orders hosted controls with %s', async (order) => {
    let open = () => {}
    let cancel = () => {}
    let current = true
    const take = vi.fn(() => new Float32Array(16000))
    const onText = vi.fn()
    const onFail = vi.fn()
    stream.mockImplementation(async (params) => {
      if (!params.cancel) {
        await new Promise<void>((resolve) => { open = resolve })
        if (order === 'closed') throw new Error()
      } else {
        if (stream.mock.calls.length === 2) await new Promise<void>((resolve) => { cancel = resolve })
        if (order !== 'accepted') throw new Error()
      }
      return said(params)
    })
    const live = startLive({
      provider: 'deepgram', terms_version: 2, expected_server_id: 'one', expected_member_id: 'alice',
      take, onText, onFail, canCancel: () => current,
    })
    live.cancel()
    live.cancel()
    const packet = { ...stream.mock.calls[0][0], seq: 1, cancel: true }
    expect(stream.mock.calls.slice(1)).toEqual([[packet]])
    const first = order === 'opening first' ? open : cancel
    first()
    await vi.advanceTimersByTimeAsync(0)
    expect(stream).toHaveBeenCalledTimes(2)
    current = order !== 'switch'
    if (first === open) cancel()
    else open()
    await vi.advanceTimersByTimeAsync(0)
    await expect(live.finish()).resolves.toBeNull()
    const follow = order === 'opening first' || order === 'cancel first'
    expect(stream.mock.calls.slice(1)).toEqual(follow ? [[packet], [packet]] : [[packet]])
    expect(take).not.toHaveBeenCalled()
    expect(onText).not.toHaveBeenCalled()
    expect(onFail).not.toHaveBeenCalled()
    expect(live.confirmed).toBe('')
  })

  it.each(['reply', 'failure', 'switch'])('cancels hosted audio once during a pending %s', async (outcome) => {
    const mic = microphone()
    const onText = vi.fn()
    const onFail = vi.fn()
    let current = true
    let settle = () => {}
    stream.mockImplementation(async (params) => {
      if (params.cancel) throw new Error('ended')
      if (params.seq === 1) {
        await new Promise<void>((resolve) => { settle = resolve })
        if (outcome === 'failure') throw new Error('ended')
      }
      return said(params)
    })
    const live = startLive({
      take: mic.take, expected_server_id: 'one', expected_member_id: 'alice', provider: 'deepgram', terms_version: 2, onText, onFail,
      sameIdentity: () => current,
    })
    mic.speak(3)
    await vi.advanceTimersByTimeAsync(1000)
    expect(stream).toHaveBeenCalledTimes(2)
    for (const [packet] of stream.mock.calls) expect(packet).toMatchObject({ expected_server_id: 'one', expected_member_id: 'alice' })
    current = outcome !== 'switch'
    live.cancel()
    live.cancel()
    if (current) {
      expect(stream.mock.calls[2][0]).toEqual({ ...stream.mock.calls[0][0], seq: 2, cancel: true })
    }
    settle()
    await expect(live.finish()).resolves.toBeNull()
    expect(live.confirmed).toBe('')
    expect(onText).not.toHaveBeenCalled()
    expect(onFail).not.toHaveBeenCalled()
    expect(stream).toHaveBeenCalledTimes(current ? 3 : 2)
  })

  it('opens with the hints, then sends what was spoken about once a second', async () => {
    stream.mockImplementation(async (params) => said(params))
    const { mic, onText } = start()
    expect(stream).toHaveBeenCalledTimes(1)
    expect(stream.mock.calls[0][0]).toEqual({ session: expect.stringMatching(/^[A-Za-z0-9_-]{8,64}$/), seq: 0, hints: ['cloudfield'] })

    mic.speak(1)
    await vi.advanceTimersByTimeAsync(1000)
    const [opening, first] = stream.mock.calls.map(([params]) => params)
    expect(first).toEqual({ session: opening.session, seq: 1, audio_base64: expect.any(String) })
    expect(bytes(first)).toBe(32_000)
    expect(onText).toHaveBeenLastCalledWith('fix the 1')

    // Under a quarter second waits for more.
    mic.speak(0.125)
    await vi.advanceTimersByTimeAsync(1000)
    expect(stream).toHaveBeenCalledTimes(2)
    mic.speak(0.25)
    await vi.advanceTimersByTimeAsync(1000)
    expect(stream).toHaveBeenCalledTimes(3)
    expect(bytes(stream.mock.calls[2][0])).toBe(12_000)
  })

  it('sends a backlog after a slow answer in pieces of at most 44000 bytes, never two at once', async () => {
    let inFlight = 0
    let most = 0
    let open = (_: DictationStreamResult) => {}
    stream.mockImplementation(async (params) => {
      most = Math.max(most, ++inFlight)
      const answer = params.seq === 0 ? await new Promise<DictationStreamResult>((resolve) => { open = resolve }) : said(params)
      inFlight--
      return answer
    })
    const { mic } = start()
    mic.speak(3)
    await vi.advanceTimersByTimeAsync(5000)
    expect(stream).toHaveBeenCalledTimes(1)

    open({ committed: '', tentative: '' })
    await vi.advanceTimersByTimeAsync(0)
    const backlog = stream.mock.calls.slice(1).map(([params]) => params)
    expect(backlog.map((params) => [params.seq, bytes(params), params.more])).toEqual([[1, 32_000, true], [2, 32_000, true], [3, 32_000, undefined]])
    expect(most).toBe(1)
  })

  it('sends what is left with final and resolves to the committed text', async () => {
    stream.mockImplementation(async (params) => said(params))
    const { mic, live, onText } = start()
    mic.speak(0.125)
    const text = live.finish()
    await expect(text).resolves.toBe('fix the importer.')
    const last = stream.mock.calls.at(-1)![0]
    expect([last.seq, bytes(last), last.final]).toEqual([1, 4000, true])
    expect(onText).not.toHaveBeenCalled()
  })

  it('finishes with an empty final request when nothing is left', async () => {
    stream.mockImplementation(async (params) => said(params))
    const { live } = start()
    await live.finish()
    expect(stream.mock.calls.at(-1)![0]).toEqual({ session: expect.any(String), seq: 1, final: true })
  })

  it('cancels once the request in flight settles and takes no text from it', async () => {
    let answer = (_: DictationStreamResult) => {}
    stream.mockImplementation((params) => params.seq === 1
      ? new Promise((resolve) => { answer = resolve })
      : Promise.resolve(said(params)))
    const { mic, live, onText } = start()
    mic.speak(1)
    await vi.advanceTimersByTimeAsync(1000)
    live.cancel()
    await vi.advanceTimersByTimeAsync(0)
    expect(stream).toHaveBeenCalledTimes(2)

    answer({ committed: 'fix', tentative: 'the' })
    await vi.advanceTimersByTimeAsync(0)
    expect(stream.mock.calls.at(-1)![0]).toEqual({ session: expect.any(String), seq: 2, cancel: true })
    expect(onText).not.toHaveBeenCalled()
    await expect(live.finish()).resolves.toBeNull()
  })

  it('stops at the first failed request', async () => {
    stream.mockImplementation(async (params) => {
      if (params.seq === 1) throw new Error('dictation.stream: the dictation session ended or the server restarted')
      return said(params)
    })
    const { mic, live, onFail } = start()
    mic.speak(1)
    await vi.advanceTimersByTimeAsync(1000)
    expect(onFail).toHaveBeenCalledTimes(1)

    mic.speak(2)
    await vi.advanceTimersByTimeAsync(3000)
    await expect(live.finish()).resolves.toBeNull()
    expect(stream).toHaveBeenCalledTimes(2)
  })
})
