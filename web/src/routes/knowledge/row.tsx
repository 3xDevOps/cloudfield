import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { KnowledgeItem } from '@/lib/knowledge-types'
import { memberName } from '@/lib/member-name'
import { useStore } from '@/store'

export interface RowRights {
  /** Approve a proposal, or edit, lift or withdraw an active rule. */
  decide: boolean
  /** Edit or reject a proposal. */
  retract: boolean
}

type Mode = 'view' | 'edit' | 'lift' | 'withdraw'

function useNames() {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const self = useStore((s) => s.info?.member.id)
  const runs = useStore((s) => s.runs)
  return {
    member: (id: string) => (id === self ? 'you' : memberName({ members, mergedInto }, id)),
    session: (id: string) => runs[id]?.title || id,
  }
}

function scopeLabel(item: KnowledgeItem, names: ReturnType<typeof useNames>): string {
  const ref = item.scope_ref ?? ''
  switch (item.scope) {
    case 'workspace': return 'Whole workspace'
    case 'repository': return `Repository ${ref}`
    case 'path': return `Paths ${ref.split('\n').join(', ')}`
    case 'member': return ref ? `Sessions of ${names.member(ref)}` : 'Member'
    case 'run': return `Session ${names.session(ref)}`
  }
}

function provenance(item: KnowledgeItem, names: ReturnType<typeof useNames>): string {
  if (item.state === 'proposed') {
    const who = item.author_id ? `Proposed by ${names.member(item.author_id)}` : 'Proposed'
    return item.run_id ? `${who} in session ${names.session(item.run_id)}` : who
  }
  return item.approved_by ? `Approved by ${names.member(item.approved_by)}` : 'Not approved'
}

export function RuleRow({ item, rights, client, onDone }: {
  item: KnowledgeItem
  rights: RowRights
  client: Api
  onDone: (notice: string) => void
}) {
  const names = useNames()
  const [mode, setMode] = useState<Mode>('view')
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const proposal = item.state === 'proposed'
  const ws = item.workspace_id

  const open = (next: Mode) => {
    setText(next === 'edit' ? item.body : '')
    setError(null)
    setMode(next)
  }
  const act = async (call: () => Promise<string>) => {
    setBusy(true)
    setError(null)
    try {
      const notice = await call()
      setMode('view')
      onDone(notice)
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  const approve = () => act(async () => {
    await client.knowledgeActivate(ws, item.id, item.version)
    return `Approved ${item.id} at v${item.version}`
  })
  const save = () => act(async () => {
    const { item: next } = await client.knowledgeWrite({ workspace_id: ws, type: 'rule', id: item.id, expected_version: item.version, text })
    return `Saved ${item.id} as v${next.version}`
  })
  const lift = () => act(async () => {
    const { item: go } = await client.knowledgeSupersede({ workspace_id: ws, id: item.id, text, directive: true, expires_at: item.expires_at })
    return `Lifted ${item.id}; ${go.id} replaces it`
  })
  const withdraw = () => act(async () => {
    await client.knowledgeInvalidate(ws, item.id, text)
    return `${proposal ? 'Rejected' : 'Withdrew'} ${item.id}`
  })

  const canEdit = proposal ? rights.retract : rights.decide
  const buttons = mode === 'view' && (
    <div className="flex shrink-0 flex-wrap gap-1">
      {proposal && rights.decide && <Button size="sm" variant="secondary" disabled={busy} onClick={approve}>Approve</Button>}
      {!proposal && item.directive && rights.decide && <Button size="sm" variant="secondary" disabled={busy} onClick={() => open('lift')}>Lift hold</Button>}
      {canEdit && <Button size="sm" variant="ghost" disabled={busy} onClick={() => open('edit')}>Edit</Button>}
      {(proposal ? rights.retract : rights.decide) && (
        <Button size="sm" variant="ghost" disabled={busy} onClick={() => open('withdraw')}>{proposal ? 'Reject' : 'Withdraw'}</Button>
      )}
    </div>
  )

  return (
    <li>
      <article aria-labelledby={`rule-${item.id}`} className="flex min-w-0 flex-col gap-2 px-4 py-3">
        <div className="flex min-w-0 flex-wrap items-start justify-between gap-x-4 gap-y-2">
          <div className="flex min-w-0 flex-[1_1_18rem] flex-col gap-1">
            {mode === 'edit'
              ? <Textarea aria-label="Rule text" value={text} rows={Math.min(12, text.split('\n').length + 1)} disabled={busy} onChange={(e) => setText(e.target.value)} />
              : <p id={`rule-${item.id}`} className="text-ui break-words whitespace-pre-wrap text-text [tab-size:4]">{item.body}</p>}
            <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-ui-sm text-muted">
              {item.directive && <Badge tone="held">Directive</Badge>}
              <Badge>{scopeLabel(item, names)}</Badge>
              <span>v{item.version}</span>
              <span>· {provenance(item, names)}</span>
              {item.expires_at && <span>· Expires <time dateTime={item.expires_at}>{new Date(item.expires_at).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })}</time></span>}
              <span className="font-code">· {item.id}</span>
            </p>
          </div>
          {buttons}
        </div>
        {mode === 'edit' && (
          <div className="flex flex-wrap gap-2">
            <Button size="sm" disabled={busy || text.trim() === '' || text === item.body} onClick={save}>{busy ? 'Saving…' : 'Save'}</Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => setMode('view')}>Cancel</Button>
          </div>
        )}
        {mode === 'lift' && (
          <div className="flex flex-col gap-2">
            <Textarea aria-label="Go" placeholder="Go: merges to main are open again." value={text} rows={2} disabled={busy} onChange={(e) => setText(e.target.value)} />
            <p className="text-ui-sm text-muted">The go replaces this directive by id and expires when it would have.</p>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" disabled={busy || text.trim() === ''} onClick={lift}>{busy ? 'Lifting…' : 'Lift hold'}</Button>
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => setMode('view')}>Cancel</Button>
            </div>
          </div>
        )}
        {mode === 'withdraw' && (
          <div className="flex flex-col gap-2">
            <Input aria-label="Reason (optional)" placeholder="Reason (optional)" value={text} disabled={busy} onChange={(e) => setText(e.target.value)} />
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="danger" disabled={busy} onClick={withdraw}>{proposal ? 'Reject' : 'Withdraw'}</Button>
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => setMode('view')}>Cancel</Button>
            </div>
          </div>
        )}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
      </article>
    </li>
  )
}
