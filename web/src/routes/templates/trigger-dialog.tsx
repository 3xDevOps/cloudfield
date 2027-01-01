import { type ReactNode, useId, useRef, useState } from 'react'
import { Check, TriangleAlert } from '@/components/icons'
import { ToolName, toolInWords } from '@/components/templates/tool-name'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FailureCallout } from '@/components/ui/failure-callout'
import { FormField } from '@/components/ui/form-field'
import { InsetList } from '@/components/ui/inset-list'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { RelativeTime } from '@/components/ui/relative-time'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { StatusMark } from '@/components/ui/status-dot'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import { isAdminRole } from '@/lib/permissions'
import type { Template, Trigger, TriggerProvider } from '@/lib/types'
import { TriggerRow } from '@/routes/templates/trigger-panel'
import { secretName, SetupGuide, Step, testHint, toolSteps } from '@/routes/templates/trigger-steps'
import type { Triggers } from '@/routes/templates/triggers'
import { useStore } from '@/store'
import { useWorkspaceRole } from '@/store/hooks'

const maxHourly = 60

/** Connects a tool to a template and walks through the tool's side of it, or changes a connection that exists. */
export function TriggerDialog({
  client, workspaceID, provider, template, templates, triggers, onNewTemplate, onClose,
}: {
  client: Api
  workspaceID: string
  provider: TriggerProvider
  /** The template the dialog was opened from; without it a person picks one. */
  template?: string
  templates: Template[]
  triggers: Triggers
  onNewTemplate?: () => void
  onClose: () => void
}) {
  const id = useId()
  const name = toolInWords(provider)
  const mine = triggers.list.filter((t) => t.provider === provider)
  const free = templates.filter((t) => !mine.some((g) => g.template === t.name))
  const [open, setOpen] = useState(mine.some((t) => t.template === template) ? template : undefined)
  const [adding, setAdding] = useState(!!template || !mine.length)
  const [picked, setPicked] = useState(template ?? '')
  // A save's own answer shows until the next read of the list, which has whatever else changed since.
  const [saved, setSaved] = useState<{ trigger: Trigger; list: Trigger[] }>()
  const [made, setMade] = useState<string>()
  const [secret, setSecret] = useState('')
  const [limit, setLimit] = useState<string>()
  const [busy, setBusy] = useState<string>()
  const [error, setError] = useState<string>()
  const trigger = open === undefined ? undefined : saved?.list === triggers.list ? saved.trigger : mine.find((t) => t.template === open)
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
  const save = (what: string, target: string, change: { hourly_limit?: number; secret?: string; new_key?: boolean; take_over?: boolean } = {}) => void act(what, async () => {
    const result = await client.triggerSave({ workspace_id: workspaceID, template: target, provider, ...change })
    setSaved({ trigger: result.trigger, list: triggers.list })
    if (result.key) setMade(result.key)
    if (change.secret) setSecret('')
    if (change.hourly_limit) setLimit(undefined)
    setOpen(target)
  })
  const disconnect = (target: Trigger) => void act('remove', async () => {
    await client.triggerDelete(workspaceID, target.id)
    onClose()
  })

  const hourly = Number(limit ?? trigger?.hourly_limit)
  const valid = Number.isInteger(hourly) && hourly >= 1 && hourly <= maxHourly
  const draft = {
    ...(secret.trim() && { secret: secret.trim() }),
    ...(limit !== undefined && hourly !== trigger?.hourly_limit && { hourly_limit: hourly }),
  }
  const dirty = Object.keys(draft).length > 0

  const view = (): { title: string; about: ReactNode; body: ReactNode; actions: ReactNode } => {
    const done = <Button onClick={onClose}>Done</Button>
    if (!trigger && !adding && mine.length) {
      return {
        title: `launches ${mine.length} template${mine.length === 1 ? '' : 's'}`,
        about: 'Each template has an address and a key of its own.',
        body: <InsetList>{mine.map((t) => <TriggerRow key={t.id} trigger={t} onOpen={() => setOpen(t.template)}><span className="min-w-0 truncate text-ui font-medium text-text">{t.template}</span></TriggerRow>)}</InsetList>,
        actions: <>{free.length > 0 && !triggers.unavailable && <Button variant="secondary" onClick={() => setAdding(true)}>Connect another template</Button>}{done}</>,
      }
    }
    if (!trigger) {
      return {
        title: 'launches a template',
        about: `Each problem ${name} reports starts an agent, as you, with what it sent.`,
        body: <Pick templates={free} value={picked} onPick={setPicked} onNewTemplate={templates.length ? undefined : onNewTemplate} />,
        actions: (
          <>
            <Button variant="secondary" onClick={onClose}>Cancel</Button>
            <Button disabled={!picked} busy={busy === 'connect'} onClick={() => save('connect', picked)}>Connect</Button>
          </>
        ),
      }
    }
    const remove = (!owner || admin) && (
      <Confirm
        label="Disconnect…"
        variant="ghost"
        className="md:mr-auto"
        busy={busy === 'remove'}
        title={`Disconnect ${name}?`}
        body={`Its requests no longer launch ${trigger.template}. The address stops working and the recent requests are deleted. Sessions it started stay.`}
        action="Disconnect"
        danger
        onConfirm={() => disconnect(trigger)}
      />
    )
    const title = `launches ${trigger.template}`
    if (triggers.unavailable) {
      return { title, about: 'No tool can reach this server now.', body: <p className="text-ui break-words text-text">{triggers.unavailable}</p>, actions: <>{remove}{done}</> }
    }
    if (owner) {
      return {
        title,
        about: `${owner} connected it. Each problem ${name} reports starts a session as ${owner}.`,
        body: (
          <div className="flex flex-col gap-1.5 rounded-card bg-soft px-3 py-2.5 text-ui text-text">
            {admin ? (
              <>
                <p>To change it, make it yours. Its sessions then run as you.</p>
                <Risk template={templates.find((t) => t.name === trigger.template)} />
                {!trigger.needs_secret && <p className="text-ui-sm text-muted">The {trigger.signs ? 'secret' : 'key'} {owner} saved stops working at once, so {name} launches nothing until you {trigger.signs ? 'save a new secret here' : 'give it the new key'}.</p>}
              </>
            ) : <p>Only {owner} or a workspace admin can change it.</p>}
          </div>
        ),
        actions: <>{remove}{admin && <Button variant="secondary" busy={busy === 'claim'} onClick={() => save('claim', trigger.template, { take_over: true })}>Make it mine</Button>}{done}</>,
      }
    }
    return {
      title,
      about: <>Follow these steps in {name}. <SetupGuide provider={provider} /></>,
      body: (
        <form
          id={id}
          className="contents"
          onSubmit={(e) => {
            e.preventDefault()
            if (dirty && valid) save('save', trigger.template, draft)
          }}
        >
          <Setup trigger={trigger} made={made} secret={secret} onSecret={setSecret} newKey={(
            <Confirm
              label="New key…"
              variant="secondary"
              busy={busy === 'key'}
              title="Make a new key?"
              body={`The old one stops at once. ${trigger.template} launches on nothing from ${name} until you give it the new one.`}
              action="Make new key"
              onConfirm={() => save('key', trigger.template, { new_key: true })}
            />
          )} />
          <label className="flex min-w-0 flex-wrap items-center gap-2 text-ui-sm text-muted">
            At most
            <Input inputMode="numeric" aria-label="Most sessions an hour" className="h-7 w-12 text-center" value={limit ?? trigger.hourly_limit} aria-invalid={!valid || undefined} onChange={(e) => setLimit(e.target.value)} />
            {valid ? 'sessions an hour' : `sessions an hour, 1 to ${maxHourly}`}
          </label>
        </form>
      ),
      actions: (
        <>
          {remove}
          {dirty ? <Button type="submit" form={id} disabled={!valid} busy={busy === 'save'}>Save</Button>
            : trigger.needs_secret ? <Button variant="secondary" onClick={onClose}>Finish later</Button> : done}
        </>
      ),
    }
  }
  const { title, about, body, actions } = view()

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent size="lg" className="grid-rows-[auto_minmax(6rem,1fr)_auto]">
        <DialogHeader>
          <DialogTitle className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
            <ToolName provider={provider} className="text-title" />
            <span className="min-w-0 truncate">{title}</span>
          </DialogTitle>
          <DialogDescription>{about}</DialogDescription>
        </DialogHeader>
        <div className="-mx-1 flex min-h-0 min-w-0 flex-col gap-4 overflow-y-auto overscroll-contain px-1 py-0.5">
          {body}
          {error && <FailureCallout error={error} />}
        </div>
        <DialogFooter>{actions}</DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** A second step under its button, since a dialog may not open over a dialog. */
function Confirm({ label, variant, className, busy, title, body, action, danger, onConfirm }: {
  label: string
  variant: 'ghost' | 'secondary'
  className?: string
  busy: boolean
  title: string
  body: string
  action: string
  danger?: boolean
  onConfirm: () => void
}) {
  const [open, setOpen] = useState(false)
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild><Button type="button" size={variant === 'secondary' ? 'sm' : undefined} variant={variant} className={className} busy={busy}>{label}</Button></PopoverTrigger>
      <PopoverContent aria-label={title} className="flex w-86 max-w-[calc(100vw-16px)] flex-col gap-3 px-3.5 pt-3.25 pb-3">
        <div className="flex flex-col gap-1">
          <p className="font-medium text-text">{title}</p>
          <p className="text-ui-sm text-muted">{body}</p>
        </div>
        <div className="flex justify-end gap-2">
          <Button type="button" size="sm" variant="secondary" onClick={() => setOpen(false)}>Cancel</Button>
          <Button
            type="button"
            size="sm"
            variant={danger ? 'danger' : undefined}
            onClick={() => {
              setOpen(false)
              onConfirm()
            }}
          >
            {action}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  )
}

