import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { Plus } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { SectionLabel } from '@/components/ui/section-label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { KnowledgeItem } from '@/lib/knowledge-types'
import { allowed } from '@/lib/permissions'
import { listLimit, mayDecide, mayRetract } from '@/routes/knowledge/model'
import { RuleRow } from '@/routes/knowledge/row'
import { WriteRule } from '@/routes/knowledge/write-rule'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'

type Load = { kind: 'loading' } | { kind: 'failed'; error: string } | { kind: 'ready'; active: KnowledgeItem[]; proposed: KnowledgeItem[] }

/** The longest a timer may wait; setTimeout fires at once past 2^31 - 1 ms. */
const maxWait = 24 * 3_600_000
/** How soon to read again for a directive already due by this browser's
 * clock, which the server's may not have reached yet. */
const dueWait = 8_000

export function KnowledgeRoute({ client = api }: RouteProps & { client?: Api }) {
  // A painted snapshot may be out of date about the switch and about reach.
  const fresh = useStore((s) => s.hydrated && s.staleSince === null)
  const identityKey = useStore((s) => s.identityKey)
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const setActiveWorkspace = useStore((s) => s.setActiveWorkspace)
  const reach = useStore((s) => Object.keys(s.workspaces).sort().join(' '))
  const switchedOn = useStore(useShallow((s) => Object.values(s.workspaces).filter((w) => w.knowledge === true)))
  const target = switchedOn.find((w) => w.id === activeWorkspace)
  const activeName = useStore((s) => s.workspaces[s.activeWorkspace]?.name)

  if (!fresh) return null
  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader
        title="Knowledge"
        actions={(
          <Select value={target?.id ?? ''} onValueChange={setActiveWorkspace}>
            <SelectTrigger aria-label="Workspace" className="w-44 max-w-full">
              <SelectValue placeholder="Choose a workspace" />
            </SelectTrigger>
            <SelectContent>
              {switchedOn.map((w) => <SelectItem key={w.id} value={w.id}>{w.name}</SelectItem>)}
            </SelectContent>
          </Select>
        )}
      />
      {fresh && (
        <div className="flex min-h-0 flex-1 flex-col overflow-y-auto sm:px-6 sm:py-4">
          <Tabs value="rules" className="mx-auto flex w-full max-w-3xl flex-col">
            <TabsList aria-label="Knowledge" className="px-4 sm:px-0">
              <TabsTrigger value="rules">Rules</TabsTrigger>
            </TabsList>
            <TabsContent value="rules">
              {target
                ? <RulesTab key={`${identityKey}\n${reach}\n${target.id}`} workspaceID={target.id} workspaceName={target.name} client={client} />
                : (
                  <Callout tone="neutral" role="status" className="m-4">
                    Knowledge is not switched on in {activeName ?? 'this workspace'}. Choose a workspace where it is on.
                  </Callout>
                )}
            </TabsContent>
          </Tabs>
        </div>
      )}
    </div>
  )
}

