import { act, renderHook, waitFor } from '@testing-library/react'
import { useMentionable } from '@/components/mentions/use-mentionable'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { useStore } from '@/store'
import { alice, bob, vera } from '@/test/fixtures'

const run = { id: 'run_1', workspace_id: 'ws_1' }
const read = vi.spyOn(api, 'runRoomMentionable')
const names = (hook: { result: { current: ReturnType<typeof useMentionable> } }) => hook.result.current.people.map((person) => person.display_name)
const every = { gateway: 'local' as const, methods: ['*'], ws: [] }

describe('useMentionable', () => {
  beforeEach(() => {
    read.mockReset().mockResolvedValue({ member_ids: [bob.id, vera.id, 'mem_unknown'] })
    useStore.setState({ identityKey: 'alice@one', capabilities: every, members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera } })
  })

  it('reads the session once for every box that asks, and only when asked', async () => {
    const first = renderHook(({ wanted }) => useMentionable(run, wanted), { initialProps: { wanted: false } })
    expect(read).not.toHaveBeenCalled()
    first.rerender({ wanted: true })
    const second = renderHook(() => useMentionable(run))
    await waitFor(() => expect(names(second)).toEqual(['Bob', 'Vera']))
    expect(names(first)).toEqual(['Bob', 'Vera'])
    first.unmount()
    expect(names(renderHook(() => useMentionable(run)))).toEqual(['Bob', 'Vera'])
    expect(read).toHaveBeenCalledExactlyOnceWith({ workspace_id: 'ws_1', run_id: 'run_1' })
  })

  it('reads again when the member list is read again, showing the people it has meanwhile', async () => {
    const hook = renderHook(() => useMentionable(run))
    await waitFor(() => expect(names(hook)).toEqual(['Bob', 'Vera']))
    const next = Promise.withResolvers<{ member_ids: string[] }>()
    read.mockReturnValueOnce(next.promise)
    act(() => useStore.getState().setMemberList({ members: [alice, { ...bob, display_name: 'Robert' }, vera] }))
    expect(names(hook)).toEqual(['Robert', 'Vera'])
    await act(async () => next.resolve({ member_ids: [bob.id] }))
    expect(names(hook)).toEqual(['Robert'])
    expect(read).toHaveBeenCalledTimes(2)
  })

  it('shows nobody and asks nothing on a server without mentions', () => {
    useStore.setState({ capabilities: { ...every, methods: ['run.room.post'] } })
    expect(names(renderHook(() => useMentionable(run)))).toEqual([])
    expect(read).not.toHaveBeenCalled()
  })

  it('shows nobody when the server behind the gateway does not know the method, and a later box asks again', async () => {
    read.mockRejectedValueOnce(new ApiError(404, 'method not found', codeMethodNotFound))
    const hook = renderHook(() => useMentionable(run))
    await act(async () => {})
    expect(names(hook)).toEqual([])
    expect(read).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(names(renderHook(() => useMentionable(run)))).toEqual(['Bob', 'Vera']))
  })

  it('drops the people, and an answer still on its way, when another member signs in', async () => {
    const late = Promise.withResolvers<{ member_ids: string[] }>()
    read.mockReturnValueOnce(late.promise)
    const hook = renderHook(({ wanted }) => useMentionable(run, wanted), { initialProps: { wanted: true } })
    hook.rerender({ wanted: false })
    act(() => useStore.setState({ identityKey: 'bob@one' }))
    await act(async () => late.resolve({ member_ids: [vera.id] }))
    expect(names(hook)).toEqual([])
  })
})
