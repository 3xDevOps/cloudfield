import { useId, useRef, useState } from 'react'
import { Check, TriangleAlert } from '@/components/icons'
import { ToolName, toolName } from '@/components/templates/tool-name'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FailureCallout } from '@/components/ui/failure-callout'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { RelativeTime } from '@/components/ui/relative-time'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { StatusMark } from '@/components/ui/status-dot'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import { isAdminRole } from '@/lib/permissions'
import type { Template, Trigger, TriggerProvider } from '@/lib/types'
import { disconnectText, SetupGuide, Step, testHint, toolSteps } from '@/routes/templates/trigger-steps'
import type { Triggers } from '@/routes/templates/triggers'
import { useStore } from '@/store'
import { useWorkspaceRole } from '@/store/hooks'

const maxHourly = 60

/** Connects a tool to a template and walks through the tool's side of it, or changes a connection that exists. */
export function TriggerDialog({
  client, workspaceID, provider, template, suggested, templates, triggers, onNewTemplate, onClose,
}: {
  client: Api
  workspaceID: string
  provider: TriggerProvider
  /** The template it launches already; a person picks one without it, starting from `suggested`. */
  template?: string
  suggested?: string
  templates: Template[]
  triggers: Triggers
  onNewTemplate?: () => void
  onClose: () => void
}) {
  const name = provider === 'other' ? 'another tool' : toolName(provider)
  const mine = triggers.list.filter((t) => t.provider === provider)
  const [picked, setPicked] = useState(template ?? suggested ?? templates.find((t) => !mine.some((g) => g.template === t.name))?.name ?? templates[0]?.name ?? '')
  const [open, setOpen] = useState(template)
  // The list is read again every few seconds; a save's own answer shows before the next read has it.
  const [saved, setSaved] = useState<Trigger>()
  const [made, setMade] = useState<string>()
  const [busy, setBusy] = useState<string>()
  const [error, setError] = useState<string>()
  const [removing, setRemoving] = useState(false)
  const known = mine.find((t) => t.template === open)
  const trigger = open === undefined ? undefined : known && saved?.id === known.id ? { ...saved, last_request_at: known.last_request_at } : known ?? saved
  const admin = isAdminRole(useWorkspaceRole(workspaceID))
  const owner = useStore((s) => (trigger && trigger.member_id !== s.info?.member.id ? memberName(s, trigger.member_id) : undefined))

  const act = async (what: string, action: () => Promise<void>) => {
    setBusy(what)
    setError(undefined)
    try {
      await action()
      await triggers.reload()
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(undefined)
    }
  }
  const save = (what: string, target: string, change: { hourly_limit?: number; secret?: string; new_key?: boolean } = {}) => act(what, async () => {
    const result = await client.triggerSave({ workspace_id: workspaceID, template: target, provider, ...change })
    setSaved(result.trigger)
    if (result.key) setMade(result.key)
    setOpen(target)
  })

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent size="lg" className="grid-rows-[auto_minmax(6rem,1fr)_auto]">
        <DialogHeader>
          <DialogTitle className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
            <ToolName provider={provider} />
            <span className="min-w-0 truncate">{trigger ? <>launches {trigger.template}</> : 'launches a template'}</span>
          </DialogTitle>
          <DialogDescription>
            {owner ? `${owner} connected it. Each problem ${name} reports starts a session as ${owner}.` : trigger ? <>Follow these steps in {name}. <SetupGuide provider={provider} /></> : `Each problem ${name} reports starts a session, as you, with what it sent.`}
          </DialogDescription>
        </DialogHeader>
        <div className="-mx-1 flex min-h-0 min-w-0 flex-col gap-4 overflow-y-auto overscroll-contain px-1 py-0.5">
          {trigger && owner ? (
            <div className="flex flex-col gap-1.5 rounded-card bg-soft px-3 py-2.5 text-ui text-text">
              {admin ? (
                <>
                  <p>To change it, make it yours. Its sessions then run as you.</p>
                  {!trigger.needs_secret && <p className="text-ui-sm text-muted">The {trigger.signs ? 'secret' : 'key'} {owner} saved stops working at once, so {name} launches nothing until you {trigger.signs ? 'save a new secret here' : 'give it the new key'}.</p>}
                </>
              ) : <p>Only {owner} or a workspace admin can change it.</p>}
            </div>
          ) : trigger ? (
            <Setup key={trigger.id} trigger={trigger} made={made} busy={busy} onSave={(what, change) => void save(what, trigger.template, change)} />
          ) : (
            <Pick templates={templates} value={picked} onPick={setPicked} connected={mine.map((t) => t.template)} onNewTemplate={onNewTemplate} />
          )}
          {error && <FailureCallout error={error} />}
        </div>
        <DialogFooter>
          {trigger && (!owner || admin) && <Button variant="ghost" className="md:mr-auto" disabled={!!busy} onClick={() => setRemoving(true)}>Disconnect…</Button>}
          {trigger && owner && admin && <Button variant="secondary" busy={busy === 'claim'} onClick={() => void save('claim', trigger.template)}>Make it mine</Button>}
          {trigger ? <Button onClick={onClose}>Done</Button> : (
            <>
              <Button variant="secondary" onClick={onClose}>Cancel</Button>
              <Button disabled={!picked} busy={busy === 'connect'} onClick={() => (mine.some((t) => t.template === picked) ? setOpen(picked) : void save('connect', picked))}>
                {mine.some((t) => t.template === picked) ? 'Open' : 'Connect'}
              </Button>
            </>
          )}
        </DialogFooter>
        {removing && trigger && (
          <AlertDialog open onOpenChange={setRemoving}>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>Disconnect {name}?</AlertDialogTitle>
                <AlertDialogDescription>{disconnectText(trigger)}</AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>Cancel</AlertDialogCancel>
                <AlertDialogAction variant="danger" onClick={() => void act('remove', async () => {
                  await client.triggerDelete(workspaceID, trigger.id)
                  onClose()
                })}>Disconnect</AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        )}
      </DialogContent>
    </Dialog>
  )
}

