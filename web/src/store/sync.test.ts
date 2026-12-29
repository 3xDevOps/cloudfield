import { act, render, screen } from '@testing-library/react'
import { createElement } from 'react'
import { Toaster, toast } from 'sonner'
import { ApiError } from '@/lib/api'
import { closedWork } from '@/lib/status'
import { bindRouteToUrl, historyDepth } from '@/lib/url-state'
import type { Event, GatewayCapabilities, LinkStatus, Run, RunListResult } from '@/lib/types'
import { board } from '@/routes/board/selectors'
import { createRootStore } from '@/store'
import { loadDevices } from '@/store/devices'
import { homeKey } from '@/store/files'
import { capability } from '@/lib/capability'
import { memberName } from '@/lib/member-name'
import { addMergeProposal, dropMergeProposal, loadMergeProposals } from '@/store/members'
import { stateContextOf } from '@/store/selectors'
import { saveSnapshot } from '@/lib/snapshot-cache'
import { applyEvent, connect, hydrate } from '@/store/sync'
import { splitTile } from '@/store/tiles'
import { item, state } from '@/test/acp-stream'
import {
  alice,
  bob,
  evidencePacket,
  fakeApi,
  otherWorkspace,
  signedInDevice,
  roomMessage,
  run,
  runHistory,
  runRecords,
  serverInfo as serverInfoFixture,
  vera,
  workspace,
} from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'
import { fire } from '@/test/wake'

function statusEvent(over: Partial<Event> = {}): Event {
  return {
    id: 'evt_1',
    seq: 5,
    time: '2026-08-14T11:00:00Z',
    workspace_id: workspace.id,
    run_id: 'run_1',
    actor_id: '',
    type: 'run.status',
    payload: { from: 'running', to: 'needs-attention', reason: 'plan review' },
    ...over,
  }
}

function titleEvent(over: Partial<Event> = {}): Event {
  return {
    id: 'evt_title',
    seq: 6,
    time: '2026-08-14T11:01:00Z',
    workspace_id: workspace.id,
    run_id: 'run_1',
    actor_id: '',
    type: 'run.title',
    payload: { title: 'Fixing the login bug' },
    ...over,
  }
}

function protectedEvent(over: Partial<Event> = {}): Event {
  return {
    id: 'evt_protected',
    seq: 7,
    time: '2026-08-14T11:02:00Z',
    workspace_id: workspace.id,
    run_id: 'run_1',
    actor_id: '',
    type: 'run.protected',
    payload: { protected: true },
    ...over,
  }
}

function archivedEvent(over: Partial<Event> = {}): Event {
  return {
    id: 'evt_archived',
    seq: 9,
    time: '2026-08-14T11:03:00Z',
    workspace_id: workspace.id,
    run_id: 'run_1',
    actor_id: '',
    type: 'run.archived',
    payload: { archived_at: '2026-08-14T11:03:00Z' },
    ...over,
  }
}

