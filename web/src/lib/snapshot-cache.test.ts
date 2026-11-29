import { describe, expect, it } from 'vitest'
import { clearSnapshot, paintSnapshot, saveSnapshot } from '@/lib/snapshot-cache'
import type { ServerInfo } from '@/lib/types'
import { createRootStore } from '@/store'
import { run, runHistory, serverInfo } from '@/test/fixtures'

describe('snapshot cache', () => {
  it('paints a saved snapshot as stale, without member git identity or disk usage', () => {
    window.localStorage.clear()
    const live = createRootStore()
    live.getState().setInfo({ ...serverInfo, member: { ...serverInfo.member, git_email: 'me@example.test' }, disk: { used_bytes: 1 } as ServerInfo['disk'] })
    live.getState().setIdentityKey('origin\u0000host\u0000m1')
    live.getState().setMembers([{ id: 'm1', display_name: 'Ann', color: '', role: 'admin', git_email: 'ann@example.test' }])
    live.getState().setHydrated(true)
    saveSnapshot(live)

    const raw = window.localStorage.getItem(`aether.snapshot.v1:${window.location.origin}`) ?? ''
    expect(raw).not.toContain('ann@example.test')
    expect(raw).not.toContain('me@example.test')
    expect(raw).not.toContain('used_bytes')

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

  it('saves no request time once the requests it dated have changed', () => {
    window.localStorage.clear()
    const live = createRootStore()
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey('origin\u0000host\u0000m1')
    live.getState().setHydrated(true)
    const a = { id: 'permission_a', session_id: 'session_1', kind: 'permission' as const }
    const b = { id: 'permission_b', session_id: 'session_1', kind: 'permission' as const }
    live.getState().upsertRun(run({ status: 'running', state: 'needs-you', pending_inputs: [a, b], needs_you_since: '2026-11-29T09:00:00Z' }))
    live.getState().applyRunInput('run_1', [b])
    saveSnapshot(live)

    const fresh = createRootStore()
    paintSnapshot(fresh)
    expect(fresh.getState().runs.run_1.pending_inputs).toEqual([b])
    expect(fresh.getState().runs.run_1.needs_you_since).toBeUndefined()
  })

  it('does not read a launch draft before an Edge link check', () => {
    window.localStorage.clear()
    const identity = 'o\u0000h\u0000m1'
    const draftKey = `aether.launch-draft.v1:${encodeURIComponent(identity)}`
    window.localStorage.setItem(draftKey, JSON.stringify({
      version: 1, id: 'draft', workspace: 'w1', extras: [], account: 'm1',
      fallback: { off: false, order: null, excluded: [] }, permission: 'default', childRuns: '',
      limits: { cpus: '', memory: '', pids: '' }, harness: 'claude', mode: 'tui', model: '', effort: '', task: 'keep me',
    }))
    const live = createRootStore()
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey(identity)
    live.getState().setCapabilities({ gateway: 'local', local: ['link.status'], methods: [], ws: [] })
    live.getState().setHydrated(true)
    saveSnapshot(live)

    const fresh = createRootStore()
    paintSnapshot(fresh)

    expect(fresh.getState().launchDraft).toBeNull()
    expect(fresh.getState().launchDraftError).toContain('Could not confirm')
    expect(window.localStorage.getItem(draftKey)).not.toBeNull()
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
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey(identity)
    live.getState().setHydrated(true)
    saveSnapshot(live)

    const fresh = createRootStore()
    paintSnapshot(fresh)
    expect(fresh.getState().launchDraft).toBeNull()
    expect(window.localStorage.getItem(draftKey)).not.toBeNull()

    fresh.getState().setCapabilities({ gateway: 'remote', methods: [], ws: [] })
    expect(fresh.getState().launchDraft).toEqual(savedDraft)
  })

  it('keeps nothing in Edge mode, paints only a cold start, and drops tool activity and git origins', () => {
    window.localStorage.clear()
    const live = createRootStore()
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

    live.setState({ linkStatus: { edge_url: 'https://edge.example.test' } as never })
    saveSnapshot(live)
    expect(window.localStorage.getItem(`aether.snapshot.v1:${window.location.origin}`)).toBeNull()
  })

  // The saved runs are a page of what the server holds: a cold start must not paint smaller numbers than the last visit showed.
  it('paints the server\'s counts of the sessions it had not sent', () => {
    window.localStorage.clear()
    const live = createRootStore()
    live.getState().setInfo(serverInfo)
    live.getState().setIdentityKey('o\u0000h\u0000m1')
    const history = [runHistory({ next_before: '1.run_x', finished: 1200, finished_mine: 300, archived: 60, failed: 50, failed_mine: 12 })]
    live.getState().setRuns([run({ subsessions: { finished: 296, failed: 6 } })], history)
    live.getState().setHydrated(true)
    saveSnapshot(live)

    const fresh = createRootStore()
    paintSnapshot(fresh)
    expect(fresh.getState().runs.run_1.subsessionsLeft).toMatchObject({ finished: 296, failed: 6 })
    expect(fresh.getState().runsLeft[run().workspace_id]).toMatchObject({ finished: 1200, finishedMine: 300, archived: 60, failed: 50, failedMine: 12 })
  })

  it('saves the current pause and the confirmed change time', () => {
    window.localStorage.clear()
    const live = createRootStore()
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
})
