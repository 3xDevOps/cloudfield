import { renderHook } from '@testing-library/react'
import { useFileOps } from '@/routes/files/ops'
import { homeSource, type FileSource } from '@/routes/files/sources'
import { useStore } from '@/store'
import { bob, fakeApi, run, serverInfo, vera, workspace } from '@/test/fixtures'

const session: FileSource = { kind: 'workspace', workspaceID: workspace.id, runID: 'run_1', label: 'run' }
const base: FileSource = { kind: 'workspace', workspaceID: workspace.id, runID: '', label: 'base: main' }
const can = (source: FileSource) => renderHook(() => useFileOps(source, fakeApi())).result.current.can

function server({ member = bob, fileOps = true } = {}) {
  useStore.setState({
    info: { ...serverInfo, member, features: fileOps ? ['file-ops'] : [] },
    capabilities: { gateway: 'server', methods: fileOps ? ['*', 'files.ops'] : ['*'], ws: [] },
    workspaces: { [workspace.id]: workspace },
    runs: {},
  })
  useStore.getState().setRuns([run({ member_id: bob.id })])
}

afterEach(() => {
  delete (window as { AetherAndroid?: unknown }).AetherAndroid
})

describe('useFileOps', () => {
  it('lets the owner of a live session change its checkout in every way', () => {
    server()
    expect(can(session)).toEqual({ write: true, create: true, mkdir: 'pending', upload: true, overwrite: true, rename: true, remove: true, download: true })
  })

  it('hides rename, delete, replace and download on a server without file-ops', () => {
    server({ fileOps: false })
    expect(can(session)).toEqual({ write: true, create: true, mkdir: 'pending', upload: true, overwrite: false, rename: false, remove: false, download: false })
  })

  it('lets a member who may not steer the session only download', () => {
    server({ member: vera })
    expect(can(session)).toEqual({ write: false, create: false, mkdir: false, upload: false, overwrite: false, rename: false, remove: false, download: true })
  })

  it('offers only commits and downloads on the base branch, and no downloads in the Android app', () => {
    server()
    const ops = renderHook(() => useFileOps(base, fakeApi())).result.current
    expect(ops.rootLabel).toBe('main (base branch)')
    expect(ops.can).toEqual({ write: true, create: false, mkdir: false, upload: false, overwrite: false, rename: false, remove: false, download: true })
    ;(window as { AetherAndroid?: unknown }).AetherAndroid = {}
    expect(can(base).download).toBe(false)
  })

  it('makes folders on the server in the member’s home, and downloads from it on any server', () => {
    server({ fileOps: false })
    const ops = renderHook(() => useFileOps(homeSource, fakeApi())).result.current
    expect(ops.can.mkdir).toBe('server')
    expect(ops.can.download).toBe(true)
    expect(ops.shown('notes/a.md')).toBe('~/notes/a.md')
  })
})