describe('hydrate', () => {
  it('publishes a dictation destination only after both reads complete', async () => {
    const store = createRootStore()
    const info = { ...serverInfoFixture, dictation_server_id: 'one' }
    const client = fakeApi({
      serverInfo: vi.fn(async () => info),
      capabilities: vi.fn(async () => ({ gateway: 'server', methods: ['*'], ws: [] })),
    })
    await hydrate(store, client)
    expect(store.getState().dictationReady).toMatchObject({ server: 'one', member: info.member.id })
    vi.mocked(client.capabilities).mockRejectedValueOnce(new TypeError('Unavailable'))
    const refresh = hydrate(store, client)
    expect(store.getState().dictationReady).toBeNull()
    await refresh
    expect(store.getState().capabilities?.gateway).toBe('server')
    expect(store.getState().dictationReady).toBeNull()
  })

  it('keeps disk and display updates during hydration', async () => {
    const store = createRootStore()
    const info = { ...serverInfoFixture, dictation_server_id: 'one' }
    const disk = { used_bytes: 1, total_bytes: 2, free_bytes: 1, worktree_bytes: 0, transcript_bytes: 0, database_bytes: 0 }
    const stop = store.subscribe((state) => {
      if (state.info === info) state.setInfo({ ...info, disk, member: { ...info.member, display_name: 'New' } })
    })
    try {
      await hydrate(store, fakeApi({
        serverInfo: vi.fn(async () => info),
        capabilities: vi.fn(async () => ({ gateway: 'server', methods: ['*'], ws: [] })),
      }))
      expect(store.getState().info).toMatchObject({ disk, member: { display_name: 'New' } })
      expect(store.getState().dictationReady?.server).toBe('one')
    } finally {
      stop()
    }
  })

  it('retries a live destination read once without reloading workspaces', async () => {
    const store = createRootStore()
    store.getState().setConnection('live')
    const info = { ...serverInfoFixture, dictation_server_id: 'one' }
    const caps = { gateway: 'server', methods: ['*'], ws: [] }
    store.getState().setCapabilities(caps)
    const client = fakeApi({
      serverInfo: vi.fn(async () => info),
      capabilities: vi.fn(async () => caps).mockRejectedValueOnce(new TypeError()),
    })
    vi.useFakeTimers()
    try {
      await hydrate(store, client)
      expect(store.getState().dictationReady).toBeNull()
      await vi.advanceTimersByTimeAsync(2000)
      expect(store.getState().dictationReady?.server).toBe('one')
      expect(client.serverInfo).toHaveBeenCalledTimes(2)
      expect(client.capabilities).toHaveBeenCalledTimes(2)
      expect(client.workspaceListFull).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('tracks destination changes across member refreshes', async () => {
    const store = createRootStore()
    const info = { ...serverInfoFixture, dictation_server_id: 'one' }
    const caps = { gateway: 'server', methods: ['*'], ws: [] }
    const client = fakeApi({
      serverInfo: vi.fn(async () => serverInfoFixture),
      capabilities: vi.fn(async () => caps),
    })
    await hydrate(store, client)
    const refresh = (seq: number) => applyEvent(store, statusEvent({
      seq, type: 'member.access', workspace_id: 'server', run_id: '',
    }), client)
    vi.mocked(client.serverInfo).mockResolvedValueOnce(info)
    await refresh(10)
    expect(store.getState().dictationReady?.server).toBe('one')
    await refresh(11)
    expect(store.getState().dictationReady).toBeNull()

    const pending = Promise.withResolvers<GatewayCapabilities>()
    vi.mocked(client.serverInfo).mockResolvedValueOnce(info)
    vi.mocked(client.capabilities).mockReturnValueOnce(pending.promise)
    const older = refresh(12)
    await vi.waitFor(() => expect(client.capabilities).toHaveBeenCalledTimes(4))
    vi.mocked(client.serverInfo).mockResolvedValueOnce({ ...info, dictation_server_id: 'two' })
    await hydrate(store, client)
    pending.resolve(caps)
    expect(await older).toBe(false)
    expect(store.getState().info?.dictation_server_id).toBe('two')
    expect(store.getState().dictationReady?.server).toBe('two')

    vi.mocked(client.serverInfo).mockResolvedValueOnce(info)
    vi.mocked(client.capabilities).mockRejectedValueOnce(new TypeError())
    await refresh(13)
    expect(store.getState().dictationReady).toBeNull()
  })

  it('fills the store from one round of fetches', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    const s = store.getState()
    expect(s.hydrated).toBe(true)
    expect(s.info?.server_version).toBe('1.2.3')
    expect(Object.keys(s.workspaces)).toHaveLength(2)
    expect(Object.keys(s.members)).toHaveLength(2)
    expect(s.runs.run_1.status).toBe('running')
  })
  it('starts the optional reads together, so one slow read does not hold the others', async () => {
    const store = createRootStore()
    const client = fakeApi({ memberDeviceList: vi.fn(() => new Promise<never>(() => {})) })
    void hydrate(store, client)

    await vi.waitFor(() => expect(client.memberDeviceList).toHaveBeenCalled())
    expect(client.watchList).toHaveBeenCalled()
    expect(client.memberMergePending).toHaveBeenCalled()
    expect(client.serverEdge).toHaveBeenCalled()
  })
  it('does not wait for linear.status, and drops the previous member\'s status on an identity change', async () => {
    const store = createRootStore()
    store.setState({ identityKey: 'someone-else', linear: { connected: true, name: 'Ada' } })
    const client = fakeApi({
      capabilities: vi.fn(async () => ({ gateway: 'test', methods: ['*'], ws: [] })),
      linearStatus: vi.fn(() => new Promise<never>(() => {})),
    })
    await hydrate(store, client)

    expect(client.linearStatus).toHaveBeenCalled()
    expect(store.getState().hydrated).toBe(true)
    expect(store.getState().linear).toBeNull()
  })
  it('clears a painted snapshot when the server now refuses this member', async () => {
    const store = createRootStore()
    store.setState({ hydrated: true, staleSince: Date.now() })
    window.localStorage.setItem(`cloudfield.snapshot.v1:${window.location.origin}`, '{}')
    await hydrate(store, fakeApi({ serverInfo: vi.fn(async () => { throw new ApiError(403, 'server.info: not a member') }) }))

    expect(store.getState().hydrated).toBe(false)
    expect(store.getState().staleSince).toBeNull()
    expect(window.localStorage.getItem(`cloudfield.snapshot.v1:${window.location.origin}`)).toBeNull()
  })
  it('clears the saved snapshot on a refusal after a live load and saves nothing until the next one', async () => {
    const key = `cloudfield.snapshot.v1:${window.location.origin}`
    const store = createRootStore()
    await hydrate(store, fakeApi())
    expect(window.localStorage.getItem(key)).not.toBeNull()

    await hydrate(store, fakeApi({ runList: vi.fn(async () => { throw new ApiError(403, 'run.list: not a member') }) }))
    expect(window.localStorage.getItem(key)).toBeNull()
    saveSnapshot(store)
    expect(window.localStorage.getItem(key)).toBeNull()

    await hydrate(store, fakeApi())
    expect(window.localStorage.getItem(key)).not.toBeNull()
  })
  it('hydrates server-computed unanswered question counts with the run snapshot', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        runList: vi.fn(async () => ({ runs: [
          run({ id: 'run_1', status: 'running', unanswered_questions: 2 }),
        ] })),
      }),
    )

    expect(store.getState().runs.run_1.unanswered_questions).toBe(2)
  })
  it("drops the previous member's note drafts, keys, failed notes, invitations and lane history when the member changes", async () => {
    let member = alice
    const client = fakeApi({ serverInfo: vi.fn(async () => ({ ...serverInfoFixture, member })) })
    const store = createRootStore()
    await hydrate(store, client)
    store.getState().setNoteDraft('run_1', 'half typed')
    store.getState().noteSending('run_1', 'sent', [], 'key-1')
    store.getState().noteFailed('run_1', { text: 'sent', key: 'key-1', error: 'Failed to fetch', unanswered: true })
    store.setState({ invitations: [], revokingInvitations: ['inv_octocat'] })
    store.getState().setLaneHistory('wsp_1', { loading: true })

    member = bob
    await hydrate(store, client)

    expect(store.getState().noteDrafts).toEqual({})
    expect(store.getState().noteKeys).toEqual({})
    expect(store.getState().failedNotes).toEqual({})
    expect(store.getState().invitations).toBeNull()
    expect(store.getState().revokingInvitations).toEqual([])
    expect(store.getState().laneHistory).toEqual({})
  })
  it("drops an invitation the previous member's write added while the new member's hydrate was pending", async () => {
    let member = alice
    const selection = Promise.withResolvers<{ workspace_id: string }>()
    const read = vi.fn(() => selection.promise)
    const client = fakeApi({
      serverInfo: vi.fn(async () => ({ ...serverInfoFixture, member })),
      capabilities: vi.fn(async () => ({ gateway: 'local', methods: ['*'], ws: ['events'], local: ['workspace.selection'] })),
      localWorkspaceSelection: read,
    })
    const store = createRootStore()
    selection.resolve({ workspace_id: '' })
    await hydrate(store, client)
    store.setState({ invitations: [], hydrated: false })

    const sentAs = store.getState().identityKey
    member = bob
    const pending = Promise.withResolvers<{ workspace_id: string }>()
    read.mockReturnValueOnce(pending.promise)
    const loading = hydrate(store, client)
    await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(2))
    if (store.getState().identityKey === sentAs) {
      store.getState().addInvitation({ id: 'inv_1', provider: 'github', login: 'carol', role: 'collaborator', created_by: alice.id, created_at: '', expires_at: '' })
    }
    pending.resolve({ workspace_id: '' })
    await loading

    expect(store.getState().invitations).toBeNull()
  })
  it('prunes write intents and control sessions absent from the run snapshot', async () => {
    const store = createRootStore()
    const surviving = {
      write: true,
      identityKey: 'member:alice',
      terminalCacheEpoch: 1,
      authorityKey: 'authority:run_1',
      runCreatedAt: '2026-08-14T10:00:00Z',
    }
    store.getState().setTerminalWriteIntent('run_1', surviving)
    store.getState().setTerminalWriteIntent('run_deleted', {
      ...surviving,
      authorityKey: 'authority:run_deleted',
    })
    const { write: _write, ...fence } = surviving
    store.getState().setTerminalControlSession('run_1', { ...fence, controlSessionID: 'tab-1' })
    store.getState().setTerminalControlSession('run_deleted', { ...fence, controlSessionID: 'tab-2' })

    await hydrate(
      store,
      fakeApi({ runList: vi.fn(async () => ({ runs: [run({ id: 'run_1' })] })) }),
    )

    expect(store.getState().terminalWriteIntents).toEqual({ run_1: surviving })
    expect(store.getState().terminalWriteIntents.run_1).toBe(surviving)
    expect(Object.keys(store.getState().terminalControlSessions)).toEqual(['run_1'])
  })

  it('drops a lane history that a view started for the member before, while the link status was awaited', async () => {
    const store = createRootStore()
    store.setState({ identityKey: 'someone-else' })
    const client = fakeApi()
    const link = Promise.withResolvers<LinkStatus>()
    client.capabilities = vi.fn(async () => ({ gateway: 'local', methods: ['*'], ws: ['events'], local: ['link.status'] }))
    client.localLinkStatus = vi.fn(() => link.promise)
    const pending = hydrate(store, client)
    await vi.waitFor(() => expect(client.localLinkStatus).toHaveBeenCalled())
    // The identity change has cleared lane history; a mounted Lanes view starts its read again before the new identity is published.
    store.getState().setLaneHistory(workspace.id, { loading: true })
    link.resolve({ server_configured: true, linked: true, addr: 'a', user: 'u', repo: 'r' })
    expect(await pending).toBe(true)
    expect(store.getState().identityKey).not.toBe('someone-else')
    expect(store.getState().laneHistory).toEqual({})
  })

  it('does not publish link status or clear current errors after disposal during a local poll', async () => {
    const store = createRootStore()
    const staleClient = fakeApi()
    const link = Promise.withResolvers<LinkStatus>()
    staleClient.capabilities = vi.fn(async () => ({
      gateway: 'local',
      methods: ['*'],
      ws: ['events'],
      local: ['link.status'],
    }))
    staleClient.localLinkStatus = vi.fn(() => link.promise)
    const lifecycle = new AbortController()
    const pending = hydrate(store, staleClient, lifecycle.signal)
    await vi.waitFor(() => expect(staleClient.localLinkStatus).toHaveBeenCalled())
    lifecycle.abort()
    await hydrate(store, fakeApi())
    store.getState().setHydrated(true, 'current connection failure')
    store.getState().setUnreachable('server')
    const current = store.getState()

    link.resolve({ server_configured: true, linked: true, addr: 'old', user: 'old', repo: 'old' })
    expect(await pending).toBe(false)

    expect(store.getState().linkStatus).toEqual(current.linkStatus)
    expect(store.getState().onboarded).toBe(current.onboarded)
    expect(store.getState().hydrationError).toBe('current connection failure')
    expect(store.getState().unreachable).toBe('server')
  })



  // Both shells turn `cloudfield://run/<id>` into `<dashboard>?run=<id>`, so the
  // query is the whole deep-link contract on the dashboard's side.
  describe('a ?run= deep link', () => {
    afterEach(() => {
      window.history.replaceState({}, '', '/')
    })

    it('opens that run', async () => {
      window.history.replaceState({}, '', '/?run=run_1')
      const store = createRootStore()
      await hydrate(store, fakeApi())

      expect(store.getState().route).toEqual({
        name: 'run',
        params: { runId: 'run_1' },
      })
    })

    it('names the main view beside a panel the link opens, in its own entry, so Back to it returns there', async () => {
      window.history.replaceState({}, '', '/?run=run_1&view=changes')
      const store = createRootStore()
      onTestFinished(bindRouteToUrl(store))
      await hydrate(store, fakeApi())

      expect(store.getState().route).toEqual({ name: 'run', params: { runId: 'run_1', view: 'changes', main: 'session' } })
      expect(window.location.search).toBe('?run=run_1&view=changes&main=session')
      expect(historyDepth()).toBe(0)
    })

    it('names the repo its tab\'s Changes shows when the link names none, so a reload shows that repo again', async () => {
      window.history.replaceState({}, '', '/?run=run_1&view=changes&main=session')
      const store = createRootStore()
      const identity = `${window.location.origin}\u0000${serverInfoFixture.tailnet_hostname ?? ''}\u0000${serverInfoFixture.member.id}`
      const saved = createRootStore()
      saved.getState().navigate('run', { runId: 'run_1', view: 'changes', repo: 'wsp_docs' })
      saved.setState((state) => ({ tiles: splitTile(state.tiles, state.tiles.focused, 'right') }))
      saved.getState().navigate('run', { runId: 'run_2' })
      store.setState({ savedTiles: { [identity]: saved.getState().tiles } })
      onTestFinished(bindRouteToUrl(store))
      await hydrate(store, fakeApi())

      expect(store.getState().route.params).toMatchObject({ runId: 'run_1', view: 'changes', repo: 'wsp_docs' })
      expect(window.location.search).toBe('?run=run_1&view=changes&main=session&repo=wsp_docs')
      expect(historyDepth()).toBe(0)
    })

    it('stays on the board for a completed member requesting a run they cannot see', async () => {
      window.history.replaceState({}, '', '/?run=run_someone_elses')
      const store = createRootStore()
      store.getState().setOnboarded(true)
      await hydrate(store, fakeApi())

      expect(store.getState().route).toEqual({ name: 'board', params: {} })
    })

    it('stays on the link to a launch waiting for room, which is no session yet', async () => {
      window.history.replaceState({}, '', '/?run=run_waiting')
      const store = createRootStore()
      store.getState().setOnboarded(true)
      const api = fakeApi({
        serverInfo: vi.fn(async () => ({ ...serverInfoFixture, features: ['launch-wait'] })),
        // Another member's launch, as a super admin's link opens it: only the read by ID has it.
        launchWaitingList: vi.fn(async (id?: string) => (id ? [{
          id: 'run_waiting', workspace_id: 'ws_1', harness: 'claude', state: 'waiting' as const, refusal: 'no room',
          attempts: 1, passed: 0, created_at: '2026-08-14T10:00:00Z', expires_at: '2026-08-15T10:00:00Z',
        }] : [])),
      })
      await hydrate(store, api)

      expect(api.launchWaitingList).toHaveBeenCalledWith('run_waiting', undefined)
      expect(store.getState().waitingLaunches.run_waiting?.state).toBe('waiting')
      expect(store.getState().route).toEqual({ name: 'run', params: { runId: 'run_waiting' } })
    })

    it('does not reopen the run when a reconnect re-hydrates', async () => {
      window.history.replaceState({}, '', '/?run=run_1')
      const store = createRootStore()
      await hydrate(store, fakeApi())
      store.getState().navigate('board')

      await hydrate(store, fakeApi())

      expect(store.getState().route).toEqual({ name: 'board', params: {} })
    })

    it.each(['run_1', 'run_someone_elses'])('resolves hosted onboarding before opening %s', async (requested) => {
      window.history.replaceState({}, '', `/?run=${requested}`)
      const store = createRootStore()
      await hydrate(store, fakeApi({
        workspaceListFull: vi.fn(async () => [workspace, otherWorkspace]),
        capabilities: vi.fn(async () => ({
          gateway: 'server',
          methods: ['member.git', 'agent.list'],
          ws: ['events', 'attach'],
        })),
      }))

      expect(store.getState().route).toEqual(requested === 'run_1'
        ? { name: 'run', params: { runId: requested } }
        : { name: 'onboarding', params: {} })
    })

    it.each(['run_1', 'run_someone_elses'])('resolves %s without requiring a local clone', async (requested) => {
      window.history.replaceState({}, '', `/?run=${requested}`)
      const store = createRootStore()
      const client = fakeApi({
        capabilities: vi.fn(async () => ({
          gateway: 'local',
          methods: ['*'],
          ws: ['events', 'attach'],
          local: ['link.status'],
        })),
        localLinkStatus: vi.fn(async () => ({
          server_configured: false,
          linked: false,
          addr: 'host:2222',
          user: 'alice',
          repo: '',
        })),
      })
      await hydrate(store, client)

      expect(store.getState().route).toEqual(requested === 'run_1'
        ? { name: 'run', params: { runId: requested } }
        : { name: 'onboarding', params: {} })
      if (requested === 'run_1') {
        store.getState().navigate('board')
        await hydrate(store, client)
        expect(store.getState().route.name).toBe('board')
      }
    })
  })

  it('points the app at a workspace, keeping one the member already chose', async () => {
    // Nothing chosen: the lowest id wins, so two tabs hydrating off the same
    // list land on the same scope.
    const fresh = createRootStore()
    await hydrate(fresh, fakeApi())
    expect(fresh.getState().activeWorkspace).toBe(workspace.id)

    // A choice that still exists is never overridden by a re-hydration.
    const chosen = createRootStore()
    chosen.getState().setActiveWorkspace(otherWorkspace.id)
    await hydrate(chosen, fakeApi())
    expect(chosen.getState().activeWorkspace).toBe(otherWorkspace.id)
  })

  it('restores the local gateway selection on a fresh browser origin', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({
      capabilities: vi.fn(async () => ({
        gateway: 'local',
        methods: ['*'],
        ws: ['events'],
        local: ['workspace.selection'],
      })),
      localWorkspaceSelection: vi.fn(async () => ({ workspace_id: otherWorkspace.id })),
    }))
    expect(store.getState().activeWorkspace).toBe(otherWorkspace.id)
  })

  it('keeps a workspace selected while startup preferences are loading', async () => {
    const store = createRootStore()
    const saved = Promise.withResolvers<{ workspace_id: string }>()
    const read = vi.fn(() => saved.promise)
    const loading = hydrate(store, fakeApi({
      capabilities: vi.fn(async () => ({
        gateway: 'local', methods: ['*'], ws: ['events'], local: ['workspace.selection'],
      })),
      localWorkspaceSelection: read,
    }))
    await vi.waitFor(() => expect(read).toHaveBeenCalled())
    store.getState().setActiveWorkspace(otherWorkspace.id)
    saved.resolve({ workspace_id: workspace.id })
    await loading
    expect(store.getState().activeWorkspace).toBe(otherWorkspace.id)
  })

  it.each([
    { selected: '', expected: workspace.id, failure: new Error('decode workspace selection: invalid character') },
    { selected: otherWorkspace.id, expected: otherWorkspace.id, failure: new ApiError(500, 'read workspace selection: permission denied') },
  ])('hydrates with scope "$expected" and shows the raw preference failure', async ({ selected, expected, failure }) => {
    const store = createRootStore()
    store.getState().setActiveWorkspace(selected)
    render(createElement(Toaster))
    try {
      let hydrated = false
      await act(async () => {
        hydrated = await hydrate(store, fakeApi({
          capabilities: vi.fn(async () => ({
            gateway: 'local', methods: ['*'], ws: ['events'], local: ['workspace.selection'],
          })),
          localWorkspaceSelection: vi.fn(async () => { throw failure }),
        }))
      })

      expect(hydrated).toBe(true)
      expect(store.getState().hydrated).toBe(true)
      expect(store.getState().hydrationError).toBeNull()
      expect(store.getState().unreachable).toBeNull()
      expect(store.getState().activeWorkspace).toBe(expected)
      expect(store.getState().workspaces).toEqual({
        [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace,
      })
      expect(store.getState().runs.run_1.status).toBe('running')
      expect(store.getState().info?.member).toEqual(alice)
      expect((await screen.findByText(failure.message)).textContent).toBe(failure.message)
    } finally {
      act(() => { toast.dismiss() })
    }
  })

  it('does not restore a deleted workspace from hydration already in flight', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().navigate('workspace', { workspaceId: workspace.id })
    const snapshot = Promise.withResolvers<typeof workspace[]>()
    const loading = hydrate(store, fakeApi({
      workspaceListFull: vi.fn(() => snapshot.promise),
    }))
    await applyEvent(store, statusEvent({
      type: 'workspace.deleted', run_id: '', payload: {},
    }), fakeApi({ workspaceListFull: vi.fn(async () => [otherWorkspace]) }))
    snapshot.resolve([workspace, otherWorkspace])

    expect(await loading).toBe(true)
    expect(store.getState().workspaces).toEqual({ [otherWorkspace.id]: otherWorkspace })
    expect(store.getState().activeWorkspace).toBe(otherWorkspace.id)
    expect(store.getState().route).toEqual({
      name: 'workspace', params: { workspaceId: otherWorkspace.id },
    })
    expect(store.getState().runs.run_1).toBeUndefined()
  })

  it('restores a browser selection across store recreation and list reordering', async () => {
    const previous = createRootStore()
    await hydrate(previous, fakeApi())
    previous.getState().setActiveWorkspace(otherWorkspace.id)
    const reopened = createRootStore()
    await hydrate(reopened, fakeApi({
      workspaceListFull: vi.fn(async () => [otherWorkspace, workspace]),
    }))
    expect(reopened.getState().activeWorkspace).toBe(otherWorkspace.id)
  })

  it('clears a deleted final workspace and leaves its detail route', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().navigate('workspace', { workspaceId: otherWorkspace.id })
    await hydrate(store, fakeApi({
      workspaceListFull: vi.fn(async () => []),
      runList: vi.fn(async () => ({ runs: [] })),
    }))
    expect(store.getState().activeWorkspace).toBe('')
    expect(store.getState().route).toEqual({ name: 'workspaces', params: {} })
    expect(createRootStore().getState().activeWorkspace).toBe('')
  })

  it('re-points a scope whose workspace is gone, so no surface is left blank', async () => {
    const store = createRootStore()
    store.getState().setActiveWorkspace('wsp_deleted')

    await hydrate(
      store,
      fakeApi({ workspaceListFull: vi.fn(async () => [otherWorkspace]) }),
    )

    expect(store.getState().activeWorkspace).toBe(otherWorkspace.id)
  })

  it('records the failure instead of throwing', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        serverInfo: vi.fn(async () => {
          throw new Error('502 Bad Gateway')
        }),
      }),
    )

    expect(store.getState().hydrated).toBe(false)
    expect(store.getState().hydrationError).toContain('502')
  })

  it('fetches the link status on a local gateway so the chip starts truthful', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        capabilities: vi.fn(async () => ({
          gateway: 'local',
          methods: ['*'],
          ws: ['events', 'attach'],
          local: ['link.status'],
        })),
      }),
    )

    expect(store.getState().linkStatus?.linked).toBe(true)
  })

  it('leaves the link status alone on a remote gateway', async () => {
    const store = createRootStore()
    const client = fakeApi()
    await hydrate(store, client)

    expect(client.localLinkStatus).not.toHaveBeenCalled()
    expect(store.getState().linkStatus).toBeNull()
  })

  it('seeds pausedRuns from the run list, so paused survives a reload', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        runList: vi.fn(async () => ({ runs: [
          run({ id: 'run_1', paused: true }),
          run({ id: 'run_2', paused: false }),
          run({ id: 'run_3' }), // a legacy gateway sends no paused field
        ] })),
      }),
    )

    // No timeline event has arrived; the snapshot alone carries the state.
    const s = store.getState()
    expect(s.pausedRuns).toEqual({ run_1: true, run_2: false })
    expect(s.pausedRuns.run_3).toBeUndefined()

    const { columns } = board({ workspace: s.activeWorkspace, owner: '', ctx: stateContextOf(s, Date.now()) })
    const working = columns.find((c) => c.key === 'working')
    expect(working?.cards.find((c) => c.run.id === 'run_1')?.state).toBe('paused')
    expect(working?.cards.find((c) => c.run.id === 'run_2')?.state).toBe('working')
  })

  it('replaces the paused map wholesale on re-hydration', async () => {
    const store = createRootStore()
    store.getState().setPaused('run_gone', true)
    await hydrate(
      store,
      fakeApi({ runList: vi.fn(async () => ({ runs: [run({ id: 'run_1', paused: true })] })) }),
    )

    expect(store.getState().pausedRuns).toEqual({ run_1: true })
  })

  it('keeps the wire reason across a refetch that changed the status', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    expect(store.getState().runs.run_1.reason).toBeUndefined()

    await hydrate(
      store,
      fakeApi({
        runList: vi.fn(async () => ({ runs: [
          run({ status: 'needs-attention', reason: 'plan review' }),
        ] })),
      }),
    )

    expect(store.getState().runs.run_1.status).toBe('needs-attention')
    expect(store.getState().runs.run_1.reason).toBe('plan review')
  })

  it('stores the gateway capabilities', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    const caps = store.getState().capabilities
    expect(caps?.gateway).toBe('remote')
    const c = capability(caps)
    expect(c.hasMethod('run.pause')).toBe(true) // "*" covers everything
    expect(c.hasWS('events')).toBe(true)
    expect(c.hasLocal('worktree.open')).toBe(false)
  })
  it('routes capable gateways to onboarding unless completed or already linked locally', async () => {
    const cases = [
      { onboarded: false, local: true, linked: false, onboarding: true },
      { onboarded: false, local: true, linked: true, onboarding: false },
      { onboarded: true, local: true, linked: false, onboarding: false },
      { onboarded: false, local: false, linked: false, onboarding: true },
    ]

    for (const tc of cases) {
      const store = createRootStore()
      store.setState({ onboarded: tc.onboarded, route: { name: 'board', params: {} } })
      const client = fakeApi({
        capabilities: vi.fn(async () => ({
          gateway: tc.local ? 'local' : 'remote',
          methods: ['*'],
          ws: ['events', 'attach'],
          ...(tc.local ? { local: ['link.status'] } : {}),
        })),
        localLinkStatus: vi.fn(async () => ({
          server_configured: tc.linked,
          linked: tc.linked,
          addr: 'host:2222',
          user: 'alice',
          repo: tc.linked ? '/src/repo' : '',
        })),
      })

      await hydrate(store, client)

      expect(store.getState().route.name).toBe(tc.onboarding ? 'onboarding' : 'board')
      if (tc.linked) expect(store.getState().onboarded).toBe(true)
    }
  })

  it('goes straight to the board for a gateway linked through the edge without a clone', async () => {
    const store = createRootStore()
    store.setState({ onboarded: false, route: { name: 'board', params: {} } })
    await hydrate(store, fakeApi({
      capabilities: vi.fn(async () => ({
        gateway: 'local', methods: ['*'], ws: ['events', 'attach'], local: ['link.status'],
      })),
      localLinkStatus: vi.fn(async () => ({
        server_configured: true, linked: false, addr: 'host:2222', user: 'alice', repo: '',
      })),
    }))

    expect(store.getState().route).toEqual({ name: 'board', params: {} })
    expect(store.getState().onboarded).toBe(true)
  })

  it('keeps a workspace chosen in the wizard while a configured gateway hydrates', async () => {
    const store = createRootStore()
    store.setState({ onboarded: false, route: { name: 'onboarding', params: {} } })
    await hydrate(store, fakeApi({
      capabilities: vi.fn(async () => ({
        gateway: 'local', methods: ['*'], ws: ['events', 'attach'], local: ['link.status'],
      })),
      localLinkStatus: vi.fn(async () => {
        store.getState().setOnboardingWorkspace(workspace.id)
        return { server_configured: true, linked: false, addr: 'host:2222', user: 'alice', repo: '' }
      }),
    }))

    expect(store.getState().onboardingWorkspace).toBe(workspace.id)
  })

  it.each([
    { methods: ['*'] },
    { methods: ['member.git', 'agent.list'] },
  ])('onboards a fresh hosted member with shared workspaces and $methods capabilities', async ({ methods }) => {
    const store = createRootStore()
    expect(store.getState().onboardingWorkspace).toBe('')
    expect(store.getState().onboarded).toBe(false)
    await hydrate(store, fakeApi({
      workspaceListFull: vi.fn(async () => [workspace, otherWorkspace]),
      capabilities: vi.fn(async () => ({ gateway: 'server', methods, ws: ['events'] })),
    }))

    expect(Object.keys(store.getState().workspaces)).toHaveLength(2)
    expect(store.getState().route).toEqual({ name: 'onboarding', params: {} })
    expect(store.getState().onboardingWorkspace).toBe('')
    expect(store.getState().onboarded).toBe(false)
  })

  it('keeps completed hosted members on the board without a saved onboarding workspace', async () => {
    const store = createRootStore()
    store.getState().setOnboarded(true)
    await hydrate(store, fakeApi({
      capabilities: vi.fn(async () => ({
        gateway: 'server', methods: ['member.git', 'agent.list'], ws: ['events'],
      })),
    }))

    expect(store.getState().onboardingWorkspace).toBe('')
    expect(store.getState().onboarded).toBe(true)
    expect(store.getState().route).toEqual({ name: 'board', params: {} })
  })

  it.each([
    { methods: ['member.git'] },
    { methods: ['agent.list'] },
  ])('does not onboard a hosted member with only $methods capabilities', async ({ methods }) => {
    const store = createRootStore()
    await hydrate(store, fakeApi({
      capabilities: vi.fn(async () => ({ gateway: 'server', methods, ws: ['events'] })),
    }))

    expect(store.getState().route).toEqual({ name: 'board', params: {} })
  })

  it('preserves navigation away and back to the board during hosted hydration and reconnect', async () => {
    const store = createRootStore()
    const info = Promise.withResolvers<typeof serverInfoFixture>()
    const client = fakeApi({
      serverInfo: vi.fn(() => info.promise),
      capabilities: vi.fn(async () => ({
        gateway: 'server', methods: ['member.git', 'agent.list'], ws: ['events'],
      })),
    })
    const pending = hydrate(store, client)
    store.getState().navigate('agents')
    store.getState().navigate('board')
    info.resolve(serverInfoFixture)
    await pending

    expect(store.getState().route).toEqual({ name: 'board', params: {} })
    await hydrate(store, client)
    expect(store.getState().route).toEqual({ name: 'board', params: {} })
  })

  it('opens onboarding on a fresh hosted server and preserves a repository draft through reconnect', async () => {
    const hosted = createRootStore()
    await hydrate(hosted, fakeApi({ workspaceListFull: vi.fn(async () => []) }))
    expect(hosted.getState().route.name).toBe('onboarding')

    const local = createRootStore()
    local.setState({ onboardingWorkspace: workspace.id, onboardingStep: 'Repository', route: { name: 'onboarding', params: {} } })
    const client = fakeApi({ capabilities: vi.fn(async () => ({ gateway: 'local', methods: ['*'], ws: [], local: ['link.status'] })) })
    await hydrate(local, client)
    await hydrate(local, client)
    expect(local.getState().onboardingWorkspace).toBe(workspace.id)
    expect(local.getState().onboardingStep).toBe('Repository')
    expect(local.getState().route.name).toBe('onboarding')
  })

  it('resumes a saved hosted first-run draft after a workspace import and reload', async () => {
    const store = createRootStore()
    const draft = { harness: 'claude', task: 'Review the imported repository' }
    store.setState({
      hydrated: false, onboarded: false, route: { name: 'board', params: {} },
      onboardingWorkspace: workspace.id, onboardingStep: 'First session', onboardingFurthest: 'First session',
      onboardingSource: 'remote', onboardingFirstRun: draft,
    })
    await hydrate(store, fakeApi())
    expect(store.getState().route.name).toBe('onboarding')
    expect(store.getState().onboardingWorkspace).toBe(workspace.id)
    expect(store.getState().onboardingStep).toBe('First session')
    expect(store.getState().onboardingFirstRun).toEqual(draft)
  })

  it.each(['finished', 'deleted workspace', 'explicit navigation'] as const)(
    'does not resume hosted onboarding after %s',
    async (reason) => {
      const store = createRootStore()
      store.setState({
        hydrated: false, onboarded: reason === 'finished',
        route: { name: reason === 'explicit navigation' ? 'agents' : 'board', params: {} },
        onboardingWorkspace: reason === 'deleted workspace' ? 'deleted' : workspace.id,
        onboardingStep: 'Repository',
      })
      const route = store.getState().route
      await hydrate(store, fakeApi())
      expect(store.getState().route).toEqual(route)
    },
  )

  it.each(['before', 'during'])('preserves navigation %s initial hydration without a local clone', async (when) => {
    const store = createRootStore()
    let resolveInfo!: (value: typeof serverInfoFixture) => void
    const info = new Promise<typeof serverInfoFixture>((resolve) => { resolveInfo = resolve })
    const client = fakeApi({
      serverInfo: vi.fn(() => info),
      capabilities: vi.fn(async () => ({
        gateway: 'local',
        methods: ['*'],
        ws: ['events', 'attach'],
        local: ['link.status'],
      })),
      localLinkStatus: vi.fn(async () => ({
        server_configured: true,
        linked: false,
        addr: 'host:2222',
        user: 'alice',
        repo: '',
      })),
    })
    if (when === 'before') store.getState().navigate('workspaces')
    const pending = hydrate(store, client)
    if (when === 'during') store.getState().navigate('workspaces')
    resolveInfo(serverInfoFixture)
    await pending
    expect(store.getState().route).toEqual({ name: 'workspaces', params: {} })
    await hydrate(store, client)
    expect(store.getState().route).toEqual({ name: 'workspaces', params: {} })
    store.getState().navigate('board')
    await hydrate(store, client)
    expect(store.getState().route).toEqual({ name: 'board', params: {} })
  })

  it('treats a missing capabilities endpoint as the legacy remote monitor', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        capabilities: vi.fn(async () => {
          throw new Error('404 Not Found')
        }),
      }),
    )

    expect(store.getState().hydrated).toBe(true)
    expect(store.getState().capabilities).toBeNull()
    const c = capability(store.getState().capabilities)
    // The pre-capabilities allowlist: monitoring and steering verbs pass...
    expect(c.hasMethod('run.list')).toBe(true)
    expect(c.hasMethod('template.launch')).toBe(true)
    // ...but the admin methods a legacy gateway would 403 do not.
    expect(c.hasMethod('member.remove')).toBe(false)
    expect(c.hasMethod('workspace.add')).toBe(false)
    expect(c.hasMethod('template.save')).toBe(false)
    expect(c.hasMethod('agent.list')).toBe(false)
    expect(c.hasWS('attach')).toBe(true)
    expect(c.hasLocal('worktree.open')).toBe(false)
  })

  it('keeps the known capabilities when their fetch gets no answer', async () => {
    const store = createRootStore()
    const caps: GatewayCapabilities = { gateway: 'local', methods: ['*'], ws: ['events'] }
    store.getState().setCapabilities(caps)
    const ok = await hydrate(
      store,
      fakeApi({
        capabilities: vi.fn(async () => {
          // What Chromium's fetch throws for net::ERR_NETWORK_CHANGED.
          throw new TypeError('Failed to fetch')
        }),
      }),
    )

    expect(ok).toBe(true)
    expect(store.getState().hydrationError).toBeNull()
    expect(store.getState().capabilities).toBe(caps)
  })

  it('retries hydration when capabilities get no answer and none are known', async () => {
    const store = createRootStore()
    const ok = await hydrate(
      store,
      fakeApi({
        capabilities: vi.fn(async () => {
          throw new TypeError('Failed to fetch')
        }),
      }),
    )

    expect(ok).toBe(false)
    expect(store.getState().hydrated).toBe(false)
  })

  it('classifies a fetch that never got an answer as a dead gateway', async () => {
    const store = createRootStore()
    store.getState().setCapabilities({ gateway: 'local', methods: ['*'], ws: ['events'] })
    await hydrate(
      store,
      fakeApi({
        serverInfo: vi.fn(async () => {
          // What fetch throws when the origin itself is gone.
          throw new TypeError('Failed to fetch')
        }),
      }),
    )

    expect(store.getState().unreachable).toBe('gateway')
    expect(store.getState().hydrationError).toContain('Failed to fetch')
  })

  it('classifies a dead fetch on the server gateway as a dead tailnet', async () => {
    const store = createRootStore()
    // The phone reaches the server gateway over the tailnet: there is no
    // local process to restart, so the same TypeError is a dead link. Its
    // own kind, because the desktop's `network` copy names wifi and a VPN.
    store.getState().setCapabilities({ gateway: 'server', methods: ['*'], ws: ['events'] })
    await hydrate(
      store,
      fakeApi({
        serverInfo: vi.fn(async () => {
          throw new TypeError('Failed to fetch')
        }),
      }),
    )

    expect(store.getState().unreachable).toBe('tailnet')
  })

  it('classifies the gateway naming its SSH backend as a dead server', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        serverInfo: vi.fn(async () => {
          throw new ApiError(
            503,
            'server.info: server unreachable: dial tcp 10.0.0.5:22: connect: connection refused',
          )
        }),
      }),
    )

    expect(store.getState().unreachable).toBe('server')
  })

  it('classifies a dead local network as neither the gateway nor the server', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        serverInfo: vi.fn(async () => {
          // The gateway dialed and the machine's own network stack refused
          // to try: no route, or DNS is dead. The server is not implicated.
          throw new ApiError(
            503,
            'server.info: network unreachable: dial tcp: lookup cloudfield.example: no such host',
          )
        }),
      }),
    )

    expect(store.getState().unreachable).toBe('network')
  })

  it('clears unreachable when a re-hydration succeeds', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        serverInfo: vi.fn(async () => {
          throw new TypeError('Failed to fetch')
        }),
      }),
    )
    expect(store.getState().unreachable).toBe('gateway')

    await hydrate(store, fakeApi())

    expect(store.getState().unreachable).toBeNull()
    expect(store.getState().hydrated).toBe(true)
  })

  it('leaves unreachable null on a failure that is neither hop', async () => {
    const store = createRootStore()
    await hydrate(
      store,
      fakeApi({
        serverInfo: vi.fn(async () => {
          throw new ApiError(500, 'server.info: internal error')
        }),
      }),
    )

    expect(store.getState().unreachable).toBeNull()
  })
})


