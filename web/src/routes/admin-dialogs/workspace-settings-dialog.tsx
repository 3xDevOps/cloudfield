// steer_others mirrors protocol.WorkspaceSettingsParams: "" is the permissive default.

import { Fragment, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { message } from '@/lib/format'
import { Settings } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { codeWell } from '@/components/ui/code'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { api, type Api } from '@/lib/api'
import { useReturnFocus } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import type { ChildLimits } from '@/lib/types'
import { useStore } from '@/store'
import { useCapability, useCommandName } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'

/** The permissive default's form value; see the Styleguide in docs/dashboard-frontend.md. */
const everyone = 'everyone'

const limitFields: { key: keyof ChildLimits; label: string; help: string }[] = [
  { key: 'max_live', label: 'Subsessions busy at once per parent session (more queue)', help: 'Subsessions of one parent session working at the same time; more wait in a queue.' },
]

export function WorkspaceSettingsDialog({
  workspaceID,
  client = api,
  onClose,
}: {
  workspaceID: string
  client?: Api
  onClose: () => void
}) {
  const workspace = useStore((s) => s.workspaces[workspaceID])
  const upsertWorkspace = useStore((s) => s.upsertWorkspace)
  const [steerOthers, setSteerOthers] = useState(workspace?.steer_others ?? '')
  const [questions, setQuestions] = useState(workspace?.questions)
  const [branchPrefix, setBranchPrefix] = useState(workspace?.branch_prefix)
  // Compared against what the dialog opened with, so a save never re-sends a field another dashboard changed meanwhile.
  const [opened] = useState({ steerOthers, questions, branchPrefix })
  const [busy, setBusy] = useState(false)
  const late = usePastDeadline(busy)
  const [error, setError] = useState<string | null>(null)
  const returnFocus = useReturnFocus()
  const limitsOffered = useCapability().hasMethod('workspace.child_limits')
  const cli = useCommandName()
  const [savedLimits, setSavedLimits] = useState<ChildLimits | null>(null)
  const [limits, setLimits] = useState<Record<keyof ChildLimits, string> | null>(null)
  const [limitsError, setLimitsError] = useState<string | null>(null)
  const prefixField = useRef<HTMLInputElement>(null)
  const prefixError = error?.includes('session branch prefix') ? error : null

  useEffect(() => {
    if (!prefixError) return
    prefixField.current?.scrollIntoView({ block: 'nearest' })
    prefixField.current?.focus()
  }, [prefixError])

  useEffect(() => {
    if (!limitsOffered) return
    let live = true
    client.workspaceChildLimits(workspaceID).then((read) => {
      if (!live) return
      setSavedLimits(read)
      setLimits({ max_live: String(read.max_live) })
    }, (err: unknown) => live && setLimitsError(message(err)))
    return () => { live = false }
  }, [client, workspaceID, limitsOffered])

  const save = async () => {
    setBusy(true)
    setError(null)
    try {
      const changed = limits && savedLimits
        ? Object.fromEntries(limitFields.filter(({ key }) => Number(limits[key]) !== savedLimits[key]).map(({ key }) => [key, Number(limits[key])]))
        : {}
      if (Object.keys(changed).length > 0) setSavedLimits(await client.workspaceChildLimits(workspaceID, changed))
      const settings = {
        ...(steerOthers !== opened.steerOthers && { steer_others: steerOthers }),
        ...(questions !== opened.questions && { questions }),
        ...(branchPrefix !== opened.branchPrefix && { branch_prefix: branchPrefix }),
      }
      if (Object.keys(settings).length > 0) upsertWorkspace(await client.workspaceSettings({ workspace_id: workspaceID, ...settings }))
      onClose()
      toast.success('Settings saved')
    } catch (err) {
      setBusy(false)
      setError(message(err))
    }
  }

  return (
    <Dialog open onOpenChange={onClose}>
      <DialogContent className="grid-rows-[auto_minmax(0,1fr)_auto] overflow-hidden" {...returnFocus}>
        <DialogHeader icon={<Settings />}>
          <DialogTitle>Workspace settings</DialogTitle>
          <DialogDescription className="truncate font-medium text-text">
            {workspace ? workspace.name : workspaceID}
          </DialogDescription>
        </DialogHeader>
        <form
          id="workspace-settings"
          className="-mx-1 flex min-h-0 flex-col gap-4 overflow-y-auto px-1"
          onSubmit={(e) => {
            e.preventDefault()
            void save()
          }}
        >
          <div className={cn(codeWell, 'px-3 py-2.5 text-ui-sm')}>
            <p className="text-muted">Base branch</p>
            <p className="mt-0.5 font-code break-all text-text" aria-label="Base branch">
              {workspace?.base_branch || 'unknown'}
            </p>
            <p className="mt-0.5 text-muted">New sessions fork from this branch.</p>
          </div>
          {branchPrefix !== undefined && (
            <div className="flex min-w-0 flex-col gap-1.5">
              <Label htmlFor="workspace-branch-prefix">Session branch prefix</Label>
              <Input
                ref={prefixField}
                id="workspace-branch-prefix"
                className="font-code placeholder:font-sans"
                value={branchPrefix}
                placeholder="No prefix"
                autoCapitalize="none"
                autoComplete="off"
                autoCorrect="off"
                spellCheck={false}
                aria-invalid={prefixError ? true : undefined}
                aria-describedby={`${prefixError ? 'workspace-branch-prefix-error' : 'workspace-branch-prefix-example'} workspace-branch-prefix-help`}
                onChange={(event) => {
                  setBranchPrefix(event.target.value)
                  if (prefixError) setError(null)
                }}
              />
              {prefixError && <p id="workspace-branch-prefix-error" role="alert" className="text-ui-sm text-state-failed">{prefixError}</p>}
              {!prefixError && <p id="workspace-branch-prefix-example" className="text-ui-sm text-muted">
                {branchPrefix === '' || /[/-]$/.test(branchPrefix)
                  ? <>New branches are named like<code className="block font-code text-text">{`${branchPrefix}fix-login-redirect`.split(/(?<=[/-])/).map((part, i) => <Fragment key={i}>{i > 0 && <wbr />}{part}</Fragment>)}</code></>
                  : <>Add <code className="font-code">/</code> or <code className="font-code">-</code> at the end, for example <code className="font-code">team/</code>.</>}
              </p>}
              <p id="workspace-branch-prefix-help" className="text-ui-sm text-muted">
                Put in front of each new session&apos;s branch name. Must end in <code className="font-code">/</code> or <code className="font-code">-</code>. Leave empty for no prefix. Applies to names made after you save.
              </p>
            </div>
          )}
          <div className="flex min-w-0 flex-col gap-1.5">
            <Label htmlFor="workspace-steer">Who may message others&apos; sessions</Label>
            <Select
              value={steerOthers || everyone}
              onValueChange={(value) => setSteerOthers(value === everyone ? '' : value)}
            >
              <SelectTrigger id="workspace-steer" aria-describedby="workspace-steer-help">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={everyone}>Everyone who can message sessions</SelectItem>
                <SelectItem value="admins_only">Admins only</SelectItem>
              </SelectContent>
            </Select>
            <p id="workspace-steer-help" className="text-ui-sm text-muted">
              Applies to sessions started by another member.
            </p>
          </div>
          {questions !== undefined && (
            <div className="flex min-w-0 flex-col gap-1.5">
              <div className="flex items-center gap-2">
                <Checkbox
                  id="workspace-questions"
                  checked={questions}
                  onCheckedChange={(checked) => setQuestions(checked === true)}
                  aria-describedby="workspace-questions-help"
                />
                <Label htmlFor="workspace-questions">Questions</Label>
              </div>
              <p className="text-ui-sm text-muted">
                Sessions ask you with options and a default, keep working, and take the default at its deadline if nobody answers. Off: they report that they need input and wait.
              </p>
              <p id="workspace-questions-help" className="text-ui-sm text-muted">
                Questions is {questions ? 'on' : 'off'}. Turn it {questions ? 'off' : 'on'} here or with{' '}
                <code className="font-code whitespace-nowrap">{cli} workspace settings --questions {questions ? 'off' : 'on'}</code>.
              </p>
            </div>
          )}
          {limitsOffered && (
            <fieldset className="flex min-w-0 flex-col gap-1.5">
              <legend className="contents text-ui font-medium text-text">Subsessions</legend>
              <p className="text-ui-sm text-muted">Limits for each tree of sessions that agents start from one another.</p>
              {limitsError && <Callout tone="failed" role="alert">{limitsError}</Callout>}
              {limits && limitFields.map(({ key, label, help }) => (
                <div key={key} className="grid grid-cols-[minmax(0,1fr)_6rem] items-center gap-x-3 gap-y-1.5">
                  <Label htmlFor={`workspace-child-${key}`} className="font-normal">{label}</Label>
                  <Input
                    id={`workspace-child-${key}`}
                    type="number"
                    min={1}
                    required
                    className="tabular-nums"
                    value={limits[key]}
                    aria-describedby={`workspace-child-${key}-help`}
                    onChange={(event) => setLimits({ ...limits, [key]: event.target.value })}
                  />
                  <p id={`workspace-child-${key}-help`} className="col-span-2 text-ui-sm text-muted">{help}</p>
                </div>
              ))}
            </fieldset>
          )}
          {error && !prefixError && <Callout tone="failed" role="alert">{error}</Callout>}
        </form>
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="workspace-settings" disabled={busy}>
            {late ? stillWaiting : busy ? 'Saving…' : 'Save'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
