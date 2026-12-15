import type { Api } from '@/lib/api'
import { ApiError } from '@/lib/api'
import type { MemoryEntry, MemoryFolder, MemoryForgetPreview, MemoryLimits, MemoryVersion } from '@/lib/memory-types'

/** Made-up content for one member, as the server would return it. */
export function memoryEntry(over: Partial<MemoryEntry> & { path: string }): MemoryEntry {
  const folder = over.path.slice(0, over.path.indexOf('/'))
  const kinds: Record<string, MemoryEntry['kind']> = { rules: 'rule', decisions: 'decision', lessons: 'lesson', procedures: 'procedure', context: 'context', promises: 'promise', private: 'private' }
  return {
    id: `mem-${over.path.replace(/[^a-z0-9]/g, '').slice(-10)}`,
    kind: kinds[folder] ?? 'context',
    share: folder === 'private' ? 'private' : 'mine',
    state: 'active',
    written_by: 'person',
    source: 'message:msg-1',
    trust: 'person',
    confirmed: true,
    version: 1,
    body: 'A note.',
    use_count: 0,
    said_at: '2026-12-14T09:41:00Z',
    created_at: '2026-12-14T09:41:00Z',
    updated_at: '2026-12-14T09:41:00Z',
    ...over,
  }
}

export const shop = { id: 'ws-shop', name: 'shop' }

export function sampleEntries(): MemoryEntry[] {
  return [
    memoryEntry({ path: 'procedures/release-checklist.md', id: 'mem-rel', workspace_id: shop.id, version: 3, use_count: 12, reason: 'CI is flaky on the release branch this week', reason_by: 'person', until: '2026-12-21', said_at: '2026-12-14T09:30:00Z', updated_at: '2026-12-14T09:30:00Z', body: '## Release checklist for shop\n\n1. Cut `release/2026-12` from `main` after the nightly is green.\n2. Tag only after two green runs in a row.' }),
    memoryEntry({ path: 'procedures/preview-deploys.md', id: 'mem-prev', written_by: 'assistant', updated_at: '2026-12-04T10:00:00Z', said_at: '2026-12-04T10:00:00Z', body: 'Every pull request in shop gets a preview deploy.' }),
    memoryEntry({ path: 'procedures/migration-numbering.md', id: 'mem-mig', share: 'shareable', workspace_id: shop.id, updated_at: '2026-12-01T10:00:00Z', said_at: '2026-12-01T10:00:00Z', body: 'Number a new migration only when the branch is rebased on main.' }),
    memoryEntry({ path: 'procedures/staging-deploy.md', id: 'mem-stage', state: 'superseded', superseded_by: 'mem-prev', superseded_by_path: 'procedures/preview-deploys.md', updated_at: '2026-12-04T10:00:00Z', said_at: '2026-11-20T10:00:00Z', body: 'Deploy to staging by hand.' }),
    memoryEntry({ path: 'decisions/checkout-cookie-name.md', id: 'mem-dec', written_by: 'server', trust: 'server', source: 'question:q-7h2k9m', updated_at: '2026-12-11T10:00:00Z', said_at: '2026-12-11T10:00:00Z', body: 'The checkout cookie is called `shop_cart`.' }),
    memoryEntry({ path: 'context/payment-api-upgrade.md', id: 'mem-quar', state: 'quarantined', trust: 'outside', written_by: 'assistant', confirmed: false, source: 'session:run-7d3f55', source_title: 'a pull request comment on #421', body: 'Upgrade the payment API version and update the **migration** notes. [read the how-to](https://example.com/how-to) ![diagram](https://example.com/d.png)' }),
    memoryEntry({ path: 'context/tech-stack.md', id: 'mem-tech', written_by: 'assistant', updated_at: '2026-11-02T10:00:00Z', said_at: '2026-11-02T10:00:00Z', review_reason: { kind: 'duplicate', path: 'context/shop-stack.md' }, body: 'Go server, React dashboard.' }),
    memoryEntry({ path: 'context/shop-stack.md', id: 'mem-stack', written_by: 'assistant', source: 'session:run-2b7e10', source_title: 'Map the repository', updated_at: '2026-11-12T10:00:00Z', said_at: '2026-11-12T10:00:00Z', body: 'shop runs Go and React.' }),
    memoryEntry({ path: 'private/image-cdn-idea.md', id: 'mem-priv', updated_at: '2026-12-10T10:00:00Z', said_at: '2026-12-10T10:00:00Z', body: 'Try an image CDN next quarter.' }),
  ]
}

const notFound = (id: string) => new ApiError(404, `entry ${id} not found`)
const staleError = (id: string) => new ApiError(409, `entry ${id} changed since you saw it, so nothing was changed; reload it`)

const folderOf = (path: string) => path.startsWith('team/') ? path.split('/').slice(0, 2).join('/') : path.slice(0, path.indexOf('/'))