function Pick({ templates, value, connected, onPick, onNewTemplate }: {
  templates: Template[]
  value: string
  connected: string[]
  onPick: (name: string) => void
  onNewTemplate?: () => void
}) {
  const task = templates.find((t) => t.name === value)?.task
  if (!templates.length) {
    return (
      <div className="flex flex-col items-start gap-3">
        <p className="text-ui text-muted">Save a template first. Its task says what the agent does with a problem, such as finding the cause or fixing, merging and deploying.</p>
        {onNewTemplate && <Button variant="secondary" onClick={onNewTemplate}>New template</Button>}
      </div>
    )
  }
  return (
    <>
      <FormField label="Template">
        <Select value={value} onValueChange={onPick}>
          <SelectTrigger aria-label="Template"><SelectValue /></SelectTrigger>
          <SelectContent>
            {templates.map((t) => <SelectItem key={t.name} value={t.name}>{t.name}{connected.includes(t.name) && ' (connected)'}</SelectItem>)}
          </SelectContent>
        </Select>
      </FormField>
      {task && (
        <div className="flex flex-col gap-1.5 rounded-card bg-soft px-3 py-2.5">
          <p className="text-ui break-words whitespace-pre-wrap text-text">{task}</p>
          <p className="text-ui-sm text-muted">The task decides how far the agent goes. What the tool sent is added under it.</p>
        </div>
      )}
    </>
  )
}

function Setup({ trigger, made, busy, onSave }: {
  trigger: Trigger
  made?: string
  busy?: string
  onSave: (what: string, change: { hourly_limit?: number; secret?: string; new_key?: boolean }) => void
}) {
  const id = useId()
  const [secret, setSecret] = useState('')
  const [limit, setLimit] = useState(String(trigger.hourly_limit))
  const opened = useRef(trigger.last_request_at)
  const hourly = Number(limit)
  const valid = Number.isInteger(hourly) && hourly >= 1 && hourly <= maxHourly
  const secretField = (
    <form
      className="flex min-w-0 items-center gap-2"
      onSubmit={(e) => {
        e.preventDefault()
        onSave('secret', { secret })
        setSecret('')
      }}
    >
      <Input type="password" autoComplete="off" aria-label="Signing secret" placeholder={trigger.needs_secret ? 'Signing secret' : 'Saved. Paste a new one to replace it'} value={secret} onChange={(e) => setSecret(e.target.value)} />
      <Button type="submit" variant="secondary" disabled={!secret.trim()} busy={busy === 'secret'}>Save</Button>
    </form>
  )
  const fresh = trigger.last_request_at !== opened.current
  return (
    <>
      <ol className="flex min-w-0 flex-col gap-4">
        {toolSteps(trigger, made, secretField).map((step, i) => <Step key={i} n={i + 1} title={step.title}>{step.body}</Step>)}
      </ol>
      <p role="status" className="flex min-w-0 items-center gap-2.5 rounded-card bg-soft px-3 py-2.5 text-ui text-text">
        {trigger.needs_secret ? (
          <><TriangleAlert aria-hidden className="size-4 shrink-0 text-state-needs-you" />It refuses every request until you save the secret.</>
        ) : fresh || trigger.last_request_at ? (
          <><Check aria-hidden className="size-4 shrink-0 text-state-done" /><span>{fresh ? 'Connected. A request arrived' : 'Connected. Last request'} <RelativeTime at={trigger.last_request_at!} />.</span></>
        ) : (
          <><StatusMark tone="working" size={16} />Listening for the first request. {testHint[trigger.provider]}</>
        )}
      </p>
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-2 text-ui-sm text-muted">
        <form
          className="flex min-w-0 flex-wrap items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (valid && hourly !== trigger.hourly_limit) onSave('limit', { hourly_limit: hourly })
          }}
        >
          <label htmlFor={id}>At most</label>
          <Input id={id} inputMode="numeric" className="h-7 w-12 text-center" value={limit} aria-invalid={!valid || undefined} onChange={(e) => setLimit(e.target.value)} />
          <span>{valid ? 'sessions an hour' : `sessions an hour, 1 to ${maxHourly}`}</span>
          {valid && hourly !== trigger.hourly_limit && <Button type="submit" size="sm" variant="secondary" busy={busy === 'limit'}>Save</Button>}
        </form>
        {!trigger.signs && <Button variant="quiet" size="sm" busy={busy === 'key'} onClick={() => onSave('key', { new_key: true })}>New key, and stop the old one</Button>}
      </div>
    </>
  )
}