function Pick({ templates, value, onPick, onNewTemplate }: {
  templates: Template[]
  value: string
  onPick: (name: string) => void
  onNewTemplate?: () => void
}) {
  const template = templates.find((t) => t.name === value)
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
          <SelectTrigger aria-label="Template"><SelectValue placeholder="Pick a template" /></SelectTrigger>
          <SelectContent>{templates.map((t) => <SelectItem key={t.name} value={t.name}>{t.name}</SelectItem>)}</SelectContent>
        </Select>
      </FormField>
      {template && (
        <div className="flex flex-col gap-1.5 rounded-card bg-soft px-3 py-2.5">
          <p className="text-ui break-words whitespace-pre-wrap text-text">{template.task}</p>
          <Risk template={template} />
        </div>
      )}
    </>
  )
}

/** What a person should know before outside text reaches an agent that runs as them. */
function Risk({ template }: { template?: Template }) {
  return (
    <>
      <p className="text-ui-sm text-muted">The task decides how far the agent goes. It also gets what the tool sent, and anyone who can cause an error in your app can put words in that.</p>
      {template?.permission === 'root' && (
        <p className="flex items-start gap-1.5 text-ui-sm text-text">
          <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0 text-state-warning" />This template has Root access, so the agent can run sudo and nobody is asked.
        </p>
      )}
    </>
  )
}

