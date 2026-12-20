import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { Plus } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Skeleton } from '@/components/ui/skeleton'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { KnowledgeItem } from '@/lib/knowledge-types'
import { allowed } from '@/lib/permissions'
import { redirectRoute } from '@/lib/url-state'
import { listLimit, mayDecide, mayRetract } from '@/routes/knowledge/model'
import { RuleRow } from '@/routes/knowledge/row'
import { WriteRule } from '@/routes/knowledge/write-rule'
import { registerRoute } from '@/routes/registry'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'

type Load = { kind: 'loading' } | { kind: 'failed'; error: string } | { kind: 'ready'; active: KnowledgeItem[]; proposed: KnowledgeItem[] }

/** The longest a timer may wait; setTimeout fires at once past 2^31 - 1 ms. */
const maxWait = 24 * 3_600_000
/** How soon to read again for a directive already due by this browser's
 * clock, which the server's may not have reached yet. */
const dueWait = 8_000

/** Whether Knowledge is a view of this workspace now: only live state knows its switch. */
export function useKnowledgeOn(workspaceID: string): boolean {
  return useStore((s) => s.hydrated && s.staleSince === null && s.workspaces[workspaceID]?.knowledge === true)
}

/** The toolbar's action on Knowledge: Write rule, or Propose rule for whoever cannot make a workspace rule active. */
export function WriteRuleButton({ workspaceID, onClick }: { workspaceID: string; onClick: () => void }) {
  const actor = useSelf(workspaceID)
  if (!allowed('push', actor)) return null
  return <Button size="sm" onClick={onClick}><Plus aria-hidden />{mayDecide({ scope: 'workspace' }, actor, () => undefined) ? 'Write rule' : 'Propose rule'}</Button>
}

/**
 * Knowledge, as a view of Memory: the rules, temporary directives and
 * proposals sessions in the workspace follow. Nothing renders while the
 * workspace state is a painted snapshot, since only live state knows the switch.
 */
export function KnowledgeView({ client, workspaceID, writing, onWriting }: {
  client: Api
  workspaceID: string
  writing: boolean
  onWriting: (writing: boolean) => void
}) {
  const fresh = useStore((s) => s.hydrated && s.staleSince === null)
  const identityKey = useStore((s) => s.identityKey)
  const reach = useStore((s) => Object.keys(s.workspaces).sort().join(' '))
  const workspace = useStore((s) => s.workspaces[workspaceID])
  if (!fresh) return null
  if (workspace?.knowledge !== true) {
    return (
      <Callout tone="neutral" role="status">
        Knowledge is not switched on in {workspace?.name ?? 'this workspace'}. Choose a workspace where it is on.
      </Callout>
    )
  }
  return (
    <Rules key={`${identityKey}\n${reach}\n${workspaceID}`} workspaceID={workspaceID} workspaceName={workspace.name} client={client}
      writing={writing} onWriting={onWriting} />
  )
}

function Fold({ label, about, count, capped, children }: { label: string; about: string; count: number; capped?: ReactNode; children: ReactNode }) {
  const [open, setOpen] = useState(true)
  return (
    <Collapsible open={open} onOpenChange={setOpen} asChild>
      <section aria-label={label} className="flex min-w-0 flex-col">
        <h2>
          <CollapsibleTrigger className="h-7.5 gap-2 px-2.5 coarse:h-11 [&>svg:first-child]:size-3.5 [&>svg:first-child]:text-icon-faint">
            <span className="font-medium text-text">{label}</span>
            <span className="text-ui-sm text-muted tabular-nums">{count}</span>
          </CollapsibleTrigger>
        </h2>
        <CollapsibleContent>
          <p className="pb-2 pl-8 text-ui-sm text-muted">{about}</p>
          {capped}
          <ul aria-label={label} className="flex flex-col gap-2 pb-3 pl-6">{children}</ul>
        </CollapsibleContent>
      </section>
    </Collapsible>
  )
}

