import { act, renderHook, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { statusCounts } from '@/components/shell/status-counts'
import { api } from '@/lib/api'
import type { AttentionItem } from '@/lib/types'
import { askingByWorkspace, byAttention, markMentionsSeen, openMention, refreshAttention, setIgnored, useAskingCount, useAttention, useAttentionFeed, useMentions } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { useSidebarGroups } from '@/store/hooks'
import type { RunTree, SidebarGroup } from '@/store/selectors'
import { applyEvent } from '@/store/sync'
import { attentionMention, serverInfo } from '@/test/fixtures'

const tree = (id: string) => ({ run: { id }, children: [] }) as unknown as RunTree
const item = (run_id: string, kind: AttentionItem['kind']): AttentionItem =>
  ({ kind, run_id, workspace_id: 'ws', title: run_id, harness: 'claude', reason: '' })

it('merges a second tab’s change without bringing back a restored notification', () => {
  const identityKey = 'test-server\0member'
  const key = `cloudfield.needs-you.ignored.${identityKey}`
  const first = item('a', 'blocked')
  const second = item('b', 'blocked')
  const before = useStore.getState().identityKey
  useStore.setState({ identityKey })
  try {
    useAttention.setState({ items: [first, second] })
    setIgnored(first, true)
    const saved = localStorage.getItem(key)
    localStorage.removeItem(key)
    setIgnored(second, true)
    expect(useAttention.getState().items).toEqual([first])
    localStorage.setItem(key, saved!)
    window.dispatchEvent(new StorageEvent('storage', { key, newValue: saved }))
    expect(useAttention.getState().items).toEqual([second])
    expect(useAttention.getState().ignored).toEqual([first])
  } finally {
    localStorage.removeItem(key)
    useStore.setState({ identityKey: before })
  }
})

describe('byAttention', () => {
  it('counts and orders Needs you by the attention list, and leaves finished sessions in Review', () => {
    const groups: SidebarGroup[] = [
      { key: 'needs-you', label: 'Needs you', runs: [tree('failed'), tree('asks')], count: 2 },
      { key: 'review', label: 'Review', runs: [tree('done')], count: 1 },
      { key: 'working', label: 'Working', runs: [tree('busy')], count: 1 },
    ]
    const regrouped = byAttention(groups, [item('failed', 'failed'), item('asks', 'permission')], 0)
    expect(regrouped.map((group) => [group.key, group.count, group.runs.map((row) => row.run.id)])).toEqual([
      ['needs-you', 2, ['asks', 'failed']],
      ['review', 1, ['done']],
      ['working', 1, ['busy']],
    ])
  })

  it('keeps Needs you for a waiting device when no session asks', () => {
    const groups: SidebarGroup[] = [{ key: 'needs-you', label: 'Needs you', runs: [], count: 1 }]
    expect(byAttention(groups, [], 1)).toEqual([{ key: 'needs-you', label: 'Needs you', runs: [], count: 1 }])
  })

  it('lists last, without counting, a session only this dashboard thinks needs the viewer', () => {
    const groups: SidebarGroup[] = [{ key: 'needs-you', label: 'Needs you', runs: [tree('local'), tree('asks')], count: 2 }]
    const [needs] = byAttention(groups, [item('asks', 'question')], 0)
    expect([needs!.count, needs!.runs.map((row) => row.run.id)]).toEqual([1, ['asks', 'local']])
  })

  it('pulls a session the server lists as asking out of Working', () => {
    const groups: SidebarGroup[] = [{ key: 'working', label: 'Working', runs: [tree('queued'), tree('busy')], count: 2 }]
    expect(byAttention(groups, [item('queued', 'queued-message')], 0).map((group) => [group.key, group.count, group.runs.map((row) => row.run.id)])).toEqual([
      ['needs-you', 1, ['queued']],
      ['working', 1, ['busy']],
    ])
  })

  it('counts sessions, not Assistant cards', () => {
    const groups: SidebarGroup[] = [{ key: 'needs-you', label: 'Needs you', runs: [tree('a'), tree('b')], count: 2 }]
    const card: AttentionItem = { ...item('', 'assistant_card'), workspace_id: '' }
    const items = [item('a', 'question'), item('b', 'permission'), card]
    expect(byAttention(groups, items, 0).map((group) => [group.key, group.count, group.runs.length])).toEqual([['needs-you', 2, 2]])
    expect(byAttention([], [card], 0)).toEqual([])
    expect(askingByWorkspace(items)).toEqual({ ws: 2 })
  })

  it('leaves the groups alone until the list loads', () => {
    const groups: SidebarGroup[] = [{ key: 'needs-you', label: 'Needs you', runs: [tree('a')], count: 1 }]
    expect(byAttention(groups, null, 0)).toBe(groups)
  })
})

describe('mentions', () => {
  const first = attentionMention({ message_id: 'm1' })
  const second = attentionMention({ message_id: 'm2' })
  const list = vi.spyOn(api, 'attentionList')
  const seen = vi.spyOn(api, 'runRoomMentionSeen')
  const shown = () => renderHook(() => useMentions()).result.current.map((mention) => mention.message_id)

  beforeEach(async () => {
    useStore.setState({ identityKey: 'before' })
    useStore.setState({ identityKey: 'member', info: serverInfo, runs: {}, mergeProposals: [], activeWorkspace: '', ownerFilter: '', capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    list.mockReset().mockResolvedValue({ items: [], mentions: [first, second] })
    seen.mockReset().mockResolvedValue({})
    await refreshAttention()
  })

  it('counts a mention alike on the page, the sidebar, the pill and the phone, and in no workspace of the switcher', () => {
    const { result } = renderHook(() => ({ page: useAskingCount(), groups: useSidebarGroups(), mentions: useMentions() }))
    const { page, groups, mentions } = result.current
    expect(page).toBe(2)
    expect(groups).toEqual([{ key: 'needs-you', label: 'Needs you', runs: [], count: 2 }])
    expect(statusCounts(groups, 0)).toEqual({ needs: 2, failed: 0, working: 0 })
    expect(byAttention(groups, [], mentions.length)).toEqual(groups)
    expect(askingByWorkspace(useAttention.getState().items)).toEqual({})
  })

  it('keeps mentions unread and counted when ignoring a blocker in the same session', async () => {
    const blocker = item(first.run_id, 'blocked')
    list.mockResolvedValue({ items: [blocker], mentions: [first] })
    await refreshAttention()
    const { result } = renderHook(() => useAskingCount())
    expect(result.current).toBe(2)
    try {
      act(() => setIgnored(blocker, true))
      await act(async () => { await refreshAttention() })
      expect(result.current).toBe(1)
      expect(shown()).toEqual(['m1'])
      expect(seen).not.toHaveBeenCalled()
    } finally {
      act(() => setIgnored(blocker, false))
    }
  })

  it('shows none on a server that sends none', async () => {
    list.mockResolvedValue({ items: [] })
    await refreshAttention()
    expect(shown()).toEqual([])
    expect(renderHook(() => useAskingCount()).result.current).toBe(0)
  })

  it('leaves at once when marked, and a read that started before the mark brings it back neither during nor after it', async () => {
    const stale = Promise.withResolvers<Awaited<ReturnType<typeof api.attentionList>>>()
    const answer = Promise.withResolvers<unknown>()
    list.mockReturnValueOnce(stale.promise)
    seen.mockReturnValueOnce(answer.promise)
    const reading = refreshAttention()
    const marking = markMentionsSeen(['m1'])
    expect(seen).toHaveBeenCalledWith({ message_ids: ['m1'] })
    expect(shown()).toEqual(['m2'])
    expect(useStore.getState().mentionCount).toBe(1)
    answer.resolve({})
    await marking
    stale.resolve({ items: [], mentions: [first, second] })
    await reading
    expect(shown()).toEqual(['m2'])
    await markMentionsSeen(['m1'])
    expect(seen).toHaveBeenCalledTimes(1)
  })

  it('comes back with the error when the server refuses, and leaves again on another try', async () => {
    seen.mockRejectedValueOnce(new Error('server unreachable'))
    await markMentionsSeen(['m1'])
    expect(shown()).toEqual(['m1', 'm2'])
    expect(useStore.getState().mentionCount).toBe(2)
    expect(useAttention.getState().mentionErrors).toEqual({ m1: 'server unreachable' })
    await markMentionsSeen(['m1'])
    expect(shown()).toEqual(['m2'])
    expect(useAttention.getState().mentionErrors).toEqual({})
  })

  it('asks for at most 100 messages at a time', async () => {
    await markMentionsSeen(Array.from({ length: 130 }, (_, i) => `m${i}`))
    expect(seen.mock.calls.map(([{ message_ids }]) => message_ids.length)).toEqual([100, 30])
  })

  it('refreshes the desktop feed on the event that says mentions changed', async () => {
    list.mockClear()
    const { unmount } = renderHook(() => useAttentionFeed())
    onTestFinished(unmount)
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1))
    list.mockClear()
    await act(async () => void (await applyEvent(useStore, { id: 'e1', seq: 0, time: '', workspace_id: '', run_id: '', actor_id: '', type: 'room.mention', payload: { member_id: serverInfo.member.id } })))
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1))
  })

  it('leaves an ordinary desktop window when the viewer loses access to its session', async () => {
    list.mockClear()
    const { unmount } = renderHook(() => useAttentionFeed())
    onTestFinished(unmount)
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1))
    list.mockClear().mockResolvedValue({ items: [], mentions: [second] })
    await act(async () => useStore.getState().noteAccessChange())
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1))
    expect(shown()).toEqual(['m2'])
  })

  it('opens a note in the view the session has, and a chat message in Chat clear of the panels', () => {
    openMention({ run_id: 'run_1', message_id: 'm1', kind: 'comment' })
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1', message: 'm1', kind: 'comment' } })
    openMention({ run_id: 'run_1', message_id: 'm2', kind: 'steer_request' })
    expect(useStore.getState().route.params).toMatchObject({ view: 'session', focus: 'view', message: 'm2', kind: 'steer_request' })
  })
})