function RulesTab({ workspaceID, workspaceName, client }: { workspaceID: string; workspaceName: string; client: Api }) {
  const actor = useSelf(workspaceID)
  const runs = useStore((s) => s.runs)
  const [fetched, setFetched] = useState<Record<string, string>>({})
  const asked = useRef(new Set<string>())
  const failed = useRef(new Set<string>())
  const runOwner = useCallback((id: string) => runs[id]?.member_id ?? fetched[id], [runs, fetched])
  const [load, setLoad] = useState<Load>({ kind: 'loading' })
  const [writing, setWriting] = useState(false)
  const [notice, setNotice] = useState('')
  const reads = useRef(0)

  const read = useCallback(async () => {
    const at = ++reads.current
    failed.current.clear()
    try {
      const [active, proposed] = await Promise.all([client.knowledgeRules(workspaceID, 'active'), client.knowledgeRules(workspaceID, 'proposed')])
      if (at === reads.current) setLoad({ kind: 'ready', active: active.items, proposed: proposed.items })
    } catch (err) {
      if (at === reads.current) setLoad({ kind: 'failed', error: message(err) })
    }
  }, [client, workspaceID])
  useEffect(() => {
    void read()
    // An unmounted tab takes no answer that was still on its way.
    return () => { reads.current++ }
  }, [read])

  useEffect(() => {
    const visible = () => { if (document.visibilityState === 'visible') void read() }
    document.addEventListener('visibilitychange', visible)
    return () => document.removeEventListener('visibilitychange', visible)
  }, [read])

  const items = useMemo(() => (load.kind === 'ready' ? [...load.active, ...load.proposed] : []), [load])

  // A directive leaves the server's list when it expires; read again then, and while it stays.
  useEffect(() => {
    const now = Date.now()
    const next = Math.min(...items.flatMap((item) => (item.expires_at ? [Date.parse(item.expires_at)] : [])))
    if (!Number.isFinite(next)) return
    const timer = setTimeout(() => void read(), next > now ? Math.min(next - now + 1000, maxWait) : dueWait)
    return () => clearTimeout(timer)
  }, [items, read])

  // A rule for a session this page has not loaded, such as an archived one, still shows its owner's buttons.
  useEffect(() => {
    for (const item of items) {
      const id = item.scope === 'run' ? item.scope_ref : undefined
      if (!id || runs[id] || asked.current.has(id) || failed.current.has(id)) continue
      asked.current.add(id)
      // A failed lookup is asked again after the next read, not on each run event.
      client.runGet(id).then((run) => setFetched((f) => ({ ...f, [id]: run.member_id })), () => {
        asked.current.delete(id)
        failed.current.add(id)
      })
    }
  }, [items, runs, client])

  const done = (text: string) => {
    setNotice(text)
    setWriting(false)
    void read()
  }
  const rights = (item: KnowledgeItem) => ({ decide: mayDecide(item, actor, runOwner), retract: mayRetract(item, actor, runOwner) })
  const section = (label: string, about: string, list: KnowledgeItem[], capped: boolean) => (
    <section aria-label={label} className="flex flex-col border-b border-seam last:border-b-0">
      <div className="px-4 pt-3 pb-1">
        <SectionLabel as="h2">{label}</SectionLabel>
        <p className="text-ui-sm text-muted">{about}</p>
      </div>
      {capped && <Capped what="proposals" />}
      <ul aria-label={label} className="divide-y divide-seam">
        {list.map((item) => <RuleRow key={`${item.id}@${item.version}`} item={item} rights={rights(item)} client={client} onDone={done} onReload={() => void read()} />)}
      </ul>
    </section>
  )

  if (load.kind === 'loading') return null
  if (load.kind === 'failed') {
    return (
      <Callout tone="failed" role="alert" className="m-4" actions={<Button size="sm" variant="secondary" onClick={() => void read()}>Retry</Button>}>
        {load.error}
      </Callout>
    )
  }
  const directives = load.active.filter((item) => item.directive)
  const rules = load.active.filter((item) => !item.directive)
  const activeCapped = load.active.length === listLimit
  const proposals = load.proposed.length > 0 && section('Proposals', 'Rules a collaborator or a session wrote.', load.proposed, load.proposed.length === listLimit)
  const reviewer = load.proposed.some((item) => rights(item).decide)
  const proposeOnly = !mayDecide({ scope: 'workspace' }, actor, runOwner)
  return (
    <div className="mt-3 flex flex-col bg-canvas sm:rounded-panel sm:border sm:border-seam">
      {writing
        ? <WriteRule workspaceID={workspaceID} workspaceName={workspaceName} actor={actor} runOwner={runOwner} client={client} onDone={done} onCancel={() => setWriting(false)} />
        : allowed('push', actor) && (
          <div className="flex items-center justify-between gap-3 border-b border-seam px-4 py-2">
            <p role="status" className="min-w-0 text-ui-sm text-muted">{notice}</p>
            <Button size="sm" onClick={() => setWriting(true)}><Plus aria-hidden />{proposeOnly ? 'Propose rule' : 'Write rule'}</Button>
          </div>
        )}
      {reviewer && proposals}
      {activeCapped && <Capped what="active rules and directives" />}
      {directives.length > 0 && section('Directives', 'Temporary orders that expire within a day, such as a hold on merges. A go is a directive that lifts a hold before it expires.', directives, false)}
      {rules.length > 0
        ? section('Rules', 'Standing instructions every session in their scope follows.', rules, false)
        : !activeCapped && <p className="px-4 py-6 text-ui text-muted">No active rules in this workspace.</p>}
      {!reviewer && proposals}
    </div>
  )
}

function Capped({ what }: { what: string }) {
  return (
    <p role="status" className="px-4 pt-3 pb-1 text-ui-sm text-muted">
      Showing the newest {listLimit} {what}. Older ones are not listed: <Code>knowledge.list</Code> and <Code>cloudfield knowledge ls</Code> stop at {listLimit}; <Code>cloudfield knowledge show ID</Code> reads one by id.
    </p>
  )
}

registerRoute('knowledge', KnowledgeRoute)
