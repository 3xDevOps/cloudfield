import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useStore } from '@/store'
import { applyEvent } from '@/store/sync'
import { activeTypers, nextTypingExpiry, typingActiveMs, typingLabel, typingTtlMs } from '@/store/typing'
import { alice, bob, run, runRecords, serverInfo, workspace } from '@/test/fixtures'

describe('typingLabel', () => {
  it('names up to three people like Discord and then says several', () => {
    expect(typingLabel([])).toBe('')
    expect(typingLabel(['Alice'])).toBe('Alice is typing')
    expect(typingLabel(['Alice', 'Bob'])).toBe('Alice and Bob are typing')
    expect(typingLabel(['Alice', 'Bob', 'Carol'])).toBe('Alice, Bob and Carol are typing')
    expect(typingLabel(['Alice', 'Bob', 'Carol', 'Dan'])).toBe('Several people are typing')
  })
})

describe('typing entries', () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: 1_000 })
    useStore.setState({ typing: {}, info: serverInfo, runs: runRecords(run()), workspaces: { [workspace.id]: workspace }, members: { [bob.id]: bob } })
  })

  afterEach(() => {
    useStore.setState({ typing: {} })
    vi.useRealTimers()
  })

  it('keeps a resting draft through renewals without keeping the activity glow', () => {
    const { noteTyping } = useStore.getState()
    const entries = () => useStore.getState().typing.run_1
    noteTyping('run_1', 'bob', Date.now(), 'draft')
    expect(nextTypingExpiry(entries(), Date.now())).toBe(1_000 + typingActiveMs)
    vi.advanceTimersByTime(typingActiveMs)
    noteTyping('run_1', 'bob', Date.now(), 'draft', true)
    expect(entries()?.bob?.activeUntil).toBeLessThanOrEqual(Date.now())
    expect(nextTypingExpiry(entries(), Date.now())).toBe(Date.now() + typingTtlMs)
    vi.advanceTimersByTime(typingTtlMs - 1)
    expect(activeTypers(entries(), Date.now(), 'me')).toEqual(['bob'])
    vi.advanceTimersByTime(1)
    expect(entries()).toBeUndefined()
  })

  it('never lists the local member and keeps the longest typist first', () => {
    const { noteTyping } = useStore.getState()
    noteTyping('run_1', 'zed', 1_000)
    noteTyping('run_1', 'me', 1_500)
    noteTyping('run_1', 'amy', 2_000)
    noteTyping('run_1', 'zed', 3_000)
    expect(activeTypers(useStore.getState().typing.run_1, 3_000, 'me')).toEqual(['zed', 'amy'])
  })

  it('drops an entry when the member stops or sends, leaving other runs alone', () => {
    const { noteTyping, clearTyping } = useStore.getState()
    noteTyping('run_1', 'bob', 1_000)
    noteTyping('run_1', 'amy', 1_000)
    noteTyping('run_2', 'bob', 1_000)
    clearTyping('run_1', 'bob')
    expect(Object.keys(useStore.getState().typing.run_1 ?? {})).toEqual(['amy'])
    clearTyping('run_1')
    expect(useStore.getState().typing.run_1).toBeUndefined()
    expect(Object.keys(useStore.getState().typing.run_2 ?? {})).toEqual(['bob'])
  })

  it('ignores self echoes, keeps drafts through room traffic, and drops stale text on a legacy signal', async () => {
    const event = { id: 'x', seq: 0, time: '', workspace_id: workspace.id, run_id: 'run_1', actor_id: bob.id, type: 'run.typing', payload: { text: 'in progress', idle: true } }
    await applyEvent(useStore, { ...event, actor_id: alice.id })
    expect(useStore.getState().typing).toEqual({})
    await applyEvent(useStore, event)
    await applyEvent(useStore, { ...event, type: 'workspace.room_message', payload: { kind: 'comment' } })
    expect(useStore.getState().typing.run_1?.[bob.id]).toMatchObject({ text: 'in progress', activeUntil: 0 })
    await applyEvent(useStore, { ...event, payload: {} })
    expect(useStore.getState().typing.run_1?.[bob.id]?.text).toBe('')
    vi.advanceTimersByTime(6_000)
    expect(useStore.getState().typing.run_1).toBeUndefined()
  })

  it('keeps the last edited tab visible through renewals and stops from another tab', async () => {
    const event = { id: 'x', seq: 0, time: '', workspace_id: workspace.id, run_id: 'run_1', actor_id: bob.id, type: 'run.typing' }
    await applyEvent(useStore, { ...event, payload: { source_id: 'desktop', text: 'first' } })
    await applyEvent(useStore, { ...event, payload: { source_id: 'phone', text: 'second' } })
    await applyEvent(useStore, { ...event, payload: { source_id: 'desktop', text: 'first', idle: true } })
    expect(useStore.getState().typing.run_1?.[bob.id]?.text).toBe('second')
    await applyEvent(useStore, { ...event, payload: { source_id: 'desktop', stopped: true } })
    expect(useStore.getState().typing.run_1?.[bob.id]?.text).toBe('second')
    await applyEvent(useStore, { ...event, payload: { source_id: 'phone', stopped: true } })
    expect(useStore.getState().typing.run_1).toBeUndefined()
  })

  it('does not carry a preview across a gap that could have missed a stop', () => {
    const { noteTyping, setConnection } = useStore.getState()
    setConnection('live')
    noteTyping('run_1', bob.id, Date.now(), 'not sent')
    setConnection('offline')
    setConnection('live')
    expect(useStore.getState().typing).toEqual({})
  })

  it('forgets previews when access or identity changes', () => {
    const { noteTyping, setWorkspaces } = useStore.getState()
    noteTyping('run_1', bob.id, Date.now(), 'private to this session')
    setWorkspaces([])
    expect(useStore.getState().typing).toEqual({})
    noteTyping('run_2', bob.id, Date.now(), 'another draft')
    useStore.setState({ info: { ...serverInfo, member: bob } })
    expect(useStore.getState().typing).toEqual({})
  })
})
