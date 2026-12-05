import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { KnowledgeScope } from '@/lib/knowledge-types'
import { directiveHours } from '@/routes/knowledge/model'

const scopes: { value: KnowledgeScope; label: string; ref?: string }[] = [
  { value: 'workspace', label: 'Whole workspace' },
  { value: 'repository', label: 'One repository', ref: 'Repository name' },
  { value: 'path', label: 'Paths', ref: 'Globs, one per line' },
  { value: 'member', label: 'My sessions' },
  { value: 'run', label: 'One session', ref: 'Session id' },
]

/** knowledge.write: active at once for whoever may make the scope active, a
 * proposal for anyone else, as the server decides. */
export function WriteRule({ workspaceID, client, onDone, onCancel }: {
  workspaceID: string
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

  const write = async () => {
    setBusy(true)
    setError(null)
    try {
      const { item } = await client.knowledgeWrite({
        workspace_id: workspaceID,
        type: 'rule',
        text,
        scope,
        ...(refLabel ? { scope_ref: ref } : {}),
        ...(directive ? { directive: true, expires_at: new Date(Date.now() + Number(hours) * 3_600_000).toISOString() } : {}),
      })
      onDone(item.state === 'proposed' ? `Proposed ${item.id}; it waits for a person who may make it active` : `Wrote ${item.id}`)
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section aria-label="Write a rule" className="flex shrink-0 flex-col gap-3 border-b border-seam px-4 py-3">
      <FormField label="Rule">
        <Textarea value={text} rows={4} disabled={busy} placeholder="What every session in this scope must or must not do." onChange={(e) => setText(e.target.value)} />
      </FormField>
      <div className="flex flex-wrap items-end gap-3">
        <div className="flex flex-col gap-1">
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
          Directive: expires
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
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      <div className="flex flex-wrap gap-2">
        <Button disabled={busy || text.trim() === ''} onClick={write}>{busy ? 'Writing…' : 'Write rule'}</Button>
        <Button variant="ghost" disabled={busy} onClick={onCancel}>Cancel</Button>
      </div>
    </section>
  )
}
