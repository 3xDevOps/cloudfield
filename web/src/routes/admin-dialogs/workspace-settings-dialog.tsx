// steer_others mirrors protocol.WorkspaceSettingsParams: "" is the permissive default.

import { Fragment, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { message } from '@/lib/format'
import { Button } from '@/components/ui/button'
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
import { Switch } from '@/components/ui/switch'
import { api, type Api } from '@/lib/api'
import { useReturnFocus } from '@/lib/hooks'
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
      <DialogContent className="max-h-[calc(100dvh-2rem)] max-w-[min(560px,calc(100%-2rem))] grid-rows-[auto_minmax(0,1fr)_auto] overflow-hidden" {...returnFocus}>
        <DialogHeader>
          <DialogTitle>Workspace settings</DialogTitle>
          <DialogDescription>
            {workspace ? workspace.name : workspaceID}
          </DialogDescription>
        </DialogHeader>
        <form
          id="workspace-settings"
          className="min-h-0 space-y-3 overflow-y-auto -mx-1 px-1"
          onSubmit={(e) => {
            e.preventDefault()
            void save()
          }}
        >
          <div className="border-y bg-chrome px-3 py-2.5">
            <p className="text-ui-sm font-medium text-muted">Base branch</p>
            <p className="mt-1 break-all font-code text-ui" aria-label="Base branch">
              {workspace?.base_branch || 'unknown'}
            </p>
            <p className="mt-1 text-ui-sm text-muted">
              New sessions fork from this branch.
            </p>
          </div>
          {branchPrefix !== undefined && (
            <div className="min-w-0 space-y-1 text-ui">
              <Label htmlFor="workspace-branch-prefix">Session branch prefix</Label>
              <Input
                ref={prefixField}
                id="workspace-branch-prefix"
                className="font-code placeholder:font-sans aria-[invalid=true]:focus-visible:outline-state-failed"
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
          <div className="min-w-0 space-y-1 text-ui">
            <Label htmlFor="workspace-steer">Who may message others&apos; runs</Label>
            <Select
              value={steerOthers || everyone}
              onValueChange={(value) => setSteerOthers(value === everyone ? '' : value)}
            >
              <SelectTrigger id="workspace-steer" aria-describedby="workspace-steer-help">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={everyone}>everyone who can message sessions</SelectItem>
                <SelectItem value="admins_only">admins only</SelectItem>
              </SelectContent>
            </Select>
            <p id="workspace-steer-help" className="text-ui-sm text-muted">
              Applies to runs started by another member.
            </p>
          </div>
          {questions !== undefined && (
            <div className="min-w-0 space-y-1 text-ui">
              <div className="flex items-center gap-2">
                <Switch
                  id="workspace-questions"
                  checked={questions}
                  onCheckedChange={setQuestions}
                  aria-describedby="workspace-questions-help"
                />
                <Label htmlFor="workspace-questions">Questions</Label>
              </div>
              <p className="text-ui-sm text-muted">
                Sessions ask you with options and a default, keep working, and take the default at its deadline if nobody answers. Off: they report that they need input and wait.
              </p>
              <p id="workspace-questions-help" className="text-ui-sm text-muted">
                Questions is {questions ? 'on' : 'off'}. Turn it {questions ? 'off' : 'on'} here or with{' '}
                <code className="whitespace-nowrap font-code">{cli} workspace settings --questions {questions ? 'off' : 'on'}</code>.
              </p>
            </div>
          )}
          {limitsOffered && (
            <fieldset className="min-w-0 space-y-2 border-t pt-3 text-ui">
              <legend className="float-left mb-1 font-medium">Subsessions</legend>
              <p className="clear-left text-ui-sm text-muted">Limits for each tree of sessions that agents start from one another.</p>
              {limitsError && <p role="alert" className="text-ui-sm text-state-failed">{limitsError}</p>}
              {limits && limitFields.map(({ key, label, help }) => (
                <div key={key} className="grid grid-cols-[minmax(0,1fr)_6rem] items-center gap-x-3">
                  <Label htmlFor={`workspace-child-${key}`}>{label}</Label>
                  <Input
                    id={`workspace-child-${key}`}
                    type="number"
                    min={1}
                    required
                    value={limits[key]}
                    aria-describedby={`workspace-child-${key}-help`}
                    onChange={(event) => setLimits({ ...limits, [key]: event.target.value })}
                  />
                  <p id={`workspace-child-${key}-help`} className="col-span-2 text-ui-sm text-muted">{help}</p>
                </div>
              ))}
            </fieldset>
          )}
          {error && !prefixError && (
            <p role="alert" className="text-ui-sm text-state-failed">
              {error}
            </p>
          )}
        </form>
        <DialogFooter className="border-t pt-3">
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
