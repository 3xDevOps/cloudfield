import { type ReactNode, useRef, useState } from 'react'
import { modes } from '@/components/launch/modes'
import { permissions, PermissionTrack } from '@/components/launch/permission-control'
import { own, placeholderNames } from '@/components/templates/placeholders'
import { EffortField, ModelField } from '@/components/launch/run-fields'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FailureCallout } from '@/components/ui/failure-callout'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { SectionLabel } from '@/components/ui/section-label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { useMoreBelow } from '@/lib/hooks'
import type { Permission, Template } from '@/lib/types'
import { useAgentList } from '@/routes/agents/use-agents'
import { useStore } from '@/store'
import type { Outcome } from '@/store/optimistic'

export type FormMode = { kind: 'new' } | { kind: 'edit'; template: Template } | { kind: 'duplicate'; template: Template }

export type Failure = Extract<Outcome<unknown>, { ok: false }>

export interface TemplateDraft {
  name: string
  task: string
  harness: string
  mode: string
  model?: string
  effort?: string
  permission?: Permission
  params?: Record<string, string>
  budget_usd?: number
}

export function TemplateForm({
  form,
  onClose,
  onEdit,
  onSave,
  onRetry,
}: {
  form: FormMode & { draft?: TemplateDraft; failure?: Failure }
  onClose: () => void
  onEdit: () => void
  onSave: (draft: TemplateDraft) => void
  onRetry: (draft: TemplateDraft) => void
}) {
  const source = form.draft ?? (form.kind === 'new' ? undefined : form.template)
  const editing = form.kind === 'edit'
  const [name, setName] = useState(form.kind === 'duplicate' && !form.draft ? `${form.template.name} copy` : (source?.name ?? ''))
  const [task, setTask] = useState(source?.task ?? '')
  const [harness, setHarness] = useState(source?.harness ?? 'claude')
  const [mode, setMode] = useState(source?.mode ?? 'headless')
  const [model, setModel] = useState(source?.model ?? '')
  const [effort, setEffort] = useState(source?.effort ?? '')
  const [permission, setPermission] = useState<Permission>(source?.permission ?? 'default')
  const permissionOffered = useStore((s) => !!s.info?.features?.includes('template-permission'))
  const [defaults, setDefaults] = useState<Record<string, string>>(source?.params ?? {})
  const { agents, error: agentsError, reload: reloadAgents } = useAgentList()
  const options = (agents ?? []).map((agent) => ({ value: agent.name, label: agent.display_name || agent.name }))
  // agent.list leaves out the deployment's `custom` agent, which a template may still name.
  for (const value of [harness, 'custom']) {
    if (!options.some((option) => option.value === value)) options.push({ value, label: value })
  }
  const levelsOf = (name: string) => agents?.find((agent) => agent.name === name)?.effort_levels ?? []
  const levels = levelsOf(harness)
  const chosenModel = model.trim()
  const names = placeholderNames(task)
  // Only names the task uses: the server refuses a default for any other.
  const params = Object.fromEntries(names.flatMap((n) => (Object.hasOwn(defaults, n) ? [[n, defaults[n]]] : [])))
  const draft: TemplateDraft = {
    name: name.trim(),
    task: task.trim(),
    harness,
    mode,
    ...(chosenModel ? { model: chosenModel } : {}),
    ...(effort ? { effort } : {}),
    ...(permissionOffered ? { permission } : {}),
    ...(Object.keys(params).length ? { params } : {}),
    ...(source?.budget_usd ? { budget_usd: source.budget_usd } : {}),
  }

  return (
    <Dialog open onOpenChange={onClose}>
      <DialogContent className="grid-rows-[auto_minmax(8rem,1fr)_auto]">
        <DialogHeader>
          <DialogTitle>{editing ? 'Edit template' : form.kind === 'duplicate' ? 'Duplicate template' : 'New template'}</DialogTitle>
          <DialogDescription>Launch this task again in one step or on a schedule.</DialogDescription>
        </DialogHeader>
        <TemplateFields onClose={onClose} canSave={!!draft.name && !!draft.task}>
          <form
            id="template-save"
            className="flex flex-col gap-4 p-1"
            onSubmit={(e) => {
              e.preventDefault()
              onSave(draft)
            }}
          >
            <FormField label="Name" help={editing ? 'Duplicate the template to rename it.' : 'Use a short name people can scan.'}>
              <Input autoFocus value={name} readOnly={editing} onChange={(e) => {
                setName(e.target.value)
                onEdit()
              }} />
            </FormField>
            <FormField label="Task" help={<>Write <code className="font-code">{'{{name}}'}</code> where each launch fills in a value.</>}>
              <Textarea rows={5} className="max-h-80" value={task} onChange={(e) => {
                setTask(e.target.value)
                onEdit()
              }} />
            </FormField>
            {names.length > 0 && (
              <div role="group" aria-label="Parameters" className="flex flex-col gap-2">
                <SectionLabel>Parameters</SectionLabel>
                <p className="text-ui-sm text-muted">A schedule launches with these values, so it needs every one.</p>
                {names.map((n) => (
                  <FormField key={n} label={<code className="font-code [overflow-wrap:anywhere]">{n}</code>}>
                    <Input placeholder="No default" value={own(defaults, n) ?? ''} onChange={(e) => {
                      const value = e.target.value
                      setDefaults((all) => {
                        const next = { ...all }
                        if (value) next[n] = value
                        else delete next[n]
                        return next
                      })
                      onEdit()
                    }} />
                  </FormField>
                ))}
              </div>
            )}
            {agentsError && (
              <Callout tone="failed" role="alert" actions={<Button type="button" size="sm" variant="secondary" onClick={reloadAgents}>Retry</Button>}>
                Agents did not load: {agentsError}
              </Callout>
            )}
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="template-harness">Agent</Label>
              <Select value={harness} onValueChange={(value) => {
                setHarness(value)
                if (!levelsOf(value).includes(effort)) setEffort('')
                onEdit()
              }}>
                <SelectTrigger id="template-harness">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {options.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      <span className="inline-flex items-center gap-2">
                        <AgentGlyph agent={option.value} colored />
                        {option.label}
                      </span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-col gap-1.5">
              <span id="template-mode" className="text-ui font-medium text-text">Mode</span>
              <RadioPills aria-labelledby="template-mode" value={mode} onValueChange={(value) => {
                setMode(value)
                onEdit()
              }}>
                {modes.map((m) => <RadioPillsItem key={m.value} value={m.value}>{m.label}</RadioPillsItem>)}
              </RadioPills>
              <p className="text-ui-sm text-muted">{modes.find((m) => m.value === mode)?.description}</p>
            </div>
            <ModelField harness={harness} value={model} onChange={(value) => {
              setModel(value)
              onEdit()
            }} />
            {levels.length > 0 && (
              <EffortField levels={levels} value={effort} onChange={(value) => {
                setEffort(value)
                onEdit()
              }} />
            )}
            {permissionOffered && (
              <div className="flex flex-col gap-1.5">
                <span aria-hidden className="text-ui font-medium text-text">Sandbox access</span>
                <PermissionTrack value={permission} onChange={(value) => {
                  setPermission(value)
                  onEdit()
                }} />
                <p className="text-ui-sm text-muted">{permissions.find((p) => p.value === permission)?.detail}</p>
              </div>
            )}
            {form.failure && <FailureCallout error={form.failure.error} onRetry={form.failure.unanswered ? () => onRetry(draft) : undefined} />}
          </form>
        </TemplateFields>
      </DialogContent>
    </Dialog>
  )
}

function TemplateFields({ children, onClose, canSave }: { children: ReactNode; onClose: () => void; canSave: boolean }) {
  const scroller = useRef<HTMLDivElement>(null)
  const more = useMoreBelow(scroller, null)
  return (
    <>
      <div ref={scroller} data-more={more || undefined} className="-mx-1 min-h-0 scroll-pb-6 overflow-y-auto overscroll-contain data-more:[mask-image:linear-gradient(to_bottom,black_calc(100%-1.5rem),transparent)]">
        {children}
      </div>
      <DialogFooter>
        {more && <span className="mr-auto text-ui-sm text-muted max-md:hidden">Scroll for more</span>}
        <Button variant="secondary" onClick={onClose}>Cancel</Button>
        <Button type="submit" form="template-save" disabled={!canSave}>Save</Button>
      </DialogFooter>
    </>
  )
}

export function DeleteTemplate({
  template,
  tools,
  failure,
  onClose,
  onDelete,
  onRetry,
}: {
  template: Template
  /** What launches it on a web request, as a sentence names it; undefined when that could not be read. */
  tools?: string[]
  failure?: Failure
  onClose: () => void
  onDelete: () => void
  onRetry: () => void
}) {
  return (
    <AlertDialog open onOpenChange={onClose}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="break-words">Delete {template.name}?</AlertDialogTitle>
          <AlertDialogDescription>
            Deletes the template and its schedule{(!tools || tools.length > 0) && <>, and disconnects {tools ? new Intl.ListFormat('en').format(tools) : 'any tool that launches it'}</>}. Sessions it already started stay.
          </AlertDialogDescription>
        </AlertDialogHeader>
        {failure && <FailureCallout error={failure.error} onRetry={failure.unanswered ? onRetry : undefined} />}
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="danger"
            onClick={(event) => {
              event.preventDefault()
              onDelete()
            }}
          >
            Delete
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
