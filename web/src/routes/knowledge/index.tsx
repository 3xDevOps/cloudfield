import { useCallback, useEffect, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { Plus } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { SectionLabel } from '@/components/ui/section-label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { KnowledgeItem } from '@/lib/knowledge-types'
import { allowed } from '@/lib/permissions'
import { mayDecide, mayRetract } from '@/routes/knowledge/model'
import { RuleRow } from '@/routes/knowledge/row'
import { WriteRule } from '@/routes/knowledge/write-rule'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'

type Load = { kind: 'loading' } | { kind: 'failed'; error: string } | { kind: 'ready'; active: KnowledgeItem[]; proposed: KnowledgeItem[] }

export function KnowledgeRoute({ client = api }: RouteProps & { client?: Api }) {
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const workspaces = useStore(useShallow((s) => Object.values(s.workspaces).filter((w) => w.knowledge === true)))
  const [picked, setPicked] = useState<string | null>(null)
  const workspaceID = (picked && workspaces.some((w) => w.id === picked) && picked)
    || workspaces.find((w) => w.id === activeWorkspace)?.id || workspaces[0]?.id || ''

  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader
        title="Knowledge"
        actions={workspaces.length > 1 && (
          <Select value={workspaceID} onValueChange={setPicked}>
            <SelectTrigger aria-label="Workspace" className="w-40 max-w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {workspaces.map((w) => <SelectItem key={w.id} value={w.id}>{w.name}</SelectItem>)}
            </SelectContent>
          </Select>
        )}
      />
      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto sm:px-6 sm:py-4">
        <Tabs value="rules" className="mx-auto flex w-full max-w-3xl flex-col">
          <TabsList aria-label="Knowledge" className="px-4 sm:px-0">
            <TabsTrigger value="rules">Rules</TabsTrigger>
          </TabsList>
          <TabsContent value="rules">
            {workspaceID && <RulesTab key={workspaceID} workspaceID={workspaceID} client={client} />}
          </TabsContent>
        </Tabs>
      </div>
    </div>
  )
}

function RulesTab({ workspaceID, client }: { workspaceID: string; client: Api }) {
  const actor = useSelf(workspaceID)
  const runs = useStore((s) => s.runs)
  const runOwner = useCallback((id: string) => runs[id]?.member_id, [runs])
  const [load, setLoad] = useState<Load>({ kind: 'loading' })
  const [writing, setWriting] = useState(false)
  const [notice, setNotice] = useState('')

  const read = useCallback(async () => {
    try {
      const [active, proposed] = await Promise.all([client.knowledgeRules(workspaceID, 'active'), client.knowledgeRules(workspaceID, 'proposed')])
      setLoad({ kind: 'ready', active: active.items, proposed: proposed.items })
    } catch (err) {
      setLoad({ kind: 'failed', error: message(err) })
    }
  }, [client, workspaceID])
  useEffect(() => { void read() }, [read])

  const done = (text: string) => {
    setNotice(text)
    setWriting(false)
    void read()
  }
  const rights = (item: KnowledgeItem) => ({ decide: mayDecide(item, actor, runOwner), retract: mayRetract(item, actor, runOwner) })
  const section = (label: string, items: KnowledgeItem[]) => (
    <section aria-label={label} className="flex flex-col">
      <SectionLabel as="h2" className="px-4 pt-3 pb-1">{label}</SectionLabel>
      <ul aria-label={label} className="divide-y divide-seam">
        {items.map((item) => <RuleRow key={`${item.id}@${item.version}`} item={item} rights={rights(item)} client={client} onDone={done} />)}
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
  return (
    <div className="mt-3 flex flex-col bg-canvas sm:rounded-panel sm:border sm:border-seam">
      {writing
        ? <WriteRule workspaceID={workspaceID} client={client} onDone={done} onCancel={() => setWriting(false)} />
        : allowed('push', actor) && (
          <div className="flex items-center justify-between gap-3 border-b border-seam px-4 py-2">
            <p role="status" className="min-w-0 text-ui-sm text-muted">{notice}</p>
            <Button size="sm" onClick={() => setWriting(true)}><Plus aria-hidden />Write rule</Button>
          </div>
        )}
      {directives.length > 0 && section('Directives', directives)}
      {rules.length > 0 ? section('Rules', rules) : <p className="px-4 py-6 text-ui text-muted">No active rules in this workspace.</p>}
      {load.proposed.length > 0 && section('Proposals', load.proposed)}
    </div>
  )
}

registerRoute('knowledge', KnowledgeRoute)
