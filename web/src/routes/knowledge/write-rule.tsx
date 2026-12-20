import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { KnowledgeScope } from '@/lib/knowledge-types'
import type { Actor } from '@/lib/permissions'
import { directiveHours, mayDecide } from '@/routes/knowledge/model'
import { Refusal } from '@/routes/knowledge/row'

const scopes: { value: KnowledgeScope; label: string; ref?: string }[] = [
  { value: 'workspace', label: 'Whole workspace' },
  { value: 'repository', label: 'One repository', ref: 'Repository name' },
  { value: 'path', label: 'Paths', ref: 'Globs, one per line' },
  { value: 'member', label: 'My sessions' },
  { value: 'run', label: 'One session', ref: 'Session id' },
]

/** knowledge.write for whoever the page knows may make the scope active,
 * knowledge.propose otherwise: a rule the page offered as a proposal never
 * goes live because the page lacked a session's owner. */
export function WriteRule({ workspaceID, workspaceName, actor, runOwner, client, onDone, onCancel }: {
  workspaceID: string
  workspaceName: string
  actor: Actor
  runOwner: (id: string) => string | undefined
  client: Api
  onDone: (notice: string) => void
  onCancel: () => void
}) {
  const [text, setText] = useState('')
  const [scope, setScope] = useState<KnowledgeScope>('workspace')
  const [ref, setRef] = useState('')
  const [directive, setDirective] = useState(false)
  const [hours, setHours] = useState('4')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const refLabel = scopes.find((s) => s.value === scope)?.ref
  const [owners, setOwners] = useState<Record<string, string>>({})
  const [failed, setFailed] = useState('')
  const session = scope === 'run' ? ref.trim() : ''
  // A failed id is not asked again on run events, only once it is typed anew.
  if (failed !== '' && failed !== session) setFailed('')
  const known = session ? runOwner(session) ?? owners[session] : undefined
  useEffect(() => {
    if (!session || known !== undefined || session === failed) return
    const timer = setTimeout(() => {
      client.runGet(session).then((run) => setOwners((o) => ({ ...o, [session]: run.member_id })), () => setFailed(session))
    }, 300)
    return () => clearTimeout(timer)
  }, [session, known, failed, client])
  const writes = actor.role !== null && mayDecide({ scope, scope_ref: scope === 'run' ? session : ref }, actor, (id) => runOwner(id) ?? owners[id])
  const verb = writes ? 'Write rule' : 'Propose rule'

  const write = async () => {
    setBusy(true)
    setError(null)
    try {
      const send = writes ? client.knowledgeWrite : client.knowledgePropose
      const { item } = await send({
        workspace_id: workspaceID,
        type: 'rule',
        text,
        scope,
        ...(refLabel ? { scope_ref: scope === 'run' ? session : ref } : {}),
        ...(directive ? { directive: true, expires_at: new Date(Date.now() + Number(hours) * 3_600_000).toISOString() } : {}),
      })
      onDone(item.state === 'proposed' ? `Proposed ${item.id}; a person who may make it active approves it` : `Wrote ${item.id}`)
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(next) => !next && !busy && onCancel()}>
      <DialogContent size="lg" onInteractOutside={(event) => event.preventDefault()}>
        <DialogHeader>
          <DialogTitle>{writes ? 'Write a rule' : 'Propose a rule'}</DialogTitle>
          <DialogDescription>
            In workspace <span className="font-medium text-text">{workspaceName}</span>
            {!writes && '. A workspace admin approves it before sessions follow it.'}
          </DialogDescription>
        </DialogHeader>
        <div className="flex min-w-0 flex-col gap-4">
          <FormField label="Rule">
            <Textarea aria-invalid={error ? true : undefined} value={text} rows={4} disabled={busy} placeholder="What every session in this scope must or must not do." onChange={(e) => setText(e.target.value)} />
          </FormField>
          <div className="flex flex-wrap items-end gap-3">
            <div className="flex flex-col gap-1.5">
              <Label>Applies to</Label>
              <Select value={scope} onValueChange={(next) => { setScope(next as KnowledgeScope); setRef('') }} disabled={busy}>
                <SelectTrigger aria-label="Applies to" className="w-44">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {scopes.map((s) => <SelectItem key={s.value} value={s.value}>{s.label}</SelectItem>)}
                </SelectContent>
              </Select>
            </div>
            {refLabel && scope !== 'path' && (
              <FormField label={refLabel} className="min-w-44 flex-1">
                <Input value={ref} disabled={busy} onChange={(e) => setRef(e.target.value)} />
              </FormField>
            )}
          </div>
          {scope === 'path' && (
            <FormField label="Globs, one per line">
              <Textarea value={ref} rows={2} disabled={busy} placeholder="internal/scheduler/**" onChange={(e) => setRef(e.target.value)} />
            </FormField>
          )}
          <div className="flex flex-wrap items-center gap-3">
            <Label className="flex items-center gap-2 font-normal">
              <Checkbox checked={directive} disabled={busy} onCheckedChange={(next) => setDirective(next === true)} />
              Make it a directive that expires
            </Label>
            <Select value={hours} onValueChange={setHours} disabled={busy || !directive}>
              <SelectTrigger aria-label="Expires in" className="w-28">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {directiveHours.map((h) => <SelectItem key={h} value={String(h)}>in {h} {h === 1 ? 'hour' : 'hours'}</SelectItem>)}
              </SelectContent>
            </Select>
          </div>
          {error && <Refusal text={error} />}
        </div>
        <DialogFooter>
          <Button variant="secondary" disabled={busy} onClick={onCancel}>Cancel</Button>
          <Button busy={busy} disabled={text.trim() === ''} onClick={write}>{verb}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