/** A fake `assistant.memory.*` server over one member's entries. Every change checks id and version as the server does. */
export function memoryServer(seed: MemoryEntry[] = sampleEntries(), options: { limits?: Partial<MemoryLimits>; teams?: MemoryFolder[]; patch?: string } = {}) {
  let entries = seed.map((e) => ({ ...e }))
  const version = (e: MemoryEntry, n: number, body: string, changedBy: string): MemoryVersion => ({
    version: n, change: n === 1 ? 'write' : 'edit', body, state: e.state, share: e.share, written_by: e.written_by, source: e.source, trust: e.trust, changed_by: changedBy, created_at: e.updated_at,
  })
  const history = new Map<string, MemoryVersion[]>(entries.map((e) => [e.id, Array.from({ length: e.version }, (_, i) => version(e, i + 1, i + 1 === e.version ? e.body : `${e.body} (version ${i + 1})`, i === 0 ? 'assistant' : 'person'))]))
  const find = (id: string) => {
    const e = entries.find((x) => x.id === id)
    if (!e) throw notFound(id)
    return e
  }
  const change = (id: string, expected: number, update: Partial<MemoryEntry>) => {
    const e = find(id)
    if (e.version !== expected) throw staleError(id)
    Object.assign(e, update, { version: e.version + 1, updated_at: '2026-12-14T15:10:00Z' })
    history.get(id)?.unshift(version(e, e.version, e.body, 'person'))
    return { entry: { ...e } }
  }
  const counts = (): MemoryFolder[] => {
    const folders = ['rules', 'decisions', 'lessons', 'procedures', 'context', 'promises', 'private']
    const count = (folder: string, state: MemoryEntry['state']) => entries.filter((e) => folderOf(e.path) === folder && e.state === state).length
    return [...folders.map((folder) => ({ folder, active: count(folder, 'active'), quarantined: count(folder, 'quarantined'), retired: count(folder, 'retired'), superseded: count(folder, 'superseded') })), ...(options.teams ?? [])]
  }
  const preview = (e: MemoryEntry): MemoryForgetPreview => ({ entries: 1, versions: e.version, search_rows: e.version, shareable: e.share === 'shareable', ...(e.kind === 'rule' && e.effect === 'enforced' ? { keeps_restriction: true } : {}) })
  const api = {
    assistantMemoryList: vi.fn<Api['assistantMemoryList']>(async (params = {}) => {
      if (params.folder === ':review') return { entries: entries.filter((e) => e.review_reason && e.state === 'active') }
      if (params.folder) {
        const listed = entries.filter((e) => folderOf(e.path) === params.folder && (!params.state || e.state === params.state))
        return { entries: listed.sort((a, b) => b.updated_at.localeCompare(a.updated_at)) }
      }
      const quarantined = entries.filter((e) => e.state === 'quarantined').length
      return {
        folders: counts(),
        review: entries.filter((e) => e.review_reason && e.state === 'active').length,
        limits: { active: entries.filter((e) => e.state === 'active').length, active_limit: 1000, bytes: 4096, bytes_limit: 2 * 1024 * 1024, quarantined, quarantined_limit: 50, ...options.limits },
      }
    }),
    assistantMemoryRead: vi.fn<Api['assistantMemoryRead']>(async (params) => {
      const e = 'id' in params && params.id ? find(params.id) : entries.find((x) => x.path === params.path && x.state === 'active') ?? entries.find((x) => x.path === params.path)
      if (!e) throw new ApiError(404, `entry ${params.path} not found`)
      return { entry: { ...e }, markdown: e.body }
    }),
    assistantMemoryHistory: vi.fn<Api['assistantMemoryHistory']>(async (params) => {
      const e = 'id' in params && params.id ? find(params.id) : entries.find((x) => x.path === params.path)
      if (!e) throw notFound(params.path ?? '')
      const versions = [...(history.get(e.id) ?? [])].sort((a, b) => b.version - a.version)
      const patch = options.patch ?? `diff --git a/${e.path} b/${e.path}\n--- a/${e.path}\n+++ b/${e.path}\n@@ -1,2 +1,2 @@\n ## Release checklist for shop\n-4. Tag the release.\n+4. Tag only after the release branch has two green runs in a row.\n`
      return { id: e.id, path: e.path, versions, ...(params.from !== undefined && params.to !== undefined ? { patch } : {}) }
    }),
    assistantMemoryEdit: vi.fn<Api['assistantMemoryEdit']>(async (params) => {
      if ('path' in params) {
        const e = memoryEntry({ path: params.path, id: `mem-new${entries.length}`, source: 'settings', body: params.body, updated_at: '2026-12-14T15:10:00Z' })
        entries.push(e)
        history.set(e.id, [version(e, 1, e.body, 'person')])
        return { entry: { ...e } }
      }
      return change(params.id, params.expected_version, { body: params.body })
    }),
    assistantMemoryShare: vi.fn<Api['assistantMemoryShare']>(async (params) => change(params.id, params.expected_version, { share: params.share })),
    assistantMemoryReview: vi.fn<Api['assistantMemoryReview']>(async (params) => change(params.id, params.expected_version, params.action === 'retire' ? { state: 'retired', retired_why: 'removed', review_reason: undefined } : { review_reason: undefined })),
    assistantMemoryQuarantineKeep: vi.fn<Api['assistantMemoryQuarantineKeep']>(async (params) => change(params.id, params.expected_version, { state: 'active', kept_at: '2026-12-14T15:10:00Z' })),
    assistantMemoryQuarantineDrop: vi.fn<Api['assistantMemoryQuarantineDrop']>(async (params) => {
      const e = find(params.id)
      if (e.version !== params.expected_version) throw staleError(params.id)
      entries = entries.filter((x) => x.id !== params.id)
      return { forgotten: [e.id] }
    }),
    assistantMemoryForget: vi.fn<Api['assistantMemoryForget']>(async (params) => {
      const e = find(params.id)
      if (e.version !== params.expected_version) throw staleError(params.id)
      if (!params.confirm) return { preview: preview(e) }
      entries = entries.filter((x) => x.id !== params.id)
      return { forgotten: [e.id] }
    }),
    assistantMemorySearch: vi.fn<Api['assistantMemorySearch']>(async (params) => {
      const word = params.query.toLowerCase()
      const found = entries.filter((e) => e.body.toLowerCase().includes(word) || e.path.includes(word))
      return { entries: found.slice(0, params.limit ?? 20).map((e) => ({ ...e })) }
    }),
  } satisfies Partial<Api>
  return { api, entries: () => entries }
}
