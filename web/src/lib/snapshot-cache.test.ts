import { describe, expect, it, vi } from 'vitest'
import { allowSnapshot, clearSnapshot, keptInBrowser, paintSnapshot, refuseSnapshot, saveSnapshot } from '@/lib/snapshot-cache'
import type { GatewayCapabilities, ServerInfo } from '@/lib/types'
import { createRootStore } from '@/store'
import { alice, ownerCounts, run, runHistory, serverInfo } from '@/test/fixtures'

const desktop: GatewayCapabilities = { gateway: 'local', methods: ['*'], ws: [], local: ['link.status', 'link.repo'], fresh_port: true }
const android: GatewayCapabilities = { gateway: 'local', methods: ['*'], ws: [], local: ['link.status'] }

describe('snapshot cache', () => {
  it('paints a saved snapshot as stale, without member git identity or disk usage', () => {
    window.localStorage.clear()
    const live = createRootStore()
    live.getState().setCapabilities(desktop)
    live.getState().setInfo({ ...serverInfo, member: { ...serverInfo.member, git_email: 'me@example.test' }, disk: { used_bytes: 1 } as ServerInfo['disk'] })
    live.getState().setIdentityKey('origin\u0000host\u0000m1')
    live.getState().setMembers([{ id: 'm1', display_name: 'Ann', color: '', role: 'admin', git_email: 'ann@example.test' }])
    live.getState().upsertRun(run({ last_interruption: { at: '2026-08-14T10:20:00Z', reason: 'Agent killed', evidence: 'private guest text' } }))
    live.getState().setHydrated(true)
    saveSnapshot(live)

    const raw = window.localStorage.getItem(`aether.snapshot.v1:${window.location.origin}`) ?? ''
    expect(raw).not.toContain('ann@example.test')
    expect(raw).not.toContain('me@example.test')
    expect(raw).not.toContain('used_bytes')
    expect(raw).not.toContain('private guest text')

    const fresh = createRootStore()
    paintSnapshot(fresh)
    expect(fresh.getState().hydrated).toBe(true)
    expect(fresh.getState().staleSince).not.toBeNull()
    expect(fresh.getState().identityKey).toBe('origin\u0000host\u0000m1')

    clearSnapshot()
    const empty = createRootStore()
    paintSnapshot(empty)
    expect(empty.getState().hydrated).toBe(false)
  })

  it('keeps a relay-linked computer gateway\'s snapshot and paints its launch draft with it', () => {
    window.localStorage.clear()
    const identity = 'o\u0000h\u0000m1'
    const savedDraft = {
      version: 1, id: 'draft', workspace: 'w1', extras: [], account: 'm1',
      fallback: { off: false, order: null, excluded: [] }, permission: 'default', childRuns: '',
      limits: { cpus: '', memory: '', pids: '' }, harness: 'claude', mode: 'tui', model: '', effort: '', task: 'keep me',
    }
    window.localStorage.setItem(`aether.launch-draft.v1:${encodeURIComponent(identity)}`, JSON.stringify(savedDraft))
    const live = createRootStore()
    live.getState().setCapabilities(desktop)
    live.getState().setLinkStatus({ edge_url: 'https://edge.example.test' } as never)
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey(identity)
    live.getState().setHydrated(true)
    saveSnapshot(live)

    const fresh = createRootStore()
    paintSnapshot(fresh)

    expect(fresh.getState().hydrated).toBe(true)
    expect(fresh.getState().launchDraft).toEqual({ ...savedDraft, reopened: true })
    expect(fresh.getState().launchDraftError).toBeNull()
  })

  it('keeps drafts pending when an old snapshot has no capabilities', () => {
    window.localStorage.clear()
    const identity = 'o\u0000h\u0000m1'
    const draftKey = `aether.launch-draft.v1:${encodeURIComponent(identity)}`
    const savedDraft = {
      version: 1, id: 'draft', workspace: 'w1', extras: [], account: 'm1',
      fallback: { off: false, order: null, excluded: [] }, permission: 'default', childRuns: '',
      limits: { cpus: '', memory: '', pids: '' }, harness: 'claude', mode: 'tui', model: '', effort: '', task: 'keep me',
    }
    window.localStorage.setItem(draftKey, JSON.stringify(savedDraft))
    const live = createRootStore()
    live.getState().setCapabilities(desktop)
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey(identity)
    live.getState().setHydrated(true)
    saveSnapshot(live)
    const snapshotKey = `aether.snapshot.v1:${window.location.origin}`
    window.localStorage.setItem(snapshotKey, JSON.stringify({ ...JSON.parse(window.localStorage.getItem(snapshotKey) ?? ''), capabilities: undefined }))

    const fresh = createRootStore()
    paintSnapshot(fresh)
    expect(fresh.getState().hydrated).toBe(true)
    expect(fresh.getState().launchDraft).toBeNull()
    expect(window.localStorage.getItem(draftKey)).not.toBeNull()

    fresh.getState().setCapabilities({ gateway: 'remote', methods: [], ws: [] })
    expect(fresh.getState().launchDraft).toEqual({ ...savedDraft, reopened: true })
  })

  it('keeps nothing on the Android app\'s gateway or an unknown one, paints only a cold start, and drops tool activity and git origins', () => {
    window.localStorage.clear()
    const live = createRootStore()
    live.getState().setCapabilities(desktop)
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey('o\u0000h\u0000m1')
    live.getState().setWorkspaces([{ id: 'w1', name: 'w', base_branch: 'main', created_at: '', origin: 'https://example.test/secret.git' }])
    live.getState().setHydrated(true)
    saveSnapshot(live)
    const raw = window.localStorage.getItem(`aether.snapshot.v1:${window.location.origin}`) ?? ''
    expect(raw).not.toContain('secret.git')
    expect(raw).not.toContain('toolActivity')

    const reconnecting = createRootStore()
    reconnecting.getState().setIdentityKey('another-server')
    paintSnapshot(reconnecting)
    expect(reconnecting.getState().hydrated).toBe(false)

    live.getState().setCapabilities(android)
    saveSnapshot(live)
    expect(window.localStorage.getItem(`aether.snapshot.v1:${window.location.origin}`)).toBeNull()

    live.getState().setCapabilities(desktop)
    saveSnapshot(live)
    expect(window.localStorage.getItem(`aether.snapshot.v1:${window.location.origin}`)).not.toBeNull()
    live.getState().setCapabilities(null)
    saveSnapshot(live)
    expect(window.localStorage.getItem(`aether.snapshot.v1:${window.location.origin}`)).toBeNull()
  })

  // The saved runs are a page of what the server holds: a cold start must not paint smaller numbers than the last visit showed.
  it('paints the server\'s counts of the sessions it had not sent', () => {
    window.localStorage.clear()
    const live = createRootStore()
    live.getState().setCapabilities(desktop)
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey('o\u0000h\u0000m1')
    const history = [runHistory({ next_before: '1.run_x', finished: 1200, archived: 60, failed: 50, owners: [ownerCounts(alice, { finished: 300, failed: 12 })] })]
    live.getState().setRuns([run({ subsessions: { finished: 296, failed: 6 } })], history)
    live.getState().setHydrated(true)
    saveSnapshot(live)

    const fresh = createRootStore()
    paintSnapshot(fresh)
    expect(fresh.getState().runs.run_1.subsessionsLeft).toMatchObject({ finished: 296, failed: 6 })
    expect(fresh.getState().runsLeft[run().workspace_id]).toMatchObject({ finished: 1200, archived: 60, failed: 50, owners: { [alice.id]: { finished: 300, failed: 12 } } })
  })

  it('keeps no session\'s carried state, saved or painted from an older entry', () => {
    window.localStorage.clear()
    const live = createRootStore()
    live.getState().setCapabilities(desktop)
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey('o\u0000h\u0000m1')
    live.getState().setRuns([run({ id: 'run_1', carry: { mode: 'confined', mark: 'carried', version: 1, paused: true } })])
    live.getState().setHydrated(true)
    saveSnapshot(live)
    const raw = window.localStorage.getItem(`aether.snapshot.v1:${window.location.origin}`) ?? ''
    expect(raw).toContain('run_1')
    expect(raw).not.toContain('"carry"')

    const older = JSON.parse(raw) as { runs: Record<string, unknown>[] }
    older.runs[0].carry = { mode: 'confined', mark: 'carried', version: 1 }
    window.localStorage.setItem(`aether.snapshot.v1:${window.location.origin}`, JSON.stringify(older))
    const fresh = createRootStore()
    paintSnapshot(fresh)
    expect(fresh.getState().runs.run_1).toBeDefined()
    expect(fresh.getState().runs.run_1.carry).toBeUndefined()
  })

  it('saves the current pause and the confirmed change time', () => {
    window.localStorage.clear()
    const live = createRootStore()
    live.getState().setCapabilities(desktop)
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey('o\u0000h\u0000m1')
    live.getState().setRuns([
      run({ id: 'run_1', paused: false, status_changed_at: '2026-08-14T10:30:00Z' }),
      run({ id: 'run_2', status_changed_at: undefined, finished_at: undefined }),
    ])
    live.getState().setPaused('run_1', true)
    live.getState().setHydrated(true)
    saveSnapshot(live)

    const fresh = createRootStore()
    paintSnapshot(fresh)
    expect(fresh.getState().pausedRuns.run_1).toBe(true)
    expect(fresh.getState().runs.run_1.stateChangedAt).toBe('2026-08-14T10:30:00Z')
    expect(fresh.getState().runs.run_2.stateChangedAtEstimated).toBe(true)
  })

  it('drops a damaged entry instead of failing startup', () => {
    const key = `aether.snapshot.v1:${window.location.origin}`
    window.localStorage.setItem(key, JSON.stringify({ identity: 'x', info: { member: {} }, runs: [], workspaces: [] }))
    const store = createRootStore()
    paintSnapshot(store)

    expect(store.getState().hydrated).toBe(false)
    expect(window.localStorage.getItem(key)).toBeNull()
  })

  it('deletes terminal history on the Android app\'s gateway, and only there', () => {
    const deleteDatabase = vi.fn()
    vi.stubGlobal('indexedDB', { deleteDatabase })
    const live = createRootStore()
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey('o\u0000h\u0000m1')
    live.getState().setHydrated(true)
    saveSnapshot(live)
    live.getState().setCapabilities(desktop)
    saveSnapshot(live)
    refuseSnapshot(live)
    expect(deleteDatabase).not.toHaveBeenCalled()

    live.getState().setCapabilities(android)
    allowSnapshot(live)
    saveSnapshot(live)
    expect(deleteDatabase).toHaveBeenCalledTimes(1)
    refuseSnapshot(live)
    expect(deleteDatabase).toHaveBeenCalledTimes(2)
    expect(deleteDatabase).toHaveBeenCalledWith('aether-terminal-history')
    vi.unstubAllGlobals()
  })

  it('keeps things only on a gateway that picked its port for this launch, or the server\'s own', () => {
    expect(keptInBrowser({ capabilities: desktop })).toBe(true)
    expect(keptInBrowser({ capabilities: { ...desktop, fresh_port: false } })).toBe(false)
    expect(keptInBrowser({ capabilities: { gateway: 'local', methods: ['*'], ws: [], local: ['link.status', 'link.repo'] } })).toBe(false)
    expect(keptInBrowser({ capabilities: android })).toBe(false)
    expect(keptInBrowser({ capabilities: { gateway: 'server', methods: ['*'], ws: [] } })).toBe(true)
    expect(keptInBrowser({ capabilities: null })).toBeUndefined()
  })
})