describe('applyEvent', () => {
  it('moves a run to its new state and remembers the reason', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    await applyEvent(store, statusEvent(), fakeApi())

    const record = store.getState().runs.run_1
    expect(record.status).toBe('needs-attention')
    expect(record.reason).toBe('plan review')
    expect(record.stateChangedAt).toBe('2026-08-14T11:00:00Z')
    expect(record.stateChangedAtEstimated).toBe(false)
    expect(store.getState().lastSeq).toBe(5)
  })

  it('takes a wait\'s newer read from a reread without moving the state\'s change time', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const wait = (verified_at: string) => ({ kind: 'condition' as const, detail: 'pr:acme/web#582:checks: open', verified_at })
    const status = { from: 'running', to: 'needs-attention', state: 'waiting-ci', reason: 'CI on #582', cause: 'report' }
    await applyEvent(store, statusEvent({ payload: { ...status, wait: wait('2026-08-14T10:59:00Z'), status_seq: 7 } }), fakeApi())
    await applyEvent(store, statusEvent({
      seq: 6, time: '2026-08-14T11:05:00Z',
      payload: { ...status, from: 'needs-attention', wait: wait('2026-08-14T11:04:30Z'), reread: true, status_seq: 8 },
    }), fakeApi())
    const record = store.getState().runs.run_1
    expect(record.wait?.verified_at).toBe('2026-08-14T11:04:30Z')
    expect(record.stateChangedAt).toBe('2026-08-14T11:00:00Z')
  })

  it('drops a status event or snapshot older than the status_seq it holds', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run({ state: 'working', status_seq: 3 })] })) }))
    const held = () => {
      const { status, state, reason, warning, status_seq } = store.getState().runs.run_1
      return { status, state, reason, warning, status_seq }
    }
    const status = (seq: number, payload: Event['payload']) =>
      applyEvent(store, statusEvent({ id: `evt_${seq}`, seq, payload }), fakeApi())
    const warning = 'Codex dismissed questions that could not be recorded for you to see: no space left on device'

    await status(10, { from: 'running', to: 'needs-attention', state: 'waiting-agents', reason: 'waiting on 3 workers', warning, status_seq: 5 })
    expect(held()).toEqual({ status: 'needs-attention', state: 'waiting-agents', reason: 'waiting on 3 workers', warning, status_seq: 5 })
    // Delivered out of order: the stream's seq is newer, the run's status_seq is not.
    await status(11, { from: 'running', to: 'needs-attention', state: 'idle', reason: 'agent idle', status_seq: 4 })
    await status(12, { from: 'needs-attention', to: 'needs-attention', state: 'idle', reason: 'agent idle', status_seq: 5 })
    expect(held()).toMatchObject({ state: 'waiting-agents', warning, status_seq: 5 })
    store.getState().upsertRun(run({ state: 'working', status_seq: 3 }))
    expect(held()).toMatchObject({ status: 'needs-attention', state: 'waiting-agents', warning, status_seq: 5 })

    await status(13, { from: 'needs-attention', to: 'needs-attention', state: 'needs-you', reason: 'needs input: Which port?', status_seq: 6 })
    expect(held()).toEqual({ status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which port?', warning: undefined, status_seq: 6 })
  })

  it('forgets the finish time when a resume reopens a finished run, and keeps the branches the server keeps for it', async () => {
    const store = createRootStore()
    const kept = { branch: 'b', outcome: 'checkout-kept' as const, head: 'h', size: 0, whole: true, bound: 0, error: 'a stash holds work', note: '', kept: true }
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run({ status: 'merged', reason: 'closed', status_seq: 4, finished_at: '2026-08-14T11:00:00Z', sandbox: { state: 'none' }, publish_refusals: [kept] })] })) }))

    await applyEvent(store, statusEvent({ id: 'evt_20', seq: 20, payload: { from: 'merged', to: 'running', state: 'working', status_seq: 5 } }), fakeApi())

    expect(store.getState().runs.run_1).toMatchObject({ status: 'running', finished_at: null, publish_refusals: [kept] })
  })

  it("keeps an ending sandbox through the end's status write, until the end says the sandbox is gone", async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run({ status: 'running', status_seq: 4, sandbox: { state: 'ending', step: 'Saving work' } })] })) }))
    const client = fakeApi({ runGet: vi.fn(async () => run({ status: 'merged', reason: 'closed', status_seq: 5, sandbox: { state: 'none' } })) })

    await applyEvent(store, statusEvent({ id: 'evt_20', seq: 20, payload: { from: 'running', to: 'merged', reason: 'closed', status_seq: 5 } }), client)
    expect(store.getState().runs.run_1).toMatchObject({ status: 'merged', sandbox: { state: 'ending', step: 'Saving work' } })
    expect(client.runGet).not.toHaveBeenCalled()
    await applyEvent(store, statusEvent({ id: 'evt_21', seq: 21, type: 'run.sleep', payload: { sandbox: { state: 'none' } } }), client)
    expect(store.getState().runs.run_1.sandbox).toEqual({ state: 'none' })
    expect(client.runGet).toHaveBeenCalledWith('run_1')
  })

  it('keeps the relaunch start time when an older snapshot arrives', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run({ status: 'running', status_seq: 5, started_at: '2026-08-14T12:00:00Z' })] })) }))

    store.getState().upsertRun(run({ status: 'merged', status_seq: 4, started_at: '2026-08-14T10:00:00Z' }))

    expect(store.getState().runs.run_1).toMatchObject({ status: 'running', started_at: '2026-08-14T12:00:00Z' })
  })

  it('keeps every field a status event set when an older snapshot arrives', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run({ state: 'working', status_seq: 3 })] })) }))
    const flags = () => {
      const { status, state, reason, status_seq, outcome_unseen, finish_unopened, finished_at } = store.getState().runs.run_1
      return { status, state, reason, status_seq, outcome_unseen, finish_unopened, finished_at }
    }

    await applyEvent(store, statusEvent({ id: 'evt_10', seq: 10, payload: {
      from: 'running', to: 'needs-attention', state: 'failed', reason: 'agent reported failure', status_seq: 4, outcome_unseen: true,
    } }), fakeApi())
    const failed = flags()
    store.getState().upsertRun(run({ state: 'working', status_seq: 3, outcome_unseen: false }))
    expect(flags()).toEqual(failed)

    await applyEvent(store, statusEvent({ id: 'evt_11', seq: 11, payload: {
      from: 'needs-attention', to: 'failed', reason: 'agent exited 1', status_seq: 5, outcome_unseen: true, finish_unopened: true,
    } }), fakeApi())
    const finished = flags()
    expect(finished).toMatchObject({ status: 'failed', state: undefined, finish_unopened: true, finished_at: '2026-08-14T11:00:00Z' })
    store.getState().setRuns([run({ state: 'failed', status: 'needs-attention', status_seq: 4, outcome_unseen: true })])
    expect(flags()).toEqual(finished)

    store.getState().applyOutcomeSeen('run_1')
    store.getState().applyFinishOpened('run_1')
    store.getState().upsertRun(run({ status: 'failed', status_seq: 5, outcome_unseen: true, finish_unopened: true }))
    expect(flags()).toMatchObject({ status_seq: 5, outcome_unseen: false, finish_unopened: false })
  })

  it('takes the status-change time from the wire and moves it only when the server does', async () => {
    const store = createRootStore()
    const finished = run({
      status: 'completed', reason: 'agent reported success',
      finished_at: '2026-08-14T10:00:00Z', status_changed_at: '2026-08-14T10:00:05Z',
    })
    const parked = run({
      id: 'run_parked', status: 'needs-attention', reason: 'agent idle', status_changed_at: '2026-08-14T10:17:00Z',
    })
    const legacy = run({ id: 'run_legacy', status: 'needs-attention', reason: 'agent idle' })
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [finished, parked, legacy] })) }))
    const changed = (id: string) => {
      const { stateChangedAt, stateChangedAtEstimated } = store.getState().runs[id]
      return [stateChangedAt, stateChangedAtEstimated]
    }
    const status = (run_id: string, seq: number, time: string, payload: Event['payload']) =>
      applyEvent(store, statusEvent({ id: `evt_${seq}`, seq, run_id, time, payload }), fakeApi())
    expect(changed('run_1')).toEqual(['2026-08-14T10:00:05Z', false])
    expect(changed('run_parked')).toEqual(['2026-08-14T10:17:00Z', false])
    expect(changed('run_legacy')).toEqual([legacy.started_at, true])

    // A new reason for the same final status keeps the time.
    await status('run_1', 6, '2026-08-21T10:00:00Z', { from: 'completed', to: 'completed', reason: 'closed' })
    expect(store.getState().runs.run_1.reason).toBe('closed')
    expect(changed('run_1')).toEqual(['2026-08-14T10:00:05Z', false])
    await status('run_1', 7, '2026-08-21T11:00:00Z', { from: 'completed', to: 'merged', reason: 'closed' })
    expect(changed('run_1')).toEqual(['2026-08-21T11:00:00Z', false])

    await status('run_parked', 9, '2026-08-14T10:30:00Z', { from: 'needs-attention', to: 'needs-attention', reason: 'agent idle' })
    expect(changed('run_parked')).toEqual(['2026-08-14T10:17:00Z', false])
    await status('run_parked', 10, '2026-08-14T10:31:00Z', { from: 'needs-attention', to: 'needs-attention', reason: 'blocked: need a decision' })
    expect(changed('run_parked')).toEqual(['2026-08-14T10:31:00Z', false])
  })

  it('keeps the newer change time when an older snapshot of the same status arrives late', async () => {
    const store = createRootStore()
    const parked = run({ status: 'needs-attention', reason: 'agent idle', status_changed_at: '2026-08-14T10:05:00Z' })
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [parked] })) }))
    const changedAt = () => store.getState().runs.run_1.stateChangedAt

    // The reason changes while a run.get sent before it is still in flight.
    const blocked = { from: 'needs-attention', to: 'needs-attention', reason: 'blocked: need a decision' }
    await applyEvent(store, statusEvent({ time: '2026-08-14T10:18:00.523Z', payload: blocked }), fakeApi())
    store.getState().upsertRun(parked)
    expect(changedAt()).toBe('2026-08-14T10:18:00.523Z')
    expect(store.getState().runs.run_1.stateChangedAtEstimated).toBe(false)

    // The same change read back in whole seconds does not move it either.
    store.getState().upsertRun({ ...parked, reason: blocked.reason, status_changed_at: '2026-08-14T10:18:00Z' })
    expect(changedAt()).toBe('2026-08-14T10:18:00.523Z')
    // A later change the stream has not delivered yet does.
    store.getState().upsertRun({ ...parked, status_changed_at: '2026-08-14T10:20:00Z' })
    expect(changedAt()).toBe('2026-08-14T10:20:00Z')
  })

  it('applies input for an unseen run and protects the cleared set from a late snapshot', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [] })) }))
    const question = { id: 'q1', session_id: 'foreground', kind: 'question' as const }
    const permission = { id: 'q1', session_id: 'background', kind: 'permission' as const }
    const stale = run({ pending_inputs: [question, permission] })
    const client = fakeApi({ runGet: vi.fn(async () => stale) })
    const input = (seq: number, pending_inputs: Run['pending_inputs']) =>
      applyEvent(store, statusEvent({ seq, type: 'run.input', payload: { pending_inputs } }), client)
    await input(1, [question, permission])
    const changedAt = store.getState().runs.run_1.stateChangedAt
    await input(2, [permission])
    expect(store.getState().runs.run_1.pending_inputs).toEqual([permission])
    await input(3, [])
    store.getState().upsertRun(stale)
    expect(store.getState().runs.run_1.pending_inputs).toEqual([])
    expect(store.getState().runs.run_1.status).toBe('running')
    expect(store.getState().runs.run_1.stateChangedAt).toBe(changedAt)
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run({ pending_inputs: [question] })] })) }))
    expect(store.getState().runs.run_1.pending_inputs).toEqual([question])
  })

  it('ages requests from the time read with them, never from a read of other requests', async () => {
    const store = createRootStore()
    const ask = (id: string) => ({ id, session_id: 'foreground', kind: 'permission' as const })
    const asking = (id: string, needs_you_since: string) => run({ pending_inputs: [ask(id)], needs_you_since })
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [asking('p1', '2026-08-14T10:00:00Z')] })) }))
    const since = () => store.getState().runs.run_1.needs_you_since
    expect(since()).toBe('2026-08-14T10:00:00Z')
    const input = (seq: number, id: string, read: Run) =>
      applyEvent(store, statusEvent({ seq, type: 'run.input', payload: { pending_inputs: [ask(id)] } }), fakeApi({ runGet: vi.fn(async () => read) }))

    await input(1, 'p2', asking('p2', '2026-08-14T10:30:00Z'))
    expect(since()).toBe('2026-08-14T10:30:00Z')
    // A read sent before the change keeps the held requests, and their time.
    store.getState().upsertRun(asking('p1', '2026-08-14T10:00:00Z'))
    expect(since()).toBe('2026-08-14T10:30:00Z')
    // One that lands after the requests changed again dates none of the held ones, until the event of that change.
    await input(2, 'p3', asking('p4', '2026-08-14T11:00:00Z'))
    expect(since()).toBeUndefined()
    await input(3, 'p4', asking('p4', '2026-08-14T11:00:00Z'))
    expect(since()).toBe('2026-08-14T11:00:00Z')
  })

  it('shows new requests only with their time, which a late read of the same ids never moves back', async () => {
    const store = createRootStore()
    const dialog = { id: 'ui-prompt:7', session_id: 'pi', kind: 'extension_ui' as const }
    const old = run({ pending_inputs: [dialog], needs_you_since: '2026-08-14T10:02:00Z' })
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run()] })) }))
    const record = () => store.getState().runs.run_1
    await applyEvent(store, statusEvent({ seq: 1, type: 'run.input', payload: { pending_inputs: [] } }), fakeApi())
    // While the time is read, the store still holds no request: no row ages it from the turn.
    const runGet = vi.fn(async () => {
      expect(record().pending_inputs).toEqual([])
      return run({ pending_inputs: [dialog], needs_you_since: '2026-08-14T11:30:00Z' })
    })
    await applyEvent(store, statusEvent({ seq: 2, type: 'run.input', payload: { pending_inputs: [dialog] } }), fakeApi({ runGet }))
    expect(runGet).toHaveBeenCalledTimes(1)
    expect(record().needs_you_since).toBe('2026-08-14T11:30:00Z')
    // A list sent while the same id named the earlier dialog lands late.
    store.getState().addRuns([old])
    expect(record().needs_you_since).toBe('2026-08-14T11:30:00Z')
    // A request of another kind under the same id is not the one held.
    store.getState().upsertRun(run({ pending_inputs: [{ ...dialog, kind: 'question' }], needs_you_since: '2026-08-14T12:00:00Z' }))
    expect(record().needs_you_since).toBe('2026-08-14T11:30:00Z')
  })

  it('reads a resumed session for the time its paused record left out', async () => {
    const store = createRootStore()
    const request = { id: 'p1', session_id: 'foreground', kind: 'permission' as const }
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run({ pending_inputs: [request], paused: true })] })) }))
    expect(store.getState().runs.run_1.needs_you_since).toBeUndefined()
    const runGet = vi.fn(async () => run({ pending_inputs: [request], needs_you_since: '2026-08-14T10:00:00Z' }))
    await applyEvent(store, statusEvent({ seq: 1, type: 'workspace.timeline', payload: { kind: 'resume' } }), fakeApi({ runGet }))
    expect(store.getState().runs.run_1.needs_you_since).toBe('2026-08-14T10:00:00Z')
  })

  it.each(['completed', 'failed'] as const)(
    'invalidates native requests on %s even without an input-clearing event',
    async (status) => {
      const request = { id: 'q1', session_id: 'foreground', kind: 'question' as const }
      const stale = run({ pending_inputs: [request], unanswered_questions: 1 })
      const store = createRootStore()
      const client = fakeApi({ runList: vi.fn(async () => ({ runs: [stale] })) })
      await hydrate(store, client)

      await applyEvent(store, statusEvent({ seq: 1 }), client)
      expect(store.getState().runs.run_1.pending_inputs).toEqual([request])
      await applyEvent(store, statusEvent({ seq: 2, payload: { to: status } }), client)
      expect(store.getState().runs.run_1.pending_inputs).toEqual([])
      expect(store.getState().runs.run_1.unanswered_questions).toBe(1)

      store.getState().upsertRun({ ...stale, status })
      await applyEvent(store, statusEvent({
        seq: 3,
        type: 'run.input',
        payload: { pending_inputs: [request] },
      }), client)
      expect(store.getState().runs.run_1.pending_inputs).toEqual([])
    },
  )

  it('stamps finished_at on a terminal transition', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ payload: { to: 'completed' } }), fakeApi())

    expect(store.getState().runs.run_1.finished_at).toBe('2026-08-14T11:00:00Z')
  })

  it('rereads a run whose wait conditions changed', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const waits = [{ id: 'wait_1', revision: 1, spec: 'run:run_2:finished', kind: 'run_finished' as const, run_id: 'run_2',
      state: 'resolved' as const, outcome: 'completed', observed: {}, summary: '', consecutive_failures: 0, delivery_attempts: 0,
      created_at: '2026-08-14T10:00:00Z', expires_at: '2026-08-21T10:00:00Z' }]
    const runGet = vi.fn().mockResolvedValue(run({ wait_conditions: waits }))
    await applyEvent(store, statusEvent({ seq: 6, type: 'run.wait.changed', payload: { wait_id: 'wait_1', state: 'resolved' } }), fakeApi({ runGet }))
    expect(runGet).toHaveBeenCalledWith('run_1')
    expect(store.getState().runs.run_1?.wait_conditions).toEqual(waits)
  })

  it('takes the sleep, the wake error and since when wakes fail from run.sleep, and clears them on the wake', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const asleep = { asleep_since: '2026-08-14T10:00:00Z', wake_error: 'wake the session: no space left on device', wake_error_since: '2026-08-14T10:30:00Z' }
    await applyEvent(store, statusEvent({ seq: 6, type: 'run.sleep', payload: asleep }), fakeApi())
    expect(store.getState().runs.run_1).toMatchObject(asleep)
    await applyEvent(store, statusEvent({ seq: 7, type: 'run.sleep', payload: {} }), fakeApi())
    expect(store.getState().runs.run_1).toMatchObject({ asleep_since: undefined, wake_error: undefined, wake_error_since: undefined })
  })

  it('takes why a conversation was not restored from run.sleep, and clears it once one opens', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const waiting = { conversation_error: 'open the agent conversation: restore conversation sess-1: Session not found' }
    await applyEvent(store, statusEvent({ seq: 6, type: 'run.sleep', payload: waiting }), fakeApi())
    expect(store.getState().runs.run_1).toMatchObject(waiting)
    await applyEvent(store, statusEvent({ seq: 7, type: 'run.sleep', payload: {} }), fakeApi())
    expect(store.getState().runs.run_1?.conversation_error).toBeUndefined()
  })

  it("takes whether Resume can bring a Standard session's conversation back from run.sleep, and clears it once the agent runs", async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const shell = { conversation_error: 'the agent exited with code 0', conversation_resumable: true }
    await applyEvent(store, statusEvent({ seq: 6, type: 'run.sleep', payload: shell }), fakeApi())
    expect(store.getState().runs.run_1).toMatchObject(shell)
    await applyEvent(store, statusEvent({ seq: 7, type: 'run.sleep', payload: {} }), fakeApi())
    expect(store.getState().runs.run_1).toMatchObject({ conversation_error: undefined, conversation_resumable: undefined })
  })

  it("takes a session's sandbox from run.sleep, and drops a failed start's error when the session ends", async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ seq: 6, type: 'run.sleep', payload: { sandbox: { state: 'starting', step: 'Running setup' } } }), fakeApi())
    expect(store.getState().runs.run_1?.sandbox).toEqual({ state: 'starting', step: 'Running setup' })
    const failed = { state: 'none', error: 'setup script exited 1', ended_before: 'completed' } as const
    await applyEvent(store, statusEvent({ seq: 7, type: 'run.sleep', payload: { sandbox: failed } }), fakeApi({ runGet: vi.fn(async () => run({ sandbox: failed })) }))
    expect(store.getState().runs.run_1?.sandbox).toEqual(failed)
    await applyEvent(store, statusEvent({ seq: 8, payload: { from: 'needs-attention', to: 'completed', status_seq: 91 } }), fakeApi())
    expect(store.getState().runs.run_1?.sandbox).toEqual({ state: 'none' })
  })

  it('keeps where an ended session\'s work is through a status change its end did not make, such as Close as merged', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().upsertRun(run({ status: 'completed', review: 'ready', branch: 'cloudfield/run-1', last_commit: '0123456789abcdef', status_seq: 4, sandbox: { state: 'none' } }))
    await applyEvent(store, statusEvent({ payload: { from: 'completed', to: 'merged', status_seq: 5 } }), fakeApi())
    expect(store.getState().runs.run_1?.sandbox).toEqual({ state: 'none' })
    expect(closedWork(store.getState().runs.run_1!)).toBe('Work is on cloudfield/run-1 at 01234567.')
  })

  it('takes the sandbox an older server keeps from run.retention, and forgets it when the session reopens', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const client = fakeApi()
    await applyEvent(store, statusEvent({ seq: 1, payload: { to: 'completed', reason: 'agent reported success' } }), client)
    const kept = { container_retained_until: '2030-01-02T03:04:05Z', cleanup_pending: true }
    await applyEvent(store, statusEvent({ seq: 2, type: 'run.retention', payload: kept }), client)
    expect(store.getState().runs.run_1).toMatchObject(kept)
    await applyEvent(store, statusEvent({ seq: 3, type: 'run.retention', payload: {} }), client)
    expect(store.getState().runs.run_1).toMatchObject({ container_retained_until: undefined, cleanup_pending: undefined })
    await applyEvent(store, statusEvent({ seq: 4, type: 'run.retention', payload: kept }), client)
    await applyEvent(store, statusEvent({ seq: 5, payload: { to: 'running' } }), client)
    expect(store.getState().runs.run_1.container_retained_until).toBeUndefined()
  })

  it('drops why a conversation was not restored when the session ends, for a page that missed its clear', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ seq: 6, type: 'run.sleep', payload: { conversation_error: 'restore conversation sess-1: Session not found' } }), fakeApi())
    await applyEvent(store, statusEvent({ seq: 7, payload: { from: 'needs-attention', to: 'needs-attention', reason: 'plan review', status_seq: 90 } }), fakeApi())
    expect(store.getState().runs.run_1?.conversation_error).toBeDefined()
    await applyEvent(store, statusEvent({ seq: 8, payload: { from: 'needs-attention', to: 'completed', status_seq: 91 } }), fakeApi())
    expect(store.getState().runs.run_1).toMatchObject({ status: 'completed' })
    expect(store.getState().runs.run_1?.conversation_error).toBeUndefined()
  })

  it('drops a run.wait.changed reread answered after its connection was replaced', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const before = store.getState().runs.run_1
    const abort = new AbortController()
    const runGet = vi.fn(async () => {
      abort.abort()
      return run({ wait_conditions: [] })
    })
    expect(await applyEvent(store, statusEvent({ seq: 7, type: 'run.wait.changed', payload: { wait_id: 'wait_1', state: 'resolved' } }), fakeApi({ runGet }), abort.signal)).toBe(false)
    expect(store.getState().runs.run_1).toBe(before)
  })

  it('flags an agent-reported outcome, and clears it on run.outcome_seen or the next transition', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    const reported = { from: 'running', to: 'completed', reason: 'agent reported success', outcome_unseen: true }
    await applyEvent(store, statusEvent({ payload: reported }), fakeApi())
    expect(store.getState().runs.run_1.outcome_unseen).toBe(true)

    await applyEvent(
      store,
      statusEvent({ id: 'evt_seen', seq: 6, type: 'run.outcome_seen', payload: {} }),
      fakeApi(),
    )
    expect(store.getState().runs.run_1.outcome_unseen).toBe(false)
    expect(store.getState().runs.run_1.status).toBe('completed')

    await applyEvent(store, statusEvent({ id: 'evt_again', seq: 7, payload: reported }), fakeApi())
    expect(store.getState().runs.run_1.outcome_unseen).toBe(true)
    // A status event without the field - a close, a relaunch, an older
    // gateway - clears it.
    await applyEvent(
      store,
      statusEvent({ id: 'evt_closed', seq: 8, payload: { from: 'completed', to: 'merged' } }),
      fakeApi(),
    )
    expect(store.getState().runs.run_1.outcome_unseen).toBe(false)
  })

  it('clears the unopened mark when a session is archived, so a restore does not bring it back', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.setState({ runs: runRecords(run({ status: 'interrupted', state: '', finish_unopened: true })) })
    store.getState().applyRunArchived('run_1', '2026-08-14T10:30:00Z')
    store.getState().applyRunArchived('run_1', null)
    expect(store.getState().runs.run_1.finish_unopened).toBe(false)
  })

  it('counts run.finish_opened and run.outcome_seen for a session the store does not hold', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ id: 'evt_opened', seq: 6, run_id: 'run_gone', type: 'run.finish_opened', payload: {} }), fakeApi())
    await applyEvent(store, statusEvent({ id: 'evt_seen', seq: 7, run_id: 'run_gone', type: 'run.outcome_seen', payload: {} }), fakeApi())
    expect(store.getState().openedSeq.run_gone).toBe(2)
    expect(store.getState().runs.run_gone).toBeUndefined()
  })

  it('marks a finish unopened until run.finish_opened, run.outcome_seen or the next transition', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const flags = () => {
      const { outcome_unseen, finish_unopened } = store.getState().runs.run_1
      return { outcome_unseen, finish_unopened }
    }
    const reported = {
      from: 'running', to: 'completed', reason: 'agent reported success', outcome_unseen: true, finish_unopened: true,
    }

    await applyEvent(store, statusEvent({ payload: reported }), fakeApi())
    expect(flags()).toEqual({ outcome_unseen: true, finish_unopened: true })
    await applyEvent(store, statusEvent({ id: 'evt_opened', seq: 6, type: 'run.finish_opened', payload: {} }), fakeApi())
    expect(flags()).toEqual({ outcome_unseen: true, finish_unopened: false })

    await applyEvent(store, statusEvent({ id: 'evt_again', seq: 7, payload: reported }), fakeApi())
    await applyEvent(store, statusEvent({ id: 'evt_seen', seq: 8, type: 'run.outcome_seen', payload: {} }), fakeApi())
    expect(flags()).toEqual({ outcome_unseen: false, finish_unopened: false })

    const exited = { from: 'running', to: 'failed', reason: 'agent exited 1', finish_unopened: true }
    await applyEvent(store, statusEvent({ id: 'evt_exited', seq: 9, payload: exited }), fakeApi())
    expect(flags()).toEqual({ outcome_unseen: false, finish_unopened: true })
    // A status event without the field - a member's close, a relaunch, an
    // older gateway - clears it.
    await applyEvent(
      store,
      statusEvent({ id: 'evt_closed', seq: 10, payload: { from: 'failed', to: 'abandoned', reason: 'closed' } }),
      fakeApi(),
    )
    expect(flags()).toEqual({ outcome_unseen: false, finish_unopened: false })
  })

  it('shows and clears that a Resume waits from run.resume.waiting events', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, protectedEvent({ id: 'evt_waits', type: 'run.resume.waiting', payload: { waiting: true } }), fakeApi())
    expect(store.getState().runs.run_1.resume_waiting).toBe(true)
    await applyEvent(store, protectedEvent({ id: 'evt_waits_no_more', seq: 8, type: 'run.resume.waiting', payload: { waiting: false } }), fakeApi())
    expect(store.getState().runs.run_1.resume_waiting).toBe(false)
  })

  it('drops a waiting Resume the server no longer reports, as after its restart, on the next read of the session', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, protectedEvent({ id: 'evt_waits', type: 'run.resume.waiting', payload: { waiting: true } }), fakeApi())
    const held = store.getState().runs.run_1
    expect(held.resume_waiting).toBe(true)
    const { resume_waiting: _, ...fresh } = held
    store.getState().upsertRun(fresh)
    expect(store.getState().runs.run_1.resume_waiting).toBeUndefined()
  })

  it('updates a run protection flag from run.protected events', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    expect(store.getState().runs.run_1.protected).toBeUndefined()
    await applyEvent(store, protectedEvent(), fakeApi())
    expect(store.getState().runs.run_1.protected).toBe(true)

    await applyEvent(
      store,
      protectedEvent({ id: 'evt_unprotected', seq: 8, payload: { protected: false } }),
      fakeApi(),
    )
    expect(store.getState().runs.run_1.protected).toBe(false)
    expect(store.getState().lastSeq).toBe(8)
  })

  it('updates a run archive state from run.archived events, fetching an unseen run first', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [] })) }))
    const client = fakeApi({ runGet: vi.fn(async () => run({ id: 'run_1' })) })

    expect(store.getState().runs.run_1).toBeUndefined()
    await applyEvent(store, archivedEvent(), client)

    expect(client.runGet).toHaveBeenCalledWith('run_1')
    expect(store.getState().runs.run_1.archived_at).toBe('2026-08-14T11:03:00Z')

    // A null archive timestamp means restored.
    await applyEvent(
      store,
      archivedEvent({
        id: 'evt_restored',
        seq: 10,
        payload: { archived_at: null },
      }),
      client,
    )

    expect(store.getState().runs.run_1.archived_at).toBeUndefined()
    expect(store.getState().lastSeq).toBe(10)
  })

  it('has the mentions read again when a session that may hold them is deleted, archived or brought back', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const rereads = async (ev: Event) => {
      const before = store.getState().mentionEvents
      await applyEvent(store, ev, fakeApi())
      return store.getState().mentionEvents - before
    }
    const deleted = { type: 'run.deleted', payload: {}, run_id: 'run_unread' }
    expect(await rereads({ ...archivedEvent({ id: 'evt_1', seq: 11 }), ...deleted })).toBe(0)
    expect(await rereads({ ...archivedEvent({ id: 'evt_2', seq: 12 }), payload: {} })).toBe(1)
    store.getState().setMentionCount(1)
    expect(await rereads({ ...archivedEvent({ id: 'evt_4', seq: 14 }), ...deleted })).toBe(1)
    expect(await rereads(archivedEvent({ id: 'evt_5', seq: 15 }))).toBe(1)
  })

  // Archiving moves a session between lists, and the finished subsessions under it with it: only the server knows where
  // the ones the store has not read now sit. The connection reads the lists again once its queue has drained.
  it('marks the lists stale when a session it does not hold, or holds without its subsessions, is archived or deleted', async () => {
    const store = createRootStore()
    const history = [runHistory({ finished: 4 })]
    const lead = run({ id: 'run_lead', status: 'merged', subsessions: { finished: 2, failed: 0 } })
    const listed = { runs: [run(), lead], history }
    await hydrate(store, fakeApi({ runList: vi.fn(async () => listed) }))
    const client = fakeApi({ runList: vi.fn(async () => listed) })
    const stale = async (ev: Event) => {
      store.getState().setRuns(listed.runs, history)
      await applyEvent(store, ev, client)
      return store.getState().runsStale
    }

    expect(await stale(archivedEvent({ run_id: 'run_lead' }))).toBe(true)
    expect(await stale(archivedEvent({ id: 'evt_other', seq: 11, run_id: 'run_unread' }))).toBe(true)
    expect(await stale({ ...archivedEvent({ id: 'evt_gone', seq: 12, run_id: 'run_unread' }), type: 'run.deleted', payload: {} })).toBe(true)
    // A held session with nothing unread under it is followed from the event alone.
    expect(await stale(archivedEvent({ id: 'evt_held', seq: 13, run_id: 'run_1' }))).toBe(false)
    expect(store.getState().runs.run_1.archived_at).toBe('2026-08-14T11:03:00Z')
    expect(client.runList).not.toHaveBeenCalled()
  })

  it('updates a run title from a run.title event', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    await applyEvent(store, titleEvent(), fakeApi())

    expect(store.getState().runs.run_1.title).toBe('Fixing the login bug')
    expect(store.getState().lastSeq).toBe(6)
  })

  it('updates a run model from a run.model event', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    await applyEvent(store, titleEvent({ id: 'evt_model', type: 'run.model', payload: { model: 'opus' } }), fakeApi())

    expect(store.getState().runs.run_1.model).toBe('opus')
    expect(store.getState().lastSeq).toBe(6)
  })

  it('reads a held run again on git.branch.renamed, so every view shows the new branch', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const renamed = { ...run(), branch: 'cloudfield/fix-login' }
    const client = fakeApi({ runGet: vi.fn(async () => renamed), runList: vi.fn(async () => ({ runs: [renamed] })) })

    await applyEvent(store, titleEvent({ id: 'evt_renamed', type: 'git.branch.renamed', payload: { from: run().branch, to: 'cloudfield/fix-login' } }), client)

    expect(store.getState().runs.run_1.branch).toBe('cloudfield/fix-login')
  })

  it('updates a run effort from a run.effort event', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    await applyEvent(store, titleEvent({ id: 'evt_effort', type: 'run.effort', payload: { effort: 'high' } }), fakeApi())

    expect(store.getState().runs.run_1.effort).toBe('high')
    expect(store.getState().lastSeq).toBe(6)
  })
  it('removes a run when the server publishes its deletion', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().setTerminalWriteIntent('run_1', {
      write: true,
      identityKey: 'member:alice',
      terminalCacheEpoch: 1,
      authorityKey: 'authority:run_1',
      runCreatedAt: store.getState().runs.run_1.created_at,
    })
    store.getState().setTerminalControlSession('run_1', {
      identityKey: 'member:alice',
      terminalCacheEpoch: 1,
      authorityKey: 'authority:run_1',
      runCreatedAt: store.getState().runs.run_1.created_at,
      controlSessionID: 'tab-1',
    })

    expect(await applyEvent(
      store,
      statusEvent({ seq: 7, type: 'run.deleted', payload: {} }),
      fakeApi(),
    )).toBe(true)

    expect(store.getState().terminalWriteIntents.run_1).toBeUndefined()
    expect(store.getState().terminalControlSessions.run_1).toBeUndefined()
    expect(store.getState().runs.run_1).toBeUndefined()
    expect(store.getState().lastSeq).toBe(7)
  })
  it('accepts a stale status event after local deletion', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().removeRun('run_1')
    const client = fakeApi({
      runGet: vi.fn(async () => {
        throw new ApiError(404, 'run.get: not found')
      }),
    })

    expect(await applyEvent(store, statusEvent({ seq: 8 }), client)).toBe(true)
    expect(client.runGet).toHaveBeenCalledWith('run_1')
    expect(store.getState().lastSeq).toBe(8)
  })

  it('ignores an event already applied, so replay is idempotent', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())

    await applyEvent(store, statusEvent({ seq: 9 }), fakeApi())
    await applyEvent(
      store,
      statusEvent({ seq: 9, payload: { to: 'failed' } }),
      fakeApi(),
    )

    expect(store.getState().runs.run_1.status).toBe('needs-attention')
    expect(store.getState().lastSeq).toBe(9)
  })

  it('fetches a run it has never seen before applying its status', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [] })) }))
    const client = fakeApi({ runGet: vi.fn(async () => run({ id: 'run_9' })) })

    expect(await applyEvent(store, statusEvent({ run_id: 'run_9' }), client)).toBe(
      true,
    )

    expect(client.runGet).toHaveBeenCalledWith('run_9')
    expect(store.getState().runs.run_9).toBeDefined()
    expect(store.getState().lastSeq).toBe(5)
  })

  it('reports the event unresolved when that fetch fails, cursor untouched', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [] })) }))
    const client = fakeApi({
      runGet: vi.fn(async () => {
        throw new Error('502 Bad Gateway')
      }),
    })

    expect(await applyEvent(store, statusEvent({ run_id: 'run_9' }), client)).toBe(
      false,
    )

    expect(store.getState().lastSeq).toBe(0)
  })

  it('re-reads a run when it is handed off, so ownership follows', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    expect(store.getState().runs.run_1.member_id).toBe(alice.id)
    const client = fakeApi({
      runGet: vi.fn(async () => run({ member_id: bob.id })),
    })

    // A handoff publishes only a timeline entry, no run.status event.
    await applyEvent(
      store,
      statusEvent({
        type: 'workspace.timeline',
        payload: { kind: 'handoff', message: bob.id },
      }),
      client,
    )

    expect(client.runGet).toHaveBeenCalledWith('run_1')
    expect(store.getState().runs.run_1.member_id).toBe(bob.id)
    expect(store.getState().lastSeq).toBe(5)
  })
  it('re-reads a run when its unpublished branches change, and not on another note', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const deleted = { branch: 'b', outcome: 'branch-deleted' as const, head: 'h', size: 0, whole: true, bound: 1, note: 'Cloudfield did not publish branch b: a member deleted it' }
    const client = fakeApi({ runGet: vi.fn(async () => run({ publish_refusals: [deleted] })) })
    const note = (seq: number, message: string) => statusEvent({ id: `evt_${seq}`, seq, type: 'workspace.timeline', payload: { kind: 'note', message } })

    await applyEvent(store, note(5, 'a note about something else'), client)
    expect(client.runGet).not.toHaveBeenCalled()
    await applyEvent(store, note(6, 'Cloudfield did not publish branch b: a member deleted it'), client)
    expect(store.getState().runs.run_1.publish_refusals).toEqual([deleted])
    vi.mocked(client.runGet).mockResolvedValue(run())
    await applyEvent(store, note(7, 'Cloudfield published branch b, which it did not publish when the session ended.'), client)
    expect(store.getState().runs.run_1.publish_refusals).toBeUndefined()
    const failed = { ...deleted, outcome: 'publish-failed' as const, error: 'fatal: cannot lock ref', note: 'Cloudfield could not publish commit h to branch b' }
    vi.mocked(client.runGet).mockResolvedValue(run({ publish_refusals: [failed] }))
    await applyEvent(store, note(8, 'Cloudfield could not publish commit h to branch b:\nfatal: cannot lock ref'), client)
    expect(store.getState().runs.run_1.publish_refusals).toEqual([failed])
    vi.mocked(client.runGet).mockResolvedValue(run())
    await applyEvent(store, note(9, 'Cloudfield no longer tries to publish branch b: the session\'s checkout or its workspace repository is gone.'), client)
    expect(store.getState().runs.run_1.publish_refusals).toBeUndefined()
    const kept = { ...deleted, outcome: 'checkout-kept' as const, error: 'gitengine: keep the checkout: disk full', retry: false, retry_reason: 'kept' }
    vi.mocked(client.runGet).mockResolvedValue(run({ publish_refusals: [kept] }))
    await applyEvent(store, note(10, 'Cloudfield keeps this session\'s checkout and tries again later: gitengine: keep the checkout: disk full'), client)
    expect(store.getState().runs.run_1.publish_refusals).toEqual([kept])
    vi.mocked(client.runGet).mockResolvedValue(run())
    await applyEvent(store, note(11, 'Cloudfield removed the checkout it kept for branch b.'), client)
    expect(store.getState().runs.run_1.publish_refusals).toBeUndefined()
    vi.mocked(client.runGet).mockResolvedValue(run({ publish_refusals: [kept] }))
    await applyEvent(store, note(12, 'Cloudfield keeps this session\'s checkout of branch b:\na stash holds work'), client)
    vi.mocked(client.runGet).mockResolvedValue(run())
    await applyEvent(store, note(13, 'Discarded the checkout Cloudfield kept for this session. What it held that the branches lack is gone:\nbranch b: a stash holds work'), client)
    expect(store.getState().runs.run_1.publish_refusals).toBeUndefined()
  })
  it('re-reads every loaded session of a tree when a lift or its undo is noted on one of them', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run(), run({ id: 'run_2', root_run_id: 'run_1' }), run({ id: 'run_3' })] })) }))
    const lifted = { mode: 'confined' as const, version: 2, lifted_at: '2026-12-16T10:00:00Z' }
    const client = fakeApi({ runGet: vi.fn(async (id: string) => run({ id, root_run_id: id === 'run_1' ? undefined : 'run_1', carry: lifted })) })
    const note = (seq: number, message: string) => statusEvent({ id: `evt_${seq}`, seq, type: 'workspace.timeline', run_id: 'run_2', payload: { kind: 'note', message } })

    await applyEvent(store, note(5, 'Alice let this session tree merge with their GitHub login.'), client)
    expect(vi.mocked(client.runGet).mock.calls.map(([id]) => id).sort()).toEqual(['run_1', 'run_2'])
    expect(store.getState().runs.run_1.carry).toEqual(lifted)
    vi.mocked(client.runGet).mockClear()
    await applyEvent(store, note(6, 'Alice stopped letting this session tree merge.'), client)
    expect(vi.mocked(client.runGet).mock.calls.map(([id]) => id).sort()).toEqual(['run_1', 'run_2'])
  })
  it('re-reads which branches the server keeps when the sandbox state moves, which no other event says', async () => {
    const store = createRootStore()
    const kept = { branch: 'b', outcome: 'checkout-kept' as const, head: 'h', size: 0, whole: true, bound: 0, error: 'a stash holds work', note: '', kept: true }
    await hydrate(store, fakeApi({ runList: vi.fn(async () => ({ runs: [run({ status: 'running', status_seq: 4, sandbox: { state: 'none' }, publish_refusals: [kept] })] })) }))
    const client = fakeApi({ runGet: vi.fn(async () => run({ status: 'running', status_seq: 4, sandbox: { state: 'starting', step: 'Starting sandbox' } })) })
    const sleep = (seq: number, sandbox: Run['sandbox']) => applyEvent(store, statusEvent({ id: `evt_${seq}`, seq, type: 'run.sleep', payload: { sandbox } }), client)

    await sleep(20, { state: 'starting', step: 'Starting sandbox' })
    expect(client.runGet).toHaveBeenCalledTimes(1)
    expect(store.getState().runs.run_1.publish_refusals).toBeUndefined()
    await sleep(21, { state: 'starting', step: 'Running setup' })
    expect(client.runGet).toHaveBeenCalledTimes(1)
    vi.mocked(client.runGet).mockResolvedValue(run({ status: 'running', status_seq: 4, sandbox: { state: 'none', error: 'setup script exited 1' }, publish_refusals: [kept] }))
    await sleep(22, { state: 'none', error: 'setup script exited 1' })
    expect(client.runGet).toHaveBeenCalledTimes(2)
    expect(store.getState().runs.run_1.publish_refusals).toEqual([kept])
  })
  it('re-reads a run on an Always allow change, and not on an automatic answer', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const auto = { from: 'session' as const, set_by: alice.id, set_at: '2026-11-29T10:00:00Z', source: 'card' as const, client: 'dashboard' as const }
    const client = fakeApi({ runGet: vi.fn(async () => run({ auto_allow: auto })) })
    const note = (seq: number, message: string) => statusEvent({ id: `evt_${seq}`, seq, type: 'workspace.timeline', payload: { kind: 'note', message } })

    await applyEvent(store, note(5, 'allowed automatically (Always allow, turned on by Alice): ls'), client)
    expect(client.runGet).not.toHaveBeenCalled()
    await applyEvent(store, note(6, 'turned Always allow on for this session and the sessions under it (from the dashboard)'), client)
    expect(client.runGet).toHaveBeenCalledWith('run_1')
    expect(store.getState().runs.run_1.auto_allow).toEqual(auto)
  })
  it('reads Always allow once when an automatic answer lands on a session shown as asking', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().setInfo({ ...store.getState().info!, features: ['auto-allow'] })
    const auto = { from: 'session' as const, set_by: alice.id, set_at: '2026-11-29T10:00:00Z', source: 'card' as const, client: 'dashboard' as const }
    const client = fakeApi({ runGet: vi.fn(async () => run({ auto_allow: auto })) })
    const answered = (seq: number) => statusEvent({ id: `evt_${seq}`, seq, type: 'workspace.timeline', payload: { kind: 'note', message: 'allowed automatically (Always allow, turned on by Alice): ls' } })
    await applyEvent(store, answered(5), client)
    expect(store.getState().runs.run_1.auto_allow).toEqual(auto)
    vi.mocked(client.runGet).mockClear()
    await applyEvent(store, answered(6), client)
    expect(client.runGet).not.toHaveBeenCalled()
  })
  it('re-reads the sessions under one whose Always allow changed: they follow it and get no note', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().upsertRun(run({ id: 'run_child', parent_run_id: 'run_1' }))
    store.getState().upsertRun(run({ id: 'run_grandchild', parent_run_id: 'run_child' }))
    const auto = { from: 'parent' as const, set_by: alice.id, set_at: '2026-11-29T10:00:00Z', source: 'card' as const, client: 'dashboard' as const }
    const client = fakeApi({ runGet: vi.fn(async (id: string) => run({ id, ...(id === 'run_child' ? { parent_run_id: 'run_1', auto_allow: auto } : {}) })) })
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, type: 'workspace.timeline', payload: { kind: 'note', message: 'turned Always allow on for this session and the sessions under it (from the dashboard)' } }), client)
    expect(client.runGet).toHaveBeenCalledWith('run_child')
    expect(client.runGet).toHaveBeenCalledWith('run_grandchild')
    expect(store.getState().runs.run_child.auto_allow).toEqual(auto)
  })
  it("reads Always allow again in a workspace whose steer-others rule or a member's access changed", async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().setInfo({ ...store.getState().info!, features: ['auto-allow'] })
    const enhanced = { mode: 'acp', acp: true, member_id: bob.id }
    store.getState().upsertRun(run({ id: 'run_here', ...enhanced }))
    store.getState().upsertRun(run({ id: 'run_extra', ...enhanced, workspace_id: 'ws_other', repos: [{ workspace_id: workspace.id, name: 'app', path: '/repos/app', branch: 'main', primary: false }] }))
    store.getState().upsertRun(run({ id: 'run_done', ...enhanced, status: 'completed' }))
    store.getState().upsertRun(run({ id: 'run_elsewhere', ...enhanced, workspace_id: 'ws_other' }))
    const auto = { from: 'session' as const, set_by: alice.id, set_at: '2026-11-29T10:00:00Z', source: 'card' as const, client: 'dashboard' as const }
    const client = fakeApi({ runGet: vi.fn(async (id: string) => run({ id, ...enhanced, auto_allow: auto })) })
    // Restoring the rule publishes only a workspace note, naming no session.
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, run_id: '', type: 'workspace.timeline', payload: { kind: 'note', message: 'workspace settings: steer_others set to default' } }), client)
    expect(vi.mocked(client.runGet).mock.calls.map(([id]) => id).sort()).toEqual(['run_extra', 'run_here'])
    expect(store.getState().runs.run_here.auto_allow).toEqual(auto)
    // The workspace is read again too: its steer_others decides who may steer.
    expect(client.workspaceListFull).toHaveBeenCalled()
    expect(store.getState().runs.run_done.auto_allow).toBeUndefined()

    vi.mocked(client.runGet).mockClear()
    await applyEvent(store, statusEvent({ id: 'evt_8', seq: 8, run_id: '', type: 'workspace.access', payload: { workspace_id: workspace.id, member_id: alice.id, action: 'granted' } }), client)
    expect(vi.mocked(client.runGet).mock.calls.map(([id]) => id).sort()).toEqual(['run_extra', 'run_here'])
  })
  it('reads the workspace again on a questions note, as a CLI change publishes only that', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().upsertWorkspace({ ...workspace, questions: true })
    const client = fakeApi({ workspaceListFull: vi.fn(async () => [{ ...workspace, questions: false }]) })
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, run_id: '', type: 'workspace.timeline', payload: { kind: 'note', message: 'workspace settings: questions set to off' } }), client)
    expect(store.getState().workspaces[workspace.id].questions).toBe(false)
    expect(client.runGet).not.toHaveBeenCalled()
  })
  it('reads the workspace again on a branch prefix note, as a CLI change publishes only that', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().upsertWorkspace({ ...workspace, branch_prefix: 'cloudfield/' })
    const client = fakeApi({ workspaceListFull: vi.fn(async () => [{ ...workspace, branch_prefix: 'team/' }]) })
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, run_id: '', type: 'workspace.timeline', payload: { kind: 'note', message: 'workspace settings: branch_prefix set to "team/"' } }), client)
    expect(store.getState().workspaces[workspace.id].branch_prefix).toBe('team/')
    expect(client.runGet).not.toHaveBeenCalled()
  })
  it('reads the workspace again on a knowledge note, so the Knowledge page follows the switch', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().upsertWorkspace({ ...workspace, knowledge: true })
    const client = fakeApi({ workspaceListFull: vi.fn(async () => [{ ...workspace }]) })
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, run_id: '', type: 'workspace.timeline', payload: { kind: 'note', message: 'workspace settings: knowledge set to off' } }), client)
    expect(store.getState().workspaces[workspace.id].knowledge).toBeUndefined()
  })
  it('hides the knowledge switch and asks for a repair when the read after a knowledge note fails', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().upsertWorkspace({ ...workspace, knowledge: true })
    const client = fakeApi({ workspaceListFull: vi.fn(async () => { throw new Error('server unreachable') }) })
    const applied = await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, run_id: '', type: 'workspace.timeline', payload: { kind: 'note', message: 'workspace settings: knowledge set to off' } }), client)
    expect(applied).toBe(false)
    expect(store.getState().workspaces[workspace.id].knowledge).toBeFalsy()
  })
  it('counts a knowledge switch note for its workspace, so the Context section reads again', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, run_id: '', type: 'workspace.timeline', payload: { kind: 'note', message: 'workspace settings: knowledge set to off' } }), fakeApi())
    expect(store.getState().knowledgeChanges[workspace.id]).toBe(1)
  })
  it('counts a session\'s context pack note for its workspace, so the Context section reads again', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, type: 'workspace.timeline', payload: { kind: 'note', message: 'context pack v2 recorded at open' } }), fakeApi())
    expect(store.getState().knowledgeChanges[workspace.id]).toBe(1)
  })
  it('counts each session deletion and access change, so every Context section reads again', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, type: 'run.deleted', payload: {} }), fakeApi())
    expect(store.getState()).toMatchObject({ reachChanges: 1, accessChanges: 0 })
    for (const [seq, type] of [[8, 'workspace.access'], [9, 'member.access']] as const) {
      await applyEvent(store, statusEvent({ id: `evt_${seq}`, seq, run_id: '', type, payload: { workspace_id: workspace.id, member_id: alice.id, action: 'revoked' } }), fakeApi())
    }
    expect(store.getState()).toMatchObject({ reachChanges: 3, accessChanges: 2 })
  })
  it('drops the workspace read a steer-others note started when the signed-in member changed meanwhile', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const before = store.getState().workspaces
    const client = fakeApi({
      workspaceListFull: vi.fn(async () => {
        store.setState({ identityKey: 'someone-else' })
        return [{ ...workspace, steer_others: 'admins_only' }]
      }),
    })
    await applyEvent(store, statusEvent({ id: 'evt_7', seq: 7, run_id: '', type: 'workspace.timeline', payload: { kind: 'note', message: 'workspace settings: steer_others set to admins_only' } }), client)
    expect(store.getState().workspaces).toBe(before)
  })
  it('keeps the Always allow state read at a status change when an older snapshot lands after it', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().setInfo({ ...store.getState().info!, features: ['auto-allow'] })
    store.getState().upsertRun(run({ status: 'provisioning' }))
    const auto = { from: 'member' as const, set_by: alice.id, set_at: '2026-11-29T10:00:00Z', source: 'settings' as const, client: 'dashboard' as const }
    const client = fakeApi({ runGet: vi.fn(async () => run({ status: 'provisioning', auto_allow: auto })) })
    await applyEvent(store, statusEvent({ id: 'evt_8', seq: 8, payload: { from: 'provisioning', to: 'running', status_seq: 5 } }), client)
    // A read that started while the session was provisioning.
    store.getState().upsertRun(run({ status: 'provisioning', status_seq: 4 }))
    expect(store.getState().runs.run_1.status).toBe('running')
    expect(store.getState().runs.run_1.auto_allow).toEqual(auto)
  })
  it('reads a session\'s Always allow again when it starts or stops running, which run.status does not carry', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().setInfo({ ...store.getState().info!, features: ['auto-allow'] })
    store.getState().upsertRun(run({ status: 'provisioning' }))
    const auto = { from: 'member' as const, set_by: alice.id, set_at: '2026-11-29T10:00:00Z', source: 'settings' as const, client: 'dashboard' as const }
    const client = fakeApi({ runGet: vi.fn(async () => run({ status: 'provisioning', auto_allow: auto })) })
    await applyEvent(store, statusEvent({ id: 'evt_8', seq: 8, payload: { from: 'provisioning', to: 'running' } }), client)
    expect(store.getState().runs.run_1.status).toBe('running')
    expect(store.getState().runs.run_1.auto_allow).toEqual(auto)
    client.runGet = vi.fn(async () => run({ status: 'completed' }))
    await applyEvent(store, statusEvent({ id: 'evt_9', seq: 9, payload: { from: 'running', to: 'completed' } }), client)
    expect(store.getState().runs.run_1.auto_allow).toBeUndefined()
    // A choice the server ended because its member could no longer steer arrives as the session's own off, with who lost it.
    client.runGet = vi.fn(async () => run({ auto_allow_off: 'session', auto_allow_lost_by: bob.id }))
    await applyEvent(store, statusEvent({ id: 'evt_10', seq: 10, payload: { from: 'completed', to: 'running' } }), client)
    expect(store.getState().runs.run_1).toMatchObject({ auto_allow_off: 'session', auto_allow_lost_by: bob.id })
  })
  it('refreshes an unopened run count for question and reply events', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    expect(store.getState().roomMessages.run_1).toBeUndefined()

    const client = fakeApi({
      runGet: vi
        .fn()
        .mockResolvedValueOnce(run({ unanswered_questions: 1 }))
        .mockResolvedValueOnce(run({ unanswered_questions: 0 })),
    })
    const roomEvent = (seq: number, kind: 'question' | 'reply'): Event => ({
      id: `room-${seq}`,
      seq,
      time: '2026-08-14T11:00:00Z',
      workspace_id: workspace.id,
      run_id: 'run_1',
      actor_id: alice.id,
      type: 'workspace.room_message',
      payload: { kind },
    })

    await applyEvent(store, roomEvent(8, 'question'), client)
    expect(store.getState().runs.run_1.unanswered_questions).toBe(1)
    expect(store.getState().roomMessages.run_1).toBeUndefined()

    await applyEvent(store, roomEvent(9, 'reply'), client)
    expect(store.getState().runs.run_1.unanswered_questions).toBe(0)
    expect(store.getState().roomMessages.run_1).toBeUndefined()
    expect(client.runGet).toHaveBeenCalledTimes(2)
  })

  it('skips the room re-list for a message the author already stored', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().initializeRoomPagination('run_1')
    store.getState().setRoomPage('run_1', [roomMessage({ id: 'mine', kind: 'question' })])
    const client = fakeApi({
      runGet: vi.fn(async () => run({ unanswered_questions: 1 })),
      runRoomList: vi.fn(),
    })
    const event: Event = {
      id: 'room-own-post',
      seq: 8,
      time: '2026-08-14T11:00:00Z',
      workspace_id: workspace.id,
      run_id: 'run_1',
      actor_id: alice.id,
      type: 'workspace.room_message',
      payload: { message_id: 'mine', kind: 'question', state: 'sent' },
    }

    expect(await applyEvent(store, event, client)).toBe(true)
    expect(client.runRoomList).not.toHaveBeenCalled()
    expect(store.getState().runs.run_1.unanswered_questions).toBe(1)
    expect(store.getState().lastSeq).toBe(8)
  })

  it('keeps a question event unresolved when its attention refresh fails', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const client = fakeApi({
      runGet: vi.fn(async () => {
        throw new Error('session snapshot unavailable')
      }),
    })
    const event: Event = {
      id: 'room-refresh-failed',
      seq: 8,
      time: '2026-08-14T11:00:00Z',
      workspace_id: workspace.id,
      run_id: 'run_1',
      actor_id: alice.id,
      type: 'workspace.room_message',
      payload: { kind: 'question' },
    }

    expect(await applyEvent(store, event, client)).toBe(false)
    expect(store.getState().lastSeq).toBe(0)
  })

  it('walks disconnected room pages back to the cached boundary before merging', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const message = (index: number) => roomMessage({
      id: `message-${String(index).padStart(3, '0')}`,
      body: `message ${index}`,
      created_at: new Date(Date.UTC(2026, 7, 14, 10, 0, index)).toISOString(),
    })
    const cached = Array.from({ length: 100 }, (_, index) => message(index))
    const arrivals = Array.from({ length: 150 }, (_, index) => message(index + 100))
    store.getState().initializeRoomPagination('run_1')
    store.getState().setRoomPage('run_1', cached)

    const list = vi.fn()
      .mockResolvedValueOnce({ messages: arrivals.slice(50), next_before: 'gap-cursor-1' })
      .mockResolvedValueOnce({ messages: arrivals.slice(0, 100), next_before: 'gap-cursor-2' })
      .mockResolvedValueOnce({ messages: cached })
    const client = fakeApi({ runRoomList: list })
    const event: Event = {
      id: 'room-gap',
      seq: 8,
      time: '2026-08-14T11:00:00Z',
      workspace_id: workspace.id,
      run_id: 'run_1',
      actor_id: alice.id,
      type: 'workspace.room_message',
      payload: {},
    }

    expect(await applyEvent(store, event, client)).toBe(true)
    expect(list.mock.calls.map(([params]) => params.before)).toEqual([
      undefined,
      'gap-cursor-1',
      'gap-cursor-2',
    ])
    expect(store.getState().roomMessages.run_1.map((item) => item.id)).toEqual(
      cached.concat(arrivals).map((item) => item.id),
    )
  })

  it('stops the room re-list at the oldest saved message when a sending note is older', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const saved = roomMessage({ id: 'saved' })
    store.getState().initializeRoomPagination('run_1')
    store.getState().setRoomPage('run_1', [saved], 'older-cursor')
    store.getState().upsertRoomMessage(roomMessage({ id: 'key_1', idempotency_key: 'key_1', created_at: '2026-08-14T09:00:00Z' }))
    const list = vi.fn()
      .mockResolvedValueOnce({ messages: [saved, roomMessage({ id: 'new', created_at: '2026-08-14T11:00:00Z' })], next_before: 'older-cursor' })
      .mockResolvedValueOnce({ messages: [] })
    const client = fakeApi({ runRoomList: list })
    const event: Event = {
      id: 'room-provisional',
      seq: 8,
      time: '2026-08-14T11:00:00Z',
      workspace_id: workspace.id,
      run_id: 'run_1',
      actor_id: alice.id,
      type: 'workspace.room_message',
      payload: {},
    }

    expect(await applyEvent(store, event, client)).toBe(true)
    expect(list).toHaveBeenCalledTimes(1)
  })

  it('paginates to an old room message before applying a mutable receipt update', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const message = (index: number) => roomMessage({
      id: `message-${String(index).padStart(3, '0')}`,
      body: `message ${index}`,
      created_at: new Date(Date.UTC(2026, 7, 14, 10, 0, index)).toISOString(),
    })
    const cached = Array.from({ length: 200 }, (_, index) => message(index))
    store.getState().initializeRoomPagination('run_1')
    store.getState().setRoomPage('run_1', cached, 'cached-cursor')
    const target = cached[50]
    const updatedTarget = { ...target, state: 'uncertain' as const, updated_at: '2026-08-14T11:00:00Z' }
    const list = vi.fn()
      .mockResolvedValueOnce({ messages: cached.slice(100), next_before: 'old-cursor' })
      .mockResolvedValueOnce({
        messages: [...cached.slice(0, 50), updatedTarget, ...cached.slice(51, 100)],
        next_before: 'oldest-cursor',
      })
    const client = fakeApi({ runRoomList: list })
    const event: Event = {
      id: 'room-old-receipt',
      seq: 8,
      time: '2026-08-14T11:00:00Z',
      workspace_id: workspace.id,
      run_id: 'run_1',
      actor_id: alice.id,
      type: 'workspace.room_message',
      payload: { message_id: target.id },
    }

    expect(await applyEvent(store, event, client)).toBe(true)
    expect(list.mock.calls.map(([params]) => params.before)).toEqual([undefined, 'old-cursor'])
    expect(store.getState().roomMessages.run_1.find((item) => item.id === target.id)).toMatchObject({
      state: 'uncertain',
      updated_at: '2026-08-14T11:00:00Z',
    })
  })

  it('walks every missed evidence page through the cached boundary', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const packet = (index: number) => evidencePacket({
      id: `packet-${String(index).padStart(3, '0')}`,
      captured_at: new Date(Date.UTC(2026, 7, 14, 10, 0, index)).toISOString(),
      created_at: new Date(Date.UTC(2026, 7, 14, 10, 0, index)).toISOString(),
      updated_at: new Date(Date.UTC(2026, 7, 14, 10, 0, index)).toISOString(),
    })
    const cached = Array.from({ length: 100 }, (_, index) => packet(index))
    const arrivals = Array.from({ length: 150 }, (_, index) => packet(index + 100))
    store.getState().initializeEvidencePagination('run_1')
    store.getState().setEvidencePage('run_1', cached, 'cached-evidence-cursor')

    const list = vi.fn()
      .mockResolvedValueOnce({ packets: arrivals.slice(50), next_before: 'evidence-gap-1' })
      .mockResolvedValueOnce({ packets: arrivals.slice(0, 100), next_before: 'evidence-gap-2' })
      .mockResolvedValueOnce({ packets: cached })
    const client = fakeApi({ runEvidenceList: list })
    const event: Event = {
      id: 'evidence-gap',
      seq: 8,
      time: '2026-08-14T11:00:00Z',
      workspace_id: workspace.id,
      run_id: 'run_1',
      actor_id: '',
      type: 'workspace.evidence_packet',
      payload: { packet_id: arrivals[149].id },
    }

    expect(await applyEvent(store, event, client)).toBe(true)
    expect(list.mock.calls.map(([params]) => params.before)).toEqual([
      undefined,
      'evidence-gap-1',
      'evidence-gap-2',
    ])
    expect(store.getState().evidencePackets.run_1).toHaveLength(250)
    expect(store.getState().evidenceNextBefore.run_1).toBeUndefined()
    expect(store.getState().evidencePagination.run_1).toEqual({ initialized: true, exhausted: true })
  })

  it('resets the cursor and asks for a fresh snapshot when the log restarts', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ seq: 9 }), fakeApi())

    // A sequence below the cursor means the server's event log restarted
    // (fresh or restored data dir); replaying our cursor would drop every
    // event forever.
    expect(await applyEvent(store, statusEvent({ seq: 3 }), fakeApi())).toBe(false)

    expect(store.getState().lastSeq).toBe(0)
  })

  it('re-fetches the member list when an event names an actor it does not know', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ memberList: vi.fn(async () => ({ members: [alice] })) }))
    expect(store.getState().members[bob.id]).toBeUndefined()

    await applyEvent(store, statusEvent({ actor_id: bob.id }), fakeApi())

    expect(store.getState().members[bob.id]).toBeDefined()
  })

  it('re-fetches the workspace list when an event names one it does not know', async () => {
    const store = createRootStore()
    const workspaceListFull = vi
      .fn()
      .mockResolvedValueOnce([])
      .mockResolvedValue([workspace])
    const client = fakeApi({ workspaceListFull })
    await hydrate(store, client)
    expect(store.getState().workspaces[workspace.id]).toBeUndefined()

    await applyEvent(store, statusEvent(), client)

    expect(store.getState().workspaces[workspace.id]).toBeDefined()
  })

  it('removes a remotely deleted workspace and leaves its open run', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().navigate('run', { runId: 'run_1', view: 'terminal' })
    const applied = await applyEvent(store, statusEvent({
      type: 'workspace.deleted', run_id: '', payload: {},
    }), fakeApi({
      workspaceListFull: vi.fn(async () => [otherWorkspace]),
    }))
    expect(applied).toBe(true)
    expect(store.getState().workspaces[workspace.id]).toBeUndefined()
    expect(store.getState().runs.run_1).toBeUndefined()
    expect(store.getState().activeWorkspace).toBe(otherWorkspace.id)
    expect(store.getState().route).toEqual({ name: 'board', params: {} })
  })

  it('does not restore a deleted workspace from an unknown-workspace refresh already in flight', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({
      workspaceListFull: vi.fn(async () => [workspace]),
    }))
    const snapshot = Promise.withResolvers<typeof workspace[]>()
    const pending = applyEvent(store, statusEvent({
      type: 'run.deleted', workspace_id: otherWorkspace.id,
      run_id: 'run_missing', seq: 4, payload: {},
    }), fakeApi({
      workspaceListFull: vi.fn(() => snapshot.promise),
    }))
    await applyEvent(store, statusEvent({
      type: 'workspace.deleted', run_id: '', payload: {},
    }), fakeApi({ workspaceListFull: vi.fn(async () => [otherWorkspace]) }))
    snapshot.resolve([workspace, otherWorkspace])
    expect(await pending).toBe(true)
    expect(store.getState().workspaces).toEqual({ [otherWorkspace.id]: otherWorkspace })
    expect(store.getState().activeWorkspace).toBe(otherWorkspace.id)
    expect(store.getState().runs.run_1).toBeUndefined()
  })

  it('keeps a deletion authoritative when its reconciliation fails', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({
      workspaceListFull: vi.fn(async () => [workspace]),
    }))
    store.getState().navigate('workspace', { workspaceId: workspace.id })
    const applied = await applyEvent(store, statusEvent({
      type: 'workspace.deleted', run_id: '', payload: {},
    }), fakeApi({
      workspaceListFull: vi.fn(async () => { throw new ApiError(503, 'server unreachable') }),
    }))
    expect(applied).toBe(false)
    expect(store.getState().unreachable).toBe('server')
    expect(store.getState().workspaces).toEqual({})
    expect(store.getState().activeWorkspace).toBe('')
    expect(store.getState().route).toEqual({ name: 'workspaces', params: {} })
    expect(store.getState().runs.run_1).toBeUndefined()
    expect(store.getState().lastSeq).toBe(0)

    store.getState().upsertWorkspace(workspace)
    expect(store.getState().workspaces).toEqual({})
  })

  it('reads a renamed member back, including the viewer', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const self = store.getState().info!.member
    const renamed = { ...self, display_name: 'Renamed' }
    const client = fakeApi({ memberList: vi.fn(async () => ({ members: [renamed, bob] })) })
    await applyEvent(store, statusEvent({
      run_id: '', type: 'member.changed', actor_id: self.id, payload: { member_id: self.id, display_name: 'Renamed' },
    }), client)

    expect(store.getState().members[self.id].display_name).toBe('Renamed')
    expect(store.getState().info?.member.display_name).toBe('Renamed')
  })

  it("takes a workspace's new icon from workspace.icon.changed, and drops it when the event carries none", async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    await applyEvent(store, statusEvent({ run_id: '', type: 'workspace.icon.changed', payload: { icon: '0123456789ab' } }), fakeApi())
    expect(store.getState().workspaces[workspace.id].icon).toBe('0123456789ab')
    expect(store.getState().workspaces[workspace.id].name).toBe(workspace.name)

    await applyEvent(store, statusEvent({ id: 'evt_2', seq: 6, run_id: '', type: 'workspace.icon.changed', payload: {} }), fakeApi())
    expect(store.getState().workspaces[workspace.id].icon).toBeUndefined()
  })

  it('maps a merged-away member to the survivor on a member.merged event', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const client = fakeApi({ memberList: vi.fn(async () => ({ members: [alice, vera], merged_into: { [bob.id]: vera.id } })) })
    await applyEvent(store, statusEvent({
      run_id: '', workspace_id: 'server', type: 'member.merged', actor_id: vera.id,
      payload: { merge_id: 'merge_1', survivor_id: vera.id, absorbed_id: bob.id },
    }), client)

    expect(memberName(store.getState(), bob.id)).toBe('Vera (merged)')
    expect(client.runList).toHaveBeenCalled()
  })

  it('drops the member.merged snapshot of a connection that was replaced', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const lifecycle = new AbortController()
    lifecycle.abort()
    const client = fakeApi({ serverInfo: vi.fn(async () => ({ ...serverInfoFixture, member: bob })) })
    await applyEvent(store, statusEvent({
      run_id: '', workspace_id: 'server', type: 'member.merged', actor_id: bob.id,
      payload: { merge_id: 'merge_1', survivor_id: bob.id, absorbed_id: alice.id },
    }), client, lifecycle.signal)

    expect(store.getState().info?.member.id).toBe(alice.id)
  })

  it('keeps a merge when an older member list lands after it', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().setMemberList({ members: [alice], merged_into: { [bob.id]: alice.id } })
    store.getState().setMemberList({ members: [alice, bob] })

    expect(store.getState().members[bob.id]).toBeUndefined()
    expect(memberName(store.getState(), bob.id)).toBe('Alice (merged)')
  })

  it('takes a fresh snapshot when the viewer was merged away', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ serverInfo: vi.fn(async () => ({ ...serverInfoFixture, member: bob })) }))
    const client = fakeApi({ memberList: vi.fn(async () => ({ members: [alice], merged_into: { [bob.id]: alice.id } })) })
    await applyEvent(store, statusEvent({
      run_id: '', workspace_id: 'server', type: 'member.merged', actor_id: alice.id,
      payload: { merge_id: 'merge_1', survivor_id: alice.id, absorbed_id: bob.id },
    }), client)

    expect(store.getState().info?.member.id).toBe(alice.id)
  })

  describe('merge proposals', () => {
    const proposal = (id: string) => ({ id, minted_id: alice.id, proposer_id: bob.id, keep_settings_of: bob.id, plan_digest: 'd', expires_at: '2026-10-14T00:10:00Z' })
    const held = () => {
      let answer!: (proposals: ReturnType<typeof proposal>[]) => void
      return { promise: new Promise<ReturnType<typeof proposal>[]>((resolve) => { answer = resolve }), answer: (p: ReturnType<typeof proposal>[]) => answer(p) }
    }

    it('lands only the latest read', async () => {
      const store = createRootStore()
      await hydrate(store, fakeApi())
      const older = held()
      const first = loadMergeProposals(store, fakeApi({ memberMergePending: vi.fn(() => older.promise) }))
      await loadMergeProposals(store, fakeApi({ memberMergePending: vi.fn(async () => [proposal('prop_new')]) }))
      older.answer([])
      await first
      expect(store.getState().mergeProposals.map((p) => p.id)).toEqual(['prop_new'])
    })

    it('keeps a cancelled proposal out of a read sent before the cancel', async () => {
      const store = createRootStore()
      await hydrate(store, fakeApi({ memberMergePending: vi.fn(async () => [proposal('prop_1')]) }))
      const before = held()
      const read = loadMergeProposals(store, fakeApi({ memberMergePending: vi.fn(() => before.promise) }))
      dropMergeProposal(store, 'prop_1')
      before.answer([proposal('prop_1')])
      await read
      expect(store.getState().mergeProposals).toEqual([])
    })

    it('keeps a proposal just made when the read after it fails', async () => {
      const store = createRootStore()
      await hydrate(store, fakeApi())
      addMergeProposal(store, proposal('prop_mine'))
      await loadMergeProposals(store, fakeApi({ memberMergePending: vi.fn(async () => Promise.reject(new Error('member.merge.pending: server unreachable'))) }))
      expect(store.getState().mergeProposals.map((p) => p.id)).toEqual(['prop_mine'])
    })

    it('keeps the proposals shown and records a failed read', async () => {
      const store = createRootStore()
      await hydrate(store, fakeApi({ memberMergePending: vi.fn(async () => [proposal('prop_1')]) }))
      await loadMergeProposals(store, fakeApi({ memberMergePending: vi.fn(async () => Promise.reject(new Error('member.merge.pending: server unreachable'))) }))
      expect(store.getState().mergeProposals.map((p) => p.id)).toEqual(['prop_1'])
      expect(store.getState().mergeProposalsError).toBe('member.merge.pending: server unreachable')
    })
  })

  it('re-reads the workspaces when the viewer loses one', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const workspaceListFull = vi.fn(async () => [otherWorkspace])
    const applied = await applyEvent(store, statusEvent({
      run_id: '', workspace_id: 'server', type: 'member.access',
      payload: { workspace_id: workspace.id, member_id: alice.id, action: 'revoked' },
    }), fakeApi({ workspaceListFull }))

    expect(applied).toBe(true)
    expect(workspaceListFull).toHaveBeenCalledTimes(1)
    expect(store.getState().workspaces[workspace.id]).toBeUndefined()
  })

  it('reloads the viewer role and members when a member.access notice arrives', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const info = { ...serverInfoFixture, member: { ...serverInfoFixture.member, role: 'admin' as const } }
    const memberList = vi.fn(async () => ({ members: [{ ...alice, role: 'admin' as const }] }))
    await applyEvent(store, statusEvent({
      run_id: '', workspace_id: 'server', type: 'member.access',
      payload: { workspace_id: '', member_id: serverInfoFixture.member.id, action: 'granted' },
    }), fakeApi({ serverInfo: vi.fn(async () => info), workspaceListFull: vi.fn(async () => [{ ...workspace, role: 'admin' as const }]), memberList }))

    expect(store.getState().info?.member.role).toBe('admin')
    expect(store.getState().workspaces[workspace.id]?.role).toBe('admin')
    expect(memberList).toHaveBeenCalled()
  })

  it('keeps the cursor when a pending member refresh is superseded', async () => {
    for (const stop of ['identity', 'abort', 'disconnect', 'role']) {
      const store = createRootStore()
      await hydrate(store, fakeApi())
      const before = store.getState().info!
      const cursor = store.getState().lastSeq
      const controller = new AbortController()
      let release: (v: unknown) => void = () => {}
      const runList = vi.fn(() => new Promise<{ runs: never[] }>((resolve) => { release = resolve as (v: unknown) => void }))
      const applied = applyEvent(store, statusEvent({
        run_id: '', workspace_id: 'server', type: 'member.access',
        payload: { workspace_id: '', member_id: serverInfoFixture.member.id, action: 'granted' },
      }), fakeApi({ runList, serverInfo: vi.fn(async () => serverInfoFixture) }), controller.signal)
      await vi.waitFor(() => expect(runList).toHaveBeenCalled())
      if (stop === 'identity') store.setState({ identityKey: 'someone-else' })
      else if (stop === 'disconnect') store.getState().setConnection('reconnecting')
      else if (stop === 'role') store.getState().setInfo({ ...before, member: { ...before.member, role: before.member.role === 'admin' ? 'viewer' : 'admin' } })
      else controller.abort()
      const current = store.getState().info
      release({ runs: [] })
      expect(await applied).toBe(false)
      expect(store.getState().lastSeq).toBe(cursor)
      expect(store.getState().info).toBe(current)
    }
  })

  it('re-reads the members on a workspace access change', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const memberList = vi.fn(async () => ({ members: [alice, bob] }))
    await applyEvent(store, statusEvent({
      run_id: '', type: 'workspace.access',
      payload: { workspace_id: workspace.id, member_id: bob.id, action: 'granted' },
    }), fakeApi({ memberList }))

    expect(memberList).toHaveBeenCalledTimes(1)
  })

  it('records a failed members re-read on an access change instead of ignoring it', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const memberList = vi.fn(async () => Promise.reject(new ApiError(503, 'member.list: server unreachable: dial tcp 10.0.0.5:22: connect: connection refused')))
    const applied = await applyEvent(store, statusEvent({
      run_id: '', type: 'workspace.access',
      payload: { workspace_id: workspace.id, member_id: bob.id, action: 'granted' },
    }), fakeApi({ memberList }))

    expect(applied).toBe(false)
    expect(store.getState().unreachable).toBe('server')
  })

  it('brings back the sessions of a workspace the viewer regains', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ workspaceListFull: vi.fn(async () => [otherWorkspace]), runList: vi.fn(async () => ({ runs: [] })) }))
    const regained = run({ id: 'run_back', workspace_id: workspace.id })
    const runList = vi.fn(async () => ({ runs: [regained] }))
    await applyEvent(store, statusEvent({
      run_id: '', workspace_id: 'server', type: 'member.access',
      payload: { workspace_id: workspace.id, member_id: alice.id, action: 'granted' },
    }), fakeApi({ workspaceListFull: vi.fn(async () => [workspace, otherWorkspace]), runList }))

    expect(runList).toHaveBeenCalledTimes(1)
    expect(store.getState().runs[regained.id]).toBeTruthy()
  })

  it('re-reads the devices on a device event', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const client = fakeApi({ memberDeviceList: vi.fn(async () => [signedInDevice()]) })
    await applyEvent(store, statusEvent({
      run_id: '', type: 'member.device', payload: { device_id: 'dev_1', status: 'pending', invitation_id: 'inv_1' },
    }), client)

    await vi.waitFor(() => expect(store.getState().devices).toEqual([signedInDevice()]))
  })

  it('drops the previous viewer devices when the new viewer read fails', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ memberDeviceList: vi.fn(async () => [signedInDevice()]) }))
    expect(store.getState().devices).toEqual([signedInDevice()])

    store.getState().setIdentityKey('server:bob')
    let fail!: (err: Error) => void
    const read = loadDevices(store, fakeApi({
      memberDeviceList: vi.fn(() => new Promise<never>((_, reject) => { fail = reject })),
    }))
    expect(store.getState().devices).toEqual([])

    fail(new Error('member.device.list: server unreachable'))
    await expect(read).rejects.toThrow('server unreachable')
    expect(store.getState().devices).toEqual([])
  })

  it('keeps a pending member change over the list a member.changed event reads', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().patchMember(bob.id, { color: '#911eb4' })
    const client = fakeApi({ memberList: vi.fn(async () => ({ members: [alice, { ...bob, display_name: 'Robert' }] })) })
    await applyEvent(store, statusEvent({
      run_id: '', type: 'member.changed', actor_id: bob.id, payload: { member_id: bob.id, display_name: 'Robert' },
    }), client)

    expect(store.getState().members[bob.id].color).toBe('#911eb4')
  })

  it('follows a server update and never moves it backwards', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    const updateEvent = (over: Partial<Event> = {}): Event => ({
      id: 'evt_srv',
      seq: 6,
      time: '2026-08-14T11:00:00Z',
      workspace_id: workspace.id,
      run_id: '',
      actor_id: alice.id,
      type: 'server.update',
      payload: { phase: 'applying', version: 'v1.3.0', actor_id: alice.id },
      ...over,
    })

    expect(await applyEvent(store, updateEvent(), fakeApi())).toBe(true)
    expect(store.getState().serverUpdateProgress).toMatchObject({
      phase: 'applying',
      version: 'v1.3.0',
    })

    await applyEvent(
      store,
      updateEvent({
        seq: 7,
        payload: { phase: 'restarting', version: 'v1.3.0' },
      }),
      fakeApi(),
    )
    expect(store.getState().serverUpdateProgress?.phase).toBe('restarting')

    // The same phase is published once per workspace, and the RPC result
    // races the first of them: a late "applying" must not undo the frame
    // that says the server is already on its way down.
    await applyEvent(
      store,
      updateEvent({ seq: 8, payload: { phase: 'applying', version: 'v1.3.0' } }),
      fakeApi(),
    )
    expect(store.getState().serverUpdateProgress?.phase).toBe('restarting')

    // A failure always wins: it is the end of that update.
    await applyEvent(
      store,
      updateEvent({
        seq: 9,
        payload: { phase: 'failed', version: 'v1.3.0', detail: 'checksum mismatch' },
      }),
      fakeApi(),
    )
    expect(store.getState().serverUpdateProgress).toMatchObject({
      phase: 'failed',
      detail: 'checksum mismatch',
    })
  })


})
describe('connect', () => {
  beforeEach(() => {
    StubSocket.install()
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  /** Opens the newest socket and acknowledges the subscription on it. */
  async function subscribe() {
    await vi.waitFor(() => expect(StubSocket.opened.length).toBeGreaterThan(0))
    const socket = StubSocket.last()
    socket.onopen?.()
    socket.onmessage?.({ data: JSON.stringify({ ok: true }) })
    return socket
  }

  function deliver(socket: StubSocket, ev: Event) {
    socket.onmessage?.({ data: JSON.stringify(ev) })
  }

  it.each([false, true])('refreshes the destination on replay with a prior refusal of %s', async (refused) => {
    const store = createRootStore()
    const info = { ...serverInfoFixture, dictation_server_id: 'one', features: ['draft-previews', 'dictation'] }
    const caps = { gateway: 'local', dictation_binding: true, methods: ['*'], ws: ['events'] }
    const client = fakeApi({
      serverInfo: vi.fn(async () => info),
      capabilities: vi.fn(async () => caps),
    })
    const stop = connect(store, client)
    async function reopen() {
      const count = StubSocket.opened.length
      const transitions: string[] = []
      const unsubscribe = store.subscribe((state) => {
        if (!state.dictationReady) transitions.push(state.connection)
      })
      try {
        StubSocket.last().onclose?.({ code: 1006 })
      } finally {
        unsubscribe()
      }
      expect(transitions).not.toContain('live')
      expect(store.getState().dictationReady).toBeNull()
      await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(count + 1), { timeout: 3000 })
      StubSocket.last().onopen?.()
    }
    try {
      await subscribe()
      await vi.waitFor(() => expect(store.getState().dictationReady?.server).toBe('one'))
      store.getState().noteSeq(7)
      await reopen()
      if (refused) {
        StubSocket.last().onmessage?.({ data: JSON.stringify({
          ok: false, code: -32004, error: 'network unreachable',
        }) })
        expect(store.getState().dictationReady).toBeNull()
        await reopen()
      }
      const pending = Promise.withResolvers<GatewayCapabilities>()
      vi.mocked(client.capabilities).mockReturnValueOnce(pending.promise)
      vi.mocked(client.serverInfo).mockResolvedValueOnce({
        ...info, dictation_server_id: 'two', dictation_terms_version: 2, features: ['dictation.deepgram.versioned'],
      })
      StubSocket.last().onmessage?.({ data: JSON.stringify({ ok: true }) })
      expect(client.serverInfo).toHaveBeenCalledTimes(2)
      expect(store.getState().dictationReady).toBeNull()
      store.getState().setInfo({ ...info, diskError: 'pending', member: { ...info.member, display_name: 'New' } })
      pending.resolve({ ...caps })
      await vi.waitFor(() => expect(store.getState().dictationReady?.server).toBe('two'))
      expect(store.getState().info?.features).toEqual(['draft-previews', 'dictation.deepgram.versioned'])
      expect(store.getState().info?.dictation_terms_version).toBe(2)
      expect(store.getState().info).toMatchObject({ diskError: 'pending', member: { display_name: 'New' } })
      expect(store.getState().lastSeq).toBe(7)
      expect(client.workspaceListFull).toHaveBeenCalledTimes(1)
    } finally {
      stop()
    }
  })

  it('refreshes Always allow when the agent opens without bypass and when its ACP mode changes', async () => {
    const store = createRootStore()
    const active = run({ mode: 'acp', acp: true, auto_allow: { from: 'member', source: 'default' } })
    const asking = run({ mode: 'acp', acp: true })
    const runGet = vi.fn().mockResolvedValueOnce(asking).mockResolvedValueOnce(active).mockResolvedValueOnce(asking)
    const stop = connect(store, fakeApi({
      serverInfo: async () => ({ ...serverInfoFixture, features: ['auto-allow', 'permission-prompt-defaults'] }),
      runList: async () => ({ runs: [active] }),
      runGet,
    }))
    try {
      await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
      const s = store.getState()
      s.acpAck(active.id, { ok: true, seq: 0, epoch: 0, replay: 0, live: true, has_control: false, state: state({ mode: 'default' }) })
      s.acpStream(active.id, 'live')
      await vi.waitFor(() => expect(store.getState().runs.run_1.auto_allow).toBeUndefined())
      s.acpFrames(active.id, [{ item: item('mode_change', 1, { mode: 'bypassPermissions' }) }])
      await vi.waitFor(() => expect(store.getState().runs.run_1.auto_allow).toEqual(active.auto_allow))
      s.acpFrames(active.id, [{ item: item('turn_start', 1) }])
      s.acpFrames(active.id, [{ item: item('mode_change', 1, { mode: 'default' }) }])
      await vi.waitFor(() => expect(store.getState().runs.run_1.auto_allow).toBeUndefined())
      expect(runGet).toHaveBeenCalledTimes(3)
    } finally {
      stop()
    }
  })

  it('applies queued input closure after an older hydration snapshot', async () => {
    const store = createRootStore()
    const listed = Promise.withResolvers<{ runs: Run[] }>()
    const runList = vi.fn(() => listed.promise)
    const stop = connect(store, fakeApi({ runList }))
    try {
      const socket = await subscribe()
      await vi.waitFor(() => expect(runList).toHaveBeenCalled())
      deliver(socket, statusEvent({ seq: 1, type: 'run.input', payload: { pending_inputs: [] } }))
      listed.resolve({ runs: [run({ pending_inputs: [{ id: 'closed', session_id: 'session-1', kind: 'question' }] })] })
      await vi.waitFor(() => expect(store.getState().lastSeq).toBe(1))
      expect(store.getState().runs.run_1.pending_inputs).toEqual([])
      expect(store.getState().runs.run_1.status).toBe('running')
    } finally {
      listed.resolve({ runs: [] })
      stop()
    }
  })

  // A load answers the newest finished sessions of every workspace together, so the one on screen may hold none of its own.
  it('reads the active workspace\'s own finished sessions after a load left them behind', async () => {
    const left = (id: string, next?: string) => runHistory({ workspace_id: id, next_before: next, finished: 1 })
    const runList = vi.fn(async (params: { workspace_id?: string; before?: string } = {}) => params.before
      ? { runs: [run({ id: 'run_old', workspace_id: params.workspace_id, status: 'merged' })], history: [left(params.workspace_id!)] }
      : { runs: [run()], history: [left(workspace.id, '9.run_x'), left(otherWorkspace.id, '9.run_x')] })
    const store = createRootStore()
    const stop = connect(store, fakeApi({ runList, workspaceListFull: vi.fn(async () => [workspace, otherWorkspace]) }))
    try {
      await subscribe()
      await vi.waitFor(() => expect(store.getState().runs.run_old?.status).toBe('merged'))
      const active = store.getState().activeWorkspace
      expect(runList).toHaveBeenCalledTimes(2)
      expect(runList).toHaveBeenLastCalledWith({ workspace_id: active, archived: false, top_level: true, ancestors: true, before: '9.run_x' })
      expect(store.getState().runsLeft[active]).toMatchObject({ read: true, before: undefined })

      const other = active === workspace.id ? otherWorkspace.id : workspace.id
      store.getState().setActiveWorkspace(other)
      await vi.waitFor(() => expect(store.getState().runsLeft[other].read).toBe(true))
      expect(runList).toHaveBeenLastCalledWith({ workspace_id: other, archived: false, top_level: true, ancestors: true, before: '9.run_x' })
    } finally {
      stop()
    }
  })

  // The owner filter is kept across reloads, and only a click on Show older reads on past other members' rows.
  it('reads one page of the active workspace on a load while an owner is chosen, however far back their sessions sit', async () => {
    const owners = [{ member_id: alice.id, finished: 499, archived: 0, failed: 0, archived_failed: 0 }, { member_id: bob.id, finished: 1, archived: 0, failed: 0, archived_failed: 0 }]
    const left = (id: string, next?: string) => runHistory({ workspace_id: id, next_before: next, finished: 500, owners })
    let pages = 0
    const runList = vi.fn(async (params: { workspace_id?: string; before?: string } = {}) => {
      if (!params.before) return { runs: [run()], history: [left(workspace.id, '9.run_x'), left(otherWorkspace.id, '9.run_x')] }
      const id = `run_b${++pages}`
      return {
        runs: [run({ id, workspace_id: params.workspace_id, status: 'merged' })],
        history: [left(params.workspace_id!, pages < 5 ? `${pages}.${id}` : undefined)],
      }
    })
    const store = createRootStore()
    store.setState({ ownerFilter: bob.id })
    const stop = connect(store, fakeApi({ runList, workspaceListFull: vi.fn(async () => [workspace, otherWorkspace]) }))
    try {
      await subscribe()
      await vi.waitFor(() => expect(store.getState().runsLeft[store.getState().activeWorkspace]?.read).toBe(true))
      expect(runList).toHaveBeenCalledTimes(2)
      expect(store.getState().runsLeft[store.getState().activeWorkspace].before).toBe('1.run_b1')
    } finally {
      stop()
    }
  })

  // A list re-read answers what the server held when it started and replaces every session, so the events behind it wait
  // for it as they do for a load: applied meanwhile, an archive would be undone and a new session dropped.
  it('holds the events that follow a list re-read until its answer is in the store', async () => {
    const history = [runHistory({ finished: 3, next_before: '9.run_x' })]
    const held = run({ id: 'run_held', status: 'merged' })
    const reread = Promise.withResolvers<RunListResult>()
    let lists = 0
    const runList = vi.fn(async (params: { ids?: string[]; before?: string } = {}) => {
      if (params.ids) return { runs: params.ids.map((id) => run({ id })) }
      if (params.before) return { runs: [], history: [{ ...history[0], next_before: undefined }] }
      return ++lists === 1 ? { runs: [run(), held], history } : reread.promise
    })
    const store = createRootStore()
    const stop = connect(store, fakeApi({ runList }))
    try {
      const socket = await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
      const snapshots = store.getState().runSnapshots

      // A burst of changes to sessions the store does not hold is one re-read.
      deliver(socket, archivedEvent({ id: 'evt_old', seq: 1, run_id: 'run_old' }))
      deliver(socket, archivedEvent({ id: 'evt_older', seq: 2, run_id: 'run_older' }))
      await vi.waitFor(() => expect(lists).toBe(2))
      deliver(socket, archivedEvent({ id: 'evt_held', seq: 3, run_id: 'run_held' }))
      deliver(socket, statusEvent({ id: 'evt_new', seq: 4, run_id: 'run_new', payload: { from: 'provisioning', to: 'running', reason: '', status_seq: 1 } }))
      await new Promise((resolve) => setTimeout(resolve, 20))
      reread.resolve({ runs: [run(), held], history })

      await vi.waitFor(() => expect(store.getState().lastSeq).toBe(4))
      await vi.waitFor(() => expect(store.getState().runSnapshots).toBeGreaterThan(snapshots))
      expect(store.getState().runs.run_held.archived_at).toBe('2026-08-14T11:03:00Z')
      expect(store.getState().runs.run_new?.status).toBe('running')
      expect(lists).toBe(2)
    } finally {
      reread.resolve({ runs: [], history })
      stop()
    }
  })

  it('loads again when a list re-read fails, so the lists do not stay stale', async () => {
    const history = [runHistory({ finished: 3 })]
    let lists = 0
    const runList = vi.fn(async () => {
      if (++lists === 2) throw new ApiError(500, 'run.list: store busy')
      return { runs: [run()], history }
    })
    const store = createRootStore()
    const stop = connect(store, fakeApi({ runList }))
    try {
      const socket = await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
      deliver(socket, archivedEvent({ id: 'evt_old', seq: 1, run_id: 'run_old' }))
      await vi.waitFor(() => expect(lists).toBe(3))
      await vi.waitFor(() => expect(store.getState().runsStale).toBe(false))
    } finally {
      stop()
    }
  })

  it('waits for the subscription acknowledgement before it hydrates', async () => {
    const client = fakeApi()
    const store = createRootStore()
    const stop = connect(store, client)

    await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(1))
    StubSocket.last().onopen?.()
    // An open socket is not a subscription: anything happening now would be
    // missed by a snapshot taken here.
    expect(client.serverInfo).not.toHaveBeenCalled()

    StubSocket.last().onmessage?.({ data: JSON.stringify({ ok: true }) })

    await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
    stop()
  })

  it('saves the last selection even when an earlier save is still pending', async () => {
    let persisted = ''
    const firstSave = Promise.withResolvers<void>()
    const client = fakeApi({
      capabilities: vi.fn(async () => ({
        gateway: 'local', methods: ['*'], ws: ['events'], local: ['workspace.selection'],
      })),
      localWorkspaceSelection: vi.fn(async (id?: string) => {
        if (id === workspace.id) await firstSave.promise
        if (id !== undefined) persisted = id
        return { workspace_id: persisted }
      }),
    })
    const store = createRootStore()
    const stop = connect(store, client)
    try {
      await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
      store.getState().setActiveWorkspace(otherWorkspace.id)
      firstSave.resolve()
      await vi.waitFor(() => expect(persisted).toBe(otherWorkspace.id))
      window.localStorage.clear()
      const reopened = createRootStore()
      await hydrate(reopened, client)
      expect(reopened.getState().activeWorkspace).toBe(otherWorkspace.id)
    } finally {
      firstSave.resolve()
      stop()
    }
  })

  it.each([
    { identity: 'a different member', member: bob },
    { identity: 'the same member with a newer session list', member: alice },
  ])('ignores a disposed snapshot after reconnecting as $identity', async ({ member }) => {
    const store = createRootStore()
    const oldRuns = Promise.withResolvers<{ runs: Run[] }>()
    const oldClient = fakeApi({ runList: vi.fn(() => oldRuns.promise) })
    const stopOld = connect(store, oldClient)
    await subscribe()
    await vi.waitFor(() => expect(oldClient.runList).toHaveBeenCalled())
    stopOld()

    const stopCurrent = connect(store, fakeApi({
      serverInfo: vi.fn(async () => ({ ...serverInfoFixture, member })),
      runList: vi.fn(async () => ({ runs: [run(), run({ id: 'run_new' })] })),
    }))
    try {
      await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(2))
      await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
      const currentIdentity = store.getState().identityKey
      const currentRuns = store.getState().runs

      vi.useFakeTimers()
      oldRuns.resolve({ runs: [run()] })
      // Drain the settled response's entire promise chain before observing
      // state; an immediate waitFor could pass before the stale write.
      await vi.advanceTimersByTimeAsync(0)

      expect(store.getState().identityKey).toBe(currentIdentity)
      expect(store.getState().info?.member.id).toBe(member.id)
      expect(store.getState().runs).toEqual(currentRuns)
      expect(store.getState().runs.run_new?.id).toBe('run_new')
    } finally {
      stopCurrent()
      vi.useRealTimers()
    }
  })

  it('does not publish a disposed hydration failure over a recovered connection', async () => {
    const store = createRootStore()
    const oldRuns = Promise.withResolvers<{ runs: Run[] }>()
    const oldClient = fakeApi({ runList: vi.fn(() => oldRuns.promise) })
    const stopOld = connect(store, oldClient)
    await subscribe()
    await vi.waitFor(() => expect(oldClient.runList).toHaveBeenCalled())
    stopOld()

    const stopCurrent = connect(store, fakeApi())
    try {
      await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(2))
      await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))

      vi.useFakeTimers()
      oldRuns.reject(new TypeError('old gateway disappeared'))
      await vi.advanceTimersByTimeAsync(0)

      expect(store.getState().hydrated).toBe(true)
      expect(store.getState().hydrationError).toBeNull()
      expect(store.getState().unreachable).toBeNull()
    } finally {
      stopCurrent()
      vi.useRealTimers()
    }
  })

  it('does not publish a disposed capabilities probe over the current gateway', async () => {
    const store = createRootStore()
    const oldClient = fakeApi()
    const probe = Promise.withResolvers<GatewayCapabilities>()
    oldClient.capabilities = vi.fn(() => probe.promise)
    const stopOld = connect(store, oldClient)
    stopOld()

    const stopCurrent = connect(store, fakeApi())
    try {
      await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
      const currentCapabilities = store.getState().capabilities

      vi.useFakeTimers()
      probe.resolve({ gateway: 'server', methods: [], ws: [] })
      await vi.advanceTimersByTimeAsync(0)

      expect(store.getState().capabilities).toEqual(currentCapabilities)
      expect(store.getState().connection).toBe('live')
    } finally {
      stopCurrent()
      vi.useRealTimers()
    }
  })
  it('shows the gateway refusal instead of an unreachable server', async () => {
    const store = createRootStore()
    const client = fakeApi({
      capabilities: vi.fn(async () => {
        throw new ApiError(
          403,
          'capabilities: tagged tailnet node; the dashboard identifies members by their tailnet login and a tagged node has none',
        )
      }),
    })
    const stop = connect(store, client)

    await vi.waitFor(() => expect(store.getState().hydrationError).toContain('tagged tailnet node'))
    expect(store.getState().hydrationError?.startsWith('tagged tailnet node')).toBe(true)
    expect(store.getState().unreachable).toBe('refused')
    expect(store.getState().hydrated).toBe(false)
    // The stream still opens and keeps retrying; its own failure can only
    // say "unreachable" and never overwrites the recorded reason.
    await vi.waitFor(() => expect(StubSocket.opened.length).toBeGreaterThan(0))
    StubSocket.last().onclose?.({ code: 1006, reason: '' })
    await vi.waitFor(() => expect(StubSocket.opened.length).toBeGreaterThan(1))
    expect(store.getState().hydrationError).toContain('tagged tailnet node')
    stop()
  })

  it('names the tailnet identity outage instead of an unreachable server', async () => {
    const store = createRootStore()
    const client = fakeApi({
      capabilities: vi.fn(async () => {
        throw new ApiError(
          503,
          '/capabilities: tailnet identity unavailable: sshd: tailnet whois: dial unix /var/run/tailscale/tailscaled.sock: connect: no such file or directory',
        )
      }),
    })
    const stop = connect(store, client)

    await vi.waitFor(() => expect(store.getState().unreachable).toBe('identity'))
    expect(store.getState().hydrationError?.startsWith('tailnet identity unavailable: ')).toBe(true)
    expect(store.getState().hydrated).toBe(false)
    stop()
  })

  it('hydrates onboarding directly for an unlinked local gateway', async () => {
    const store = createRootStore()
    const client = fakeApi({
      capabilities: vi.fn(async () => ({
        gateway: 'local',
        methods: ['*'],
        ws: ['events', 'attach'],
        local: ['link.status', 'workspace.selection'],
      })),
      localLinkStatus: vi.fn(async () => ({
        server_configured: false,
        linked: false,
        addr: '',
        user: '',
        repo: '',
      })),
    })
    const stop = connect(store, client)

    await vi.waitFor(() => expect(client.localLinkStatus).toHaveBeenCalled())
    expect(store.getState().hydrated).toBe(true)
    expect(store.getState().route.name).toBe('onboarding')
    expect(store.getState().linkStatus?.server_configured).toBe(false)
    expect(client.serverInfo).not.toHaveBeenCalled()
    expect(client.localWorkspaceSelection).not.toHaveBeenCalled()
    expect(store.getState().hydrationError).toBeNull()
    expect(StubSocket.opened).toHaveLength(0)
    stop()
  })

  it('holds events that land mid-hydration and applies them after the snapshot', async () => {
    let resolveRuns: (listed: { runs: Run[] }) => void = () => {}
    const client = fakeApi({
      runList: vi.fn(
        () =>
          new Promise<{ runs: Run[] }>((resolve) => {
            resolveRuns = resolve
          }),
      ),
    })
    const store = createRootStore()
    const stop = connect(store, client)

    const socket = await subscribe()
    await vi.waitFor(() => expect(client.runList).toHaveBeenCalled())
    deliver(socket, statusEvent({ seq: 7, payload: { to: 'failed' } }))

    resolveRuns({ runs: [run()] }) // the older snapshot still says running

    await vi.waitFor(() =>
      expect(store.getState().runs.run_1?.status).toBe('failed'),
    )
    expect(store.getState().lastSeq).toBe(7)
    stop()
  })

  it('drops the lane history of a workspace whose event could not be applied, so Lanes reads it again', async () => {
    const client = fakeApi({
      runList: vi.fn().mockResolvedValueOnce({ runs: [] }).mockResolvedValue({ runs: [run({ id: 'run_9', status: 'running' })] }),
      runGet: vi.fn().mockRejectedValueOnce(new ApiError(500, 'run.get: store busy')),
    })
    const store = createRootStore()
    const stop = connect(store, client)
    try {
      const socket = await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
      // A Lanes view holds two workspaces' histories; live events keep them current.
      store.getState().holdLanes()
      store.getState().setLaneHistory(workspace.id, { floor: -Infinity })
      store.getState().setLaneHistory('wsp_other', { floor: -Infinity })

      // A brand new run's first status: the fetch of the run fails, so the event is not applied.
      deliver(socket, statusEvent({ seq: 10, run_id: 'run_9', payload: { to: 'running' } }))
      await vi.waitFor(() => expect(client.runList).toHaveBeenCalledTimes(2))
      // The snapshot repairs the session list; the history that missed the event must not stay as if complete.
      expect(store.getState().runs.run_9).toBeDefined()
      expect(store.getState().laneHistory[workspace.id]).toBeUndefined()
      expect(store.getState().laneHistory.wsp_other).toBeDefined()

      // Nor does a reread, which Lanes leaves out of its history.
      store.getState().setLaneHistory(workspace.id, { floor: -Infinity })
      vi.mocked(client.runGet).mockRejectedValueOnce(new ApiError(500, 'run.get: store busy'))
      deliver(socket, statusEvent({ seq: 12, run_id: 'run_11', payload: { to: 'running', reread: true } }))
      await vi.waitFor(() => expect(client.runList).toHaveBeenCalledTimes(3))
      expect(store.getState().laneHistory[workspace.id]).toBeDefined()

      // An event Lanes does not hold costs its history nothing when it cannot be applied.
      store.getState().setLaneHistory(workspace.id, { floor: -Infinity })
      vi.mocked(client.runGet).mockRejectedValueOnce(new ApiError(500, 'run.get: store busy'))
      deliver(socket, { ...statusEvent({ seq: 13, run_id: 'run_10' }), type: 'run.title', payload: { title: 'x' } })
      await vi.waitFor(() => expect(client.runList).toHaveBeenCalledTimes(4))
      expect(store.getState().laneHistory[workspace.id]).toBeDefined()
    } finally {
      stop()
    }
  })

  it('never advances the cursor past an event still waiting on a fetch', async () => {
    const pending: ((r: Run) => void)[] = []
    const client = fakeApi({
      runList: vi.fn(async () => ({ runs: [] })),
      runGet: vi.fn(
        () =>
          new Promise<Run>((resolve) => {
            pending.push(resolve)
          }),
      ),
    })
    const store = createRootStore()
    const stop = connect(store, client)

    const socket = await subscribe()
    await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))

    // A brand new run: two transitions and then a later, unrelated event.
    deliver(socket, statusEvent({ seq: 10, run_id: 'run_9', payload: { to: 'provisioning' } }))
    deliver(socket, statusEvent({ seq: 11, run_id: 'run_9', payload: { to: 'running' } }))
    deliver(socket, {
      ...statusEvent({ seq: 12, run_id: 'run_9' }),
      type: 'run.diff',
      payload: { files: [] },
    })

    await vi.waitFor(() => expect(client.runGet).toHaveBeenCalledTimes(1))
    // One fetch outstanding, so nothing behind it may move the cursor.
    expect(store.getState().lastSeq).toBe(0)

    pending[0](run({ id: 'run_9', status: 'running' }))

    await vi.waitFor(() => expect(store.getState().lastSeq).toBe(12))
    expect(store.getState().runs.run_9.status).toBe('running')
    expect(client.runGet).toHaveBeenCalledTimes(1)
    stop()
  })

  it('keeps an extra repo’s events out of the run’s own diff and last commit', async () => {
    const client = fakeApi({ runList: vi.fn(async () => ({ runs: [run({ id: 'run_1', last_commit: 'primary-sha' })] })) })
    const store = createRootStore()
    const stop = connect(store, client)
    const socket = await subscribe()
    await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))

    deliver(socket, { ...statusEvent({ seq: 20 }), type: 'run.diff', payload: { files: [{ path: 'a.go', additions: 1, deletions: 0 }], tree: 'primary-tree' } })
    deliver(socket, { ...statusEvent({ seq: 21 }), type: 'run.diff', payload: { repo: 'wsp_api', files: [{ path: 'x.go', additions: 9, deletions: 9 }, { path: 'y.go', additions: 1, deletions: 1 }], tree: 'api-tree' } })
    deliver(socket, { ...statusEvent({ seq: 22 }), type: 'git.branch', payload: { workspace_id: 'wsp_api', repo: 'wsp_api', branch: 'b', commit: 'api-sha', previous: '', forced: false } })
    await vi.waitFor(() => expect(store.getState().lastSeq).toBe(22))

    const diff = store.getState().diffs.run_1
    expect(diff.snapshots.map((snapshot) => snapshot.tree)).toEqual(['primary-tree'])
    expect(diff.anchors).toEqual([])
    expect(diff.repoRevision).toBe(1)
    expect(store.getState().runs.run_1.last_commit).toBe('primary-sha')
    stop()
  })

  it('re-fetches on a reconnect that has no cursor to replay from', async () => {
    const client = fakeApi()
    const store = createRootStore()
    const stop = connect(store, client)

    await subscribe()
    await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
    StubSocket.last().onclose?.({ code: 1006 })

    await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(2), {
      timeout: 2000,
    })
    await subscribe()

    await vi.waitFor(() => expect(client.serverInfo).toHaveBeenCalledTimes(2))
    stop()
  })

  it('revalidates tailnet identity on replay reconnects without losing same-member drafts', async () => {
    let member = alice
    const client = fakeApi({
      capabilities: vi.fn(async () => ({ gateway: 'server', methods: ['*'], ws: ['events'] })),
      serverInfo: vi.fn(async () => ({ ...serverInfoFixture, member })),
    })
    const store = createRootStore()
    const stop = connect(store, client)
    try {
      const socket = await subscribe()
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
      const key = homeKey('.claude/settings.json')
      store.getState().setDocument(key, {
        content: '{}', size: 2, revision: 'original', writable: true, binary: false, truncated: false,
      })
      store.getState().updateDraft(key, '{"private":"draft"}')
      store.getState().openFileTab({
        key, kind: 'home', path: '.claude/settings.json', label: 'Home',
      })
      deliver(socket, statusEvent())
      await vi.waitFor(() => expect(store.getState().lastSeq).toBe(5))

      socket.onclose?.({ code: 1006 })
      await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(2), { timeout: 2000 })
      await subscribe()
      await vi.waitFor(() => expect(client.serverInfo).toHaveBeenCalledTimes(2))
      expect(store.getState().drafts[key]?.content).toBe('{"private":"draft"}')

      member = bob
      StubSocket.last().onclose?.({ code: 1006 })
      await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(3), { timeout: 2000 })
      await subscribe()
      await vi.waitFor(() => expect(store.getState().info?.member.id).toBe(bob.id))
      expect(store.getState().documents[key]).toBeUndefined()
      expect(store.getState().drafts[key]).toBeUndefined()
      expect(store.getState().fileTabs).toEqual([])
      expect(store.getState().activeFileKey).toBeNull()
    } finally {
      stop()
    }
  })

  it('reports a rejected credential rather than an unreachable server', async () => {
    // The WebSocket upgrade rejects a bad token with no body, so the probe is
    // the only place that can say what went wrong.
    const denial = 'a valid gateway token is required; restart `cloudfield gui` for a fresh URL'
    const store = createRootStore()
    const stop = connect(
      store,
      fakeApi({
        capabilities: vi.fn(() => Promise.reject(new ApiError(401, denial))),
      }),
    )

    await vi.waitFor(() => expect(store.getState().streamDead).toBe(true))
    expect(store.getState().connection).toBe('offline')
    expect(store.getState().hydrationError).toBe(denial)
    // Every reconnect would carry the same credential, so nothing is tried.
    await new Promise((resolve) => setTimeout(resolve, 700))
    expect(StubSocket.opened).toHaveLength(0)
    stop()
  })

  it('opens the stream when the capabilities probe fails for any other reason', async () => {
    const store = createRootStore()
    const stop = connect(
      store,
      fakeApi({
        capabilities: vi.fn(() => Promise.reject(new ApiError(500, 'boom'))),
      }),
    )

    await subscribe()
    await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))
    expect(store.getState().streamDead).toBe(false)
    stop()
  })

  it('knows which gateway serves the page before the first hydration fails', async () => {
    // Hydration never stored the descriptor; without it a phone would be told
    // to restart a desktop app it does not have.
    const store = createRootStore()
    const stop = connect(
      store,
      fakeApi({
        capabilities: vi.fn(async () => ({ gateway: 'server', methods: ['*'], ws: ['events'] })),
        serverInfo: vi.fn(async () => {
          throw new TypeError('Failed to fetch')
        }),
      }),
    )

    await subscribe()
    await vi.waitFor(() => expect(store.getState().unreachable).toBe('tailnet'))
    expect(store.getState().hydrated).toBe(false)
    stop()
  })

  it('retries a 1008 close, which no longer means a dead token', async () => {
    const client = fakeApi()
    const store = createRootStore()
    const stop = connect(store, client)

    await subscribe()
    await vi.waitFor(() => expect(store.getState().hydrated).toBe(true))

    // The gateway closes 1008 for a refused subscribe or a transient
    // membership check failure; the next reconnect can outlive those.
    StubSocket.last().onclose?.({ code: 1008, reason: 'subscribe refused' })

    await vi.waitFor(() => expect(StubSocket.opened.length).toBeGreaterThan(1))
    expect(store.getState().hydrationError).toBeNull()
    stop()
  })

  it('retries a hydration the server refused', async () => {
    const serverInfo = vi
      .fn()
      .mockRejectedValueOnce(new Error('502 Bad Gateway'))
      .mockResolvedValue(serverInfoFixture)
    const store = createRootStore()
    const stop = connect(store, fakeApi({ serverInfo }))

    await subscribe()
    await vi.waitFor(() =>
      expect(store.getState().hydrationError).toContain('502'),
    )
    await vi.waitFor(() => expect(store.getState().hydrated).toBe(true), {
      timeout: 3000,
    })
    expect(store.getState().hydrationError).toBeNull()
    stop()
  })

  it(
    're-hydrates at once when the tab returns with a retry pending',
    async () => {
      let failing = true
      const serverInfo = vi.fn(async () => {
        if (failing) throw new Error('502 Bad Gateway')
        return serverInfoFixture
      })
      const store = createRootStore()
      const stop = connect(store, fakeApi({ serverInfo }))

      await subscribe()
      // Three failures put the next retry seconds out, on the timer a frozen tab
      // stops; a stream that goes live with a cursor re-fetches nothing else.
      await vi.waitFor(
        () => expect(serverInfo.mock.calls.length).toBeGreaterThanOrEqual(3),
        { timeout: 6_000 },
      )
      await new Promise((resolve) => setTimeout(resolve, 30))
      const before = serverInfo.mock.calls.length
      failing = false

      fire('visibilitychange')

      // Comfortably inside the pending retry, which is at least two seconds
      // out, and wide enough that a loaded CI runner cannot fail it.
      await vi.waitFor(() => expect(store.getState().hydrated).toBe(true), {
        timeout: 1_000,
      })
      expect(serverInfo.mock.calls.length).toBeGreaterThan(before)
      stop()
    },
    15_000,
  )

  it('marks the server hop dead on a -32004 subscribe refusal', async () => {
    const client = fakeApi()
    const store = createRootStore()
    const stop = connect(store, client)

    await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(1))
    const socket = StubSocket.last()
    socket.onopen?.()
    // The local gateway refuses the subscribe when its SSH backend cannot
    // reach cloudfield-server, naming the hop in the frame before it closes.
    socket.onmessage?.({
      data: JSON.stringify({
        ok: false,
        code: -32004,
        error: 'server unreachable: dial tcp 10.0.0.5:22: connect: connection refused',
      }),
    })

    expect(store.getState().unreachable).toBe('server')
    stop()
  })

  it('marks the local network dead on a network-unreachable subscribe refusal', async () => {
    const client = fakeApi()
    const store = createRootStore()
    const stop = connect(store, client)

    await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(1))
    const socket = StubSocket.last()
    socket.onopen?.()
    // Same refusal frame, different hop: the gateway never got off this
    // machine, so the fix is the user's own connection.
    socket.onmessage?.({
      data: JSON.stringify({
        ok: false,
        code: -32004,
        error: 'network unreachable: dial tcp: lookup cloudfield.example: no such host',
      }),
    })

    expect(store.getState().unreachable).toBe('network')
    stop()
  })

  it('records the refusal detail, which is the only account of what failed', async () => {
    const client = fakeApi()
    const store = createRootStore()
    const stop = connect(store, client)

    await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(1))
    const socket = StubSocket.last()
    socket.onopen?.()
    // The stream never goes live, so hydration never runs: this frame is
    // the only description of the failure the client will ever get.
    socket.onmessage?.({
      data: JSON.stringify({
        ok: false,
        code: -32004,
        error: 'server unreachable: cli: dial 10.0.0.5:22: connect: connection refused',
      }),
    })

    expect(store.getState().hydrationError).toContain('connection refused')
    expect(store.getState().hydrated).toBe(false)
    stop()
  })
})
