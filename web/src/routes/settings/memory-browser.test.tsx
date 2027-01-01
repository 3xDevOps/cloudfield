import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ApiError } from '@/lib/api'
import type { AssistantStatus } from '@/lib/assistant-types'
import { SettingsRoute } from '@/routes/settings'
import { memorySwitchLabel, parseAddress } from '@/routes/settings/memory-browser'
import { MemorySection } from '@/routes/settings/memory'
import { useStore } from '@/store'
import { alice, fakeApi, serverInfo, workspace } from '@/test/fixtures'
import { memoryEntry, memoryServer, sampleEntries, shop } from '@/test/memory-fake'
import { atViewport } from '@/test/viewport'

// Dates of another year show it, so the clock stays in the fixtures' year.
beforeEach(() => {
  vi.setSystemTime('2026-12-16T12:00:00Z')
})
afterEach(() => {
  vi.useRealTimers()
})

function seed(entry?: string) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, features: [...(serverInfo.features ?? []), 'assistant-memory'] },
    members: { [alice.id]: alice },
    workspaces: { [workspace.id]: workspace, [shop.id]: { ...workspace, id: shop.id, name: shop.name } },
    activeWorkspace: workspace.id,
    hydrated: true,
    identityKey: 'member-a',
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    route: { name: 'settings', params: { section: 'memory', ...(entry ? { entry } : {}) } },
  }, true)
}

function show(server = memoryServer(), over: Parameters<typeof fakeApi>[0] = {}) {
  const client = fakeApi({ ...server.api, assistantSettings: vi.fn(async () => ({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: false, preferences_enabled: true })), ...over })
  const view = render(<MemorySection client={client} />)
  return { client, server, view }
}

const folderNames = () => within(screen.getByRole('navigation', { name: 'Memory folders' })).getAllByRole('button').map((b) => b.getAttribute('aria-label'))