function Rules({ workspaceID, workspaceName, client, writing, onWriting }: {
  workspaceID: string
  workspaceName: string
  client: Api
  writing: boolean
  onWriting: (writing: boolean) => void
}) {
  const actor = useSelf(workspaceID)
  const runs = useStore((s) => s.runs)
  const [fetched, setFetched] = useState<Record<string, string>>({})
  const asked = useRef(new Set<string>())
  const failed = useRef(new Set<string>())
  const runOwner = useCallback((id: string) => runs[id]?.member_id ?? fetched[id], [runs, fetched])
  const [load, setLoad] = useState<Load>({ kind: 'loading' })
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
    // An unmounted view takes no answer that was still on its way.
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
    toast.success(text)
    onWriting(false)
    void read()
  }
  const rights = (item: KnowledgeItem) => ({ decide: mayDecide(item, actor, runOwner), retract: mayRetract(item, actor, runOwner) })
  const rows = (list: KnowledgeItem[]) => list.map((item) => (
    <RuleRow key={`${item.id}@${item.version}`} item={item} rights={rights(item)} client={client} onDone={done} onReload={() => void read()} />
  ))

  const form = writing && (
    <WriteRule workspaceID={workspaceID} workspaceName={workspaceName} actor={actor} runOwner={runOwner} client={client} onDone={done} onCancel={() => onWriting(false)} />
  )
  if (load.kind === 'loading') {
    return (
      <div role="status" aria-label="Loading rules" className="flex flex-col gap-2">
        {form}
        {[0, 1, 2].map((n) => <Skeleton key={n} className="h-18 rounded-card" />)}
      </div>
    )
  }
  if (load.kind === 'failed') {
    return (
      <>
        {form}
        <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={() => void read()}>Retry</Button>}>
          {load.error}
        </Callout>
      </>
    )
  }
  const directives = load.active.filter((item) => item.directive)
  const rules = load.active.filter((item) => !item.directive)
  const activeCapped = load.active.length === listLimit
  const reviewer = load.proposed.some((item) => rights(item).decide)
  const count = (n: number, one: string) => `${n} ${n === 1 ? one : `${one}s`}`
  const proposals = load.proposed.length > 0 && (
    <Fold label="Proposals" about="Rules a collaborator or a session wrote. Sessions follow them once approved." count={load.proposed.length}
      capped={load.proposed.length === listLimit && <Capped what="proposals" />}>
      {rows(load.proposed)}
    </Fold>
  )
  return (
    <div className="flex min-w-0 flex-col gap-3">
      {form}
      <p className="text-ui-sm text-muted tabular-nums">
        {count(rules.length, 'rule')}<span className="text-icon-faint"> / </span>{count(directives.length, 'directive')}<span className="text-icon-faint"> / </span>
        <span className={reviewer ? 'text-state-needs-you' : undefined}>{`${count(load.proposed.length, 'proposal')}${reviewer ? ' waiting for you' : ''}`}</span>
      </p>
      {activeCapped && <Capped what="active rules and directives" />}
      {reviewer && proposals}
      {directives.length > 0 && (
        <Fold label="Directives" about="Temporary orders that expire within a day, such as a hold on merges. A go is a directive that lifts a hold before it expires." count={directives.length}>
          {rows(directives)}
        </Fold>
      )}
      {rules.length > 0
        ? <Fold label="Rules" about="Standing instructions every session in their scope follows." count={rules.length}>{rows(rules)}</Fold>
        : !activeCapped && <p className="px-2.5 py-4 text-ui text-muted">No active rules in this workspace.</p>}
      {!reviewer && proposals}
    </div>
  )
}

function Capped({ what }: { what: string }) {
  return (
    <p role="status" className="px-2.5 pb-2 text-ui-sm text-muted">
      Showing the newest {listLimit} {what}. Older ones are not listed: <Code>knowledge.list</Code> and <Code>cfd knowledge ls</Code> stop at {listLimit}; <Code>cfd knowledge show ID</Code> reads one by id.
    </p>
  )
}

/** Knowledge is a view of Memory; an address that names the old page opens it there. */
function KnowledgeRoute() {
  useLayoutEffect(() => redirectRoute(useStore, { name: 'memory', params: { tab: 'knowledge' } }), [])
  return null
}

registerRoute('knowledge', KnowledgeRoute)