function Setup({ trigger, made, secret, onSecret, newKey }: {
  trigger: Trigger
  made?: string
  secret: string
  onSecret: (value: string) => void
  newKey: ReactNode
}) {
  const opened = useRef(trigger.last_request_at)
  const workspace = useStore((s) => s.workspaces[trigger.workspace_id]?.name ?? '')
  const last = trigger.last_request_at
  const label = secretName(trigger.provider)
  const field = trigger.signs ? (
    <Input type="password" autoComplete="new-password" aria-label={label} placeholder={trigger.needs_secret ? label : 'Saved. Paste a new one to replace it'} value={secret} onChange={(e) => onSecret(e.target.value)} />
  ) : newKey
  return (
    <>
      <ol className="flex min-w-0 flex-col gap-4">
        {toolSteps(trigger, workspace, made, field).map((step, i) => <Step key={i} n={i + 1} title={step.title}>{step.body}</Step>)}
      </ol>
      <p role="status" className="flex min-w-0 items-center gap-2.5 rounded-card bg-soft px-3 py-2.5 text-ui text-text">
        {trigger.needs_secret ? (
          <><TriangleAlert aria-hidden className="size-4 shrink-0 text-state-warning" />Requests from {toolInWords(trigger.provider)} are refused until you save its {label.toLowerCase()}.</>
        ) : last ? (
          <><Check aria-hidden className="size-4 shrink-0 text-state-done" /><span>{last !== opened.current ? 'Connected. A request arrived' : 'Connected. Last request'} <RelativeTime at={last} />.</span></>
        ) : (
          <><StatusMark tone="working" size={16} />Listening for the first request. {testHint[trigger.provider]}</>
        )}
      </p>
    </>
  )
}