describe('Settings › Memory with the Assistant memory', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    seed()
  })

  it('lists every folder with its count in order', async () => {
    show(memoryServer(sampleEntries()))
    await waitFor(() => expect(folderNames()).toContain('Quarantined, 1 entry'))
    expect(folderNames()).toEqual([
      'Quarantined, 1 entry',
      'Keep or remove, 1 entry',
      'Rules, 0 entries',
      'Decisions, 1 entry, read-only',
      'Lessons, 0 entries',
      'Procedures, 3 entries',
      'Context, 2 entries',
      'Promises, 0 entries',
      'Private, 1 entry',
      null,
    ])
    fireEvent.click(screen.getByRole('button', { name: 'Open Team memory' }))
    expect(useStore.getState().route.name).toBe('memory')
  })

  it('hides Quarantined and Keep or remove while they are empty', async () => {
    show(memoryServer([memoryEntry({ path: 'procedures/a.md' })]))
    await waitFor(() => expect(folderNames()).toContain('Procedures, 1 entry'))
    expect(folderNames().some((n) => n?.startsWith('Quarantined') || n?.startsWith('Keep or remove'))).toBe(false)
  })

  it('opens an entry from the address and keeps it there', async () => {
    seed('procedures/release-checklist.md')
    show()
    expect(await screen.findByRole('heading', { name: 'procedures/release-checklist.md' })).toBeDefined()
    expect(screen.getByText(/^You said this on 14 Dec in the Assistant \/ because CI is flaky on the release branch this week \/ until 21 Dec \/ used 12 times$/)).toBeDefined()
    expect(screen.getByRole('heading', { name: 'Release checklist for shop' })).toBeDefined()
    const route = useStore.getState().route
    expect(route.params.entry).toBe('procedures/release-checklist.md')

    fireEvent.click(screen.getByRole('button', { name: /^preview-deploys, 4 Dec/ }))
    expect(useStore.getState().route.params.entry).toBe('procedures/preview-deploys.md')
    expect(await screen.findByRole('heading', { name: 'procedures/preview-deploys.md' })).toBeDefined()
    await waitFor(() => expect(document.activeElement?.textContent).toBe('procedures/preview-deploys.md'))
  })

  it('a read-only folder names its writer and offers no edit', async () => {
    seed('decisions/checkout-cookie-name.md')
    show()
    expect(await screen.findByRole('heading', { name: 'decisions/checkout-cookie-name.md' })).toBeDefined()
    expect(screen.getByText('Written by the server from your answers, cards and grants. Read-only.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull()
    expect(screen.queryByRole('button', { name: /^Forget/ })).toBeNull()
    expect(screen.queryByRole('radiogroup')).toBeNull()
    expect(screen.getByText('Who can read it')).toBeDefined()
  })

  it('renders an image as its alt text and address', async () => {
    seed('procedures/a.md')
    show(memoryServer([memoryEntry({ path: 'procedures/a.md', body: 'See ![the diagram](https://example.com/d.png) here.' })]))
    expect(await screen.findByText('Image: the diagram at https://example.com/d.png')).toBeDefined()
    expect(document.querySelector('img')).toBeNull()
  })

  it('the header row holds Assistant memory and the switch, then search', async () => {
    show()
    const line = await screen.findByText('Assistant memory. Only you can read it.')
    const toggle = await screen.findByRole('switch', { name: new RegExp(memorySwitchLabel) })
    expect(line.parentElement).toBe(toggle.closest('label')!.parentElement)
    expect(screen.getByRole('button', { name: 'Teammates and admins cannot read it. Server operators can read the server database.' })).toBeDefined()
  })

  it('a member switch clears the list before the next member\'s arrives', async () => {
    const first = memoryServer([memoryEntry({ path: 'procedures/only-member-a.md' })])
    const { view } = show(first)
    expect(await screen.findByText('only-member-a')).toBeDefined()
    let answer: (value: Awaited<ReturnType<typeof first.api.assistantMemoryList>>) => void = () => undefined
    const pending = new Promise<Awaited<ReturnType<typeof first.api.assistantMemoryList>>>((resolve) => { answer = resolve })
    const second = fakeApi({ ...memoryServer([]).api, assistantMemoryList: vi.fn(() => pending), assistantSettings: vi.fn(async () => ({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: false })) })
    act(() => useStore.setState({ identityKey: 'member-b' }))
    view.rerender(<MemorySection client={second} />)
    expect(screen.queryByText('only-member-a')).toBeNull()
    await act(async () => answer({ folders: [], review: 0 }))
    expect(screen.queryByText('only-member-a')).toBeNull()
  })

  it('shows Nothing remembered yet on first use', async () => {
    show(memoryServer([]))
    expect(await screen.findByRole('heading', { name: 'Nothing remembered yet' })).toBeDefined()
  })

  it('a saved preference, kept as a rule, is remembered and not first use', async () => {
    show(memoryServer([memoryEntry({ path: 'rules/preference-abc.md', id: 'pref-abc', rule_id: 'rul-abc', body: 'Prefer table output' })]))
    await waitFor(() => expect(folderNames()).toContain('Rules, 1 entry'))
    expect(screen.queryByRole('heading', { name: 'Nothing remembered yet' })).toBeNull()
  })

  it("a preference's link opens the rule it is kept as, in place of the link", async () => {
    seed('pref-abc')
    show(memoryServer([memoryEntry({ path: 'rules/preference-abc.md', id: 'pref-abc', rule_id: 'rul-abc', body: 'Prefer table output' })]))
    await waitFor(() => expect(useStore.getState().route.params).toEqual({ section: 'rules', entry: 'rul-abc' }))
    expect(new URL(window.location.href).searchParams.get('entry')).toBe('rul-abc')
  })

  it("an entry's id in the link opens the entry by its path", async () => {
    seed('mem-rel')
    show()
    await waitFor(() => expect(useStore.getState().route.params).toEqual({ section: 'memory', entry: 'procedures/release-checklist.md' }))
  })

  it("a forgotten preference's link names it missing", async () => {
    seed('pref-gone')
    show()
    expect(await screen.findByText('That entry does not exist. It may have been forgotten.')).toBeDefined()
  })

  it("a link the server refuses shows the server's error", async () => {
    seed('pref-abc')
    show(memoryServer(), { assistantMemoryRead: vi.fn(async () => { throw new ApiError(400, 'path pref-abc: write folder/slug.md') }) })
    expect(await screen.findByText('path pref-abc: write folder/slug.md')).toBeDefined()
  })

  it('on a phone the privacy line says who else can read memory as text', async () => {
    atViewport(390, { pointer: 'coarse' })
    show()
    expect(await screen.findByText('Teammates and admins cannot read it. Server operators can read the server database.')).toBeDefined()
  })

  it('on a phone a folder is titled once, with its count, and its rows share the page edge', async () => {
    seed('procedures/')
    atViewport(390, { pointer: 'coarse' })
    show(memoryServer(sampleEntries()))
    expect(await screen.findByRole('heading', { name: 'Procedures 3', level: 2 })).toBeDefined()
    expect(screen.queryByRole('heading', { level: 3 })).toBeNull()
    expect(screen.getByRole('button', { name: 'New entry' })).toBeDefined()
    const rows = await screen.findByRole('list', { name: 'Procedures' })
    expect(within(rows).getAllByRole('button')[0].className).toContain('px-4')
  })

  it('names a missing entry the same as a forgotten one', async () => {
    seed('procedures/gone.md')
    show()
    expect(await screen.findByText('That entry does not exist. It may have been forgotten.')).toBeDefined()
  })

  it('is listed in Settings only where the server announces the feature', async () => {
    const { api } = memoryServer()
    render(<SettingsRoute params={{ section: 'memory' }} client={fakeApi({ ...api })} />)
    expect(await screen.findByText('What your Assistant remembers for you.')).toBeDefined()
    expect(await screen.findByText('Assistant memory. Only you can read it.')).toBeDefined()
  })

  it('shows the entry limit at 900 and refuses wording at 1,000', async () => {
    const near = show(memoryServer(sampleEntries(), { limits: { active: 912 } }))
    expect(await screen.findByText(/^912 of 1,000 entries\. At the limit your Assistant cannot write new ones\./)).toBeDefined()
    near.view.unmount()
    show(memoryServer(sampleEntries(), { limits: { active: 1000 } }))
    expect(await screen.findByText(/^1,000 of 1,000 entries\. New entries are refused until you remove some\./)).toBeDefined()
  })

  it('shows no limit line well under the limit', async () => {
    seed('procedures/')
    show()
    await screen.findByText('release-checklist')
    expect(screen.queryByText(/of 1,000 entries/)).toBeNull()
  })

  it('memory off, temporary chat and Assistant off each show their line', async () => {
    seed('procedures/')
    const status: AssistantStatus = { state: 'idle', agents: [], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: false }
    act(() => useStore.getState().setAssistantStatus({ ...status, temporary: true }))
    const first = show(memoryServer(), { assistantSettings: vi.fn(async () => ({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: false, preferences_enabled: false })) })
    expect(await screen.findByText('Memory is off. Your Assistant does not read or write memory. Your rules still apply. You can still read, edit and forget everything here.')).toBeDefined()
    expect(screen.getByText('Your current conversation is temporary: your Assistant does not read or write memory in it until New conversation. Rules still apply.')).toBeDefined()
    first.view.unmount()
    act(() => useStore.getState().setAssistantStatus({ ...status, use_assistant: false }))
    show()
    expect(await screen.findByText('The Assistant is off. Everything here stays readable, and Edit and Forget work.')).toBeDefined()
    expect(await screen.findByText('release-checklist')).toBeDefined()
  })

  it('holds an anchor for every Memory entry of Settings search', async () => {
    seed('procedures/')
    show()
    await screen.findByText('release-checklist')
    for (const id of ['memory-enabled', 'memory-browser', 'memory-search', 'export-import']) expect(document.getElementById(id), id).not.toBeNull()
  })

  it('reads the address forms of the page', () => {
    expect(parseAddress('procedures/')).toEqual({ list: 'procedures/' })
    expect(parseAddress(':quarantined')).toEqual({ list: ':quarantined' })
    expect(parseAddress('procedures/release-checklist.md@2')).toEqual({ list: 'procedures/', path: 'procedures/release-checklist.md', history: true, version: 2 })
    expect(parseAddress('procedures/release-checklist.md@')).toEqual({ list: 'procedures/', path: 'procedures/release-checklist.md', history: true })
    expect(parseAddress('pref-abc')).toEqual({ id: 'pref-abc' })
  })
})
