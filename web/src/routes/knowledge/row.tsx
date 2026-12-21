import { type ReactNode, useState } from 'react'
import { Clock } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Input } from '@/components/ui/input'
import { RelativeTime } from '@/components/ui/relative-time'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { KnowledgeItem } from '@/lib/knowledge-types'
import { memberName } from '@/lib/member-name'
import { changedSince } from '@/routes/knowledge/model'
import { useStore } from '@/store'

export interface RowRights {
  /** Approve a proposal, or edit, replace or withdraw an active rule. */
  decide: boolean
  /** Edit, reject or withdraw a proposal. */
  retract: boolean
}

type Mode = 'view' | 'edit' | 'replace' | 'withdraw'

/** A refusal in the server's words, each `<tag>` it quotes kept on one line. */
export function Refusal({ text, actions }: { text: string; actions?: ReactNode }) {
  const parts = text.split(/(<\/?[^\s<>]+>?)/)
  return (
    <Callout tone="failed" role="alert" title="Refused" actions={actions}>
      {parts.map((part, i) => (i % 2 === 1 ? <span key={i} className="whitespace-nowrap">{part}</span> : part))}
    </Callout>
  )
}

function useNames() {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const self = useStore((s) => s.info?.member.id)
  const runs = useStore((s) => s.runs)
  return {
    self,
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
  if (item.state !== 'proposed') return item.approved_by ? `Approved by ${names.member(item.approved_by)}` : 'Not approved'
  const owner = item.owner_id ?? item.author_id
  const who = owner ? `Proposed by ${names.member(owner)}` : 'Proposed'
  if (item.author_id && item.author_id !== owner) return `${who}, last edited by ${names.member(item.author_id)}`
  return item.run_id ? `${who} in session ${names.session(item.run_id)}` : who
}

function waiting(item: KnowledgeItem, names: ReturnType<typeof useNames>): string {
  if (item.scope === 'member' && item.scope_ref) return `Waiting for ${names.member(item.scope_ref)} or a workspace admin to approve it.`
  if (item.scope === 'run') return "Waiting for the session's owner or a workspace admin to approve it."
  return 'Waiting for a workspace admin to approve it.'
}

export function RuleRow({ item, rights, client, onDone, onReload }: {
  item: KnowledgeItem
  rights: RowRights
  client: Api
  onDone: (notice: string) => void
  onReload: () => void
}) {
  const names = useNames()
  const [mode, setMode] = useState<Mode>('view')
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<{ text: string; stale: boolean } | null>(null)
  const proposal = item.state === 'proposed'
  const own = proposal && item.owner_id !== undefined && item.owner_id === names.self
  const ws = item.workspace_id
  const takeBack = proposal ? (own ? 'Withdraw' : 'Reject') : 'Withdraw'

  const open = (next: Mode) => {
    setText(next === 'edit' ? item.body : '')
    setError(null)
    setMode(next)
  }
  const act = async (call: () => Promise<string>, check = false) => {
    setBusy(true)
    setError(null)
    try {
      if (check) {
        const stale = changedSince(item, (await client.knowledgeShow(ws, item.id)).item)
        if (stale) {
          setError({ text: stale, stale: true })
          return
        }
      }
      const notice = await call()
      setMode('view')
      onDone(notice)
    } catch (err) {
      setError({ text: message(err), stale: false })
    } finally {
      setBusy(false)
    }
  }
  const approve = () => act(async () => {
    await client.knowledgeActivate(ws, item.id, item.version)
    return `Approved ${item.id} at v${item.version}`
  })
  const save = () => act(async () => {
    const params = { workspace_id: ws, type: 'rule' as const, id: item.id, expected_version: item.version, text }
    const { item: next } = proposal ? await client.knowledgePropose(params) : await client.knowledgeWrite(params)
    return `Saved ${item.id} as v${next.version}`
  })
  const replace = () => act(async () => {
    const { item: go } = await client.knowledgeSupersede({ workspace_id: ws, id: item.id, text, directive: true, expires_at: item.expires_at })
    return `Replaced ${item.id} with ${go.id}`
  }, true)
  const withdraw = () => act(async () => {
    await client.knowledgeInvalidate(ws, item.id, text)
    return `${takeBack === 'Reject' ? 'Rejected' : 'Withdrew'} ${item.id}`
  }, true)

  const canEdit = proposal ? rights.retract : rights.decide
  const canTakeBack = proposal ? rights.retract : rights.decide
  const buttons = mode === 'view' && (
    <div className="flex shrink-0 flex-wrap gap-1.5">
      {proposal && rights.decide && <Button size="sm" variant="secondary" busy={busy} onClick={approve}>Approve</Button>}
      {!proposal && item.directive && rights.decide && <Button size="sm" variant="ghost" hint="Write a go: a directive that replaces this one by id and lifts it" disabled={busy} onClick={() => open('replace')}>Send a go</Button>}
      {canEdit && <Button size="sm" variant="ghost" disabled={busy} onClick={() => open('edit')}>Edit</Button>}
      {canTakeBack && <Button size="sm" variant="ghost" disabled={busy} onClick={() => open('withdraw')}>{takeBack}</Button>}
    </div>
  )

  return (
    <li>
      <article aria-labelledby={`rule-${item.id}`} className="flex min-w-0 flex-col gap-2 rounded-card bg-canvas px-3.5 py-3 shadow-card">
        <div className="flex min-w-0 flex-wrap items-start justify-between gap-x-4 gap-y-2">
          <div className="flex min-w-0 flex-[1_1_18rem] flex-col gap-1.5">
            {mode === 'edit'
              ? <Textarea aria-label="Rule text" className="max-h-64" value={text} rows={Math.min(12, text.split('\n').length + 1)} disabled={busy} onChange={(e) => setText(e.target.value)} />
              : <pre id={`rule-${item.id}`} className="font-sans text-ui break-words whitespace-pre-wrap text-text [tab-size:4]">{item.body}</pre>}
            <p className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-ui-sm text-muted">
              <Badge>{scopeLabel(item, names)}</Badge>
              {item.expires_at && <Badge><Clock aria-hidden />Expires <RelativeTime at={item.expires_at} /></Badge>}
              <span>{provenance(item, names)}</span>
              <span className="text-icon-faint">/</span>
              <span className="tabular-nums">v{item.version}</span>
              <span className="text-icon-faint">/</span>
              <span className="font-code">{item.id}</span>
            </p>
            {proposal && !rights.decide && <p className="text-ui-sm text-muted">{waiting(item, names)}</p>}
          </div>
          {buttons}
        </div>
        {mode === 'edit' && (
          <div className="flex flex-wrap gap-2">
            <Button size="sm" disabled={busy || text.trim() === '' || text === item.body} onClick={save}>{busy ? 'Saving…' : 'Save'}</Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => setMode('view')}>Cancel</Button>
          </div>
        )}
        {mode === 'replace' && (
          <div className="flex flex-col gap-2">
            <Textarea aria-label="Go" placeholder="Go: merges to main are open again." value={text} rows={2} disabled={busy} onChange={(e) => setText(e.target.value)} />
            <p className="text-ui-sm text-muted">The go replaces this directive by id, and expires when this one would have.</p>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" disabled={busy || text.trim() === ''} onClick={replace}>{busy ? 'Sending…' : 'Send a go'}</Button>
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => setMode('view')}>Cancel</Button>
            </div>
          </div>
        )}
        {mode === 'withdraw' && (
          <div className="flex flex-col gap-2">
            <Input aria-label="Reason (optional)" placeholder="Reason (optional)" value={text} disabled={busy} onChange={(e) => setText(e.target.value)} />
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="danger" disabled={busy} onClick={withdraw}>{takeBack}</Button>
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => setMode('view')}>Cancel</Button>
            </div>
          </div>
        )}
        {error && <Refusal text={error.text} actions={error.stale && <Button size="sm" variant="secondary" onClick={() => { setError(null); setMode('view'); onReload() }}>Reload</Button>} />}
      </article>
    </li>
  )
}
