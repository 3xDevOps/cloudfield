import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { GitBranch, SlidersHorizontal } from '@/components/icons'
import { Tooltip } from '@/components/ui/tooltip'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import { heldLimits, limitsText, type LimitsDraft, loweredText, parseLimits, RunLimitsFields } from '@/components/launch/run-limits'
import { stationFold } from '@/components/launch/station-fold'
import { launchLimitsFeature, type RunLimits, type Workspace } from '@/lib/types'
import { cn, pill } from '@/lib/utils'
import { useStore } from '@/store'
import { useIsSuperAdmin } from '@/store/hooks'

export type ChildRunsChoice = '' | 'on' | 'off'

/** Whether this run may start child runs; it follows the member setting until changed, and only a change is sent. */
export function ChildRunsOption({ value, onChange, enabled, readError, unavailable, disabled }: {
  value: ChildRunsChoice
  onChange: (value: ChildRunsChoice) => void
  /** The member setting, unknown until read. */
  enabled: boolean | undefined
  /** Why the setting could not be read; the box then sets this run alone. */
  readError?: string | null
  /** Why this run cannot start child runs whatever the setting says. */
  unavailable?: string
  disabled?: boolean
}) {
  const on = !unavailable && (value ? value === 'on' : enabled === true)
  const help = unavailable ?? (enabled === undefined ? (readError ? `Could not read your setting: ${readError}` : 'Reading your subsessions setting…') : value ? 'Lets the agent start other agents. This session only.' : 'Lets the agent start other agents.')
  return (
    <Tooltip content={help}>
      <span className="flex shrink-0 items-center gap-2">
        <Checkbox
          id="launch-child-runs"
          aria-describedby="launch-child-runs-help"
          checked={on}
          disabled={disabled || !!unavailable || (enabled === undefined && !readError)}
          onCheckedChange={(checked) => {
            const next = checked === true
            onChange(enabled !== undefined && next === enabled ? '' : next ? 'on' : 'off')
          }}
        />
        <Label htmlFor="launch-child-runs" className={cn('font-normal whitespace-nowrap', stationFold.subsessions)}>Subsessions</Label>
        <span id="launch-child-runs-help" className="sr-only">{help}</span>
      </span>
    </Tooltip>
  )
}

/** The session's branch name, sent as typed; blank lets the agent name it. */
export function BranchField({ value, onChange, base, extras, refused, disabled }: {
  value: string
  onChange: (value: string) => void
  /** The branch the session starts from, unknown without a workspace. */
  base: string | undefined
  /** Extra repositories are picked, which keep their automatic names. */
  extras: boolean
  /** The shown launch refusal is for this name. */
  refused: boolean
  disabled?: boolean
}) {
  return (
    <>
      {/* Sized to what is typed, from the placeholder's width up to the line's. */}
      <Input
        id="launch-branch"
        aria-label="New branch name"
        aria-describedby="launch-branch-help"
        aria-invalid={refused || undefined}
        className="h-7 w-auto min-w-28 font-code [field-sizing:content] placeholder:font-sans coarse:h-11"
        placeholder="auto-named"
        autoComplete="off"
        autoCapitalize="off"
        spellCheck={false}
        value={value}
        disabled={disabled}
        onChange={(event) => onChange(event.target.value)}
      />
      <p id="launch-branch-help" className="sr-only">
        {value.trim() ? 'Uses this name without adding a prefix.' : base ? <>The agent will name a new branch off <code className="font-code">{base}</code>.</> : 'The agent will name the branch.'}
        {extras && ' Extra repos keep automatic names.'}
      </p>
    </>
  )
}

export function WorkspacePicker({ workspaces, value, onChange, disabled }: {
  workspaces: Workspace[]
  value: string
  onChange: (id: string) => void
  disabled?: boolean
}) {
  const chosen = workspaces.find((item) => item.id === value)
  // One workspace is no choice: its name stands as text.
  if (chosen && workspaces.length === 1) return <span className="min-w-0 truncate px-2 text-ui text-text"><span className="sr-only">Workspace: </span>{chosen.name}</span>
  return (
    <Select value={chosen ? value : ''} onValueChange={onChange} disabled={disabled}>
      <SelectTrigger look="pill" aria-label="Workspace">
        <SelectValue placeholder="Pick a workspace">{chosen?.name}</SelectValue>
      </SelectTrigger>
      <SelectContent className="w-72 max-w-[calc(100vw-16px)]">
        {workspaces.map((item) => (
          <SelectItem key={item.id} value={item.id} textValue={item.name} detail={<code className="font-code">{item.base_branch}</code>}>
            <span className="flex min-w-0 items-center gap-2"><WorkspaceIcon workspace={item} /><span className="min-w-0 truncate">{item.name}</span></span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

export function WorkspaceLine({ workspace }: { workspace: Workspace | undefined }) {
  return (
    <p aria-label="Target workspace" className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted">
      {workspace ? (
        <>
          <GitBranch aria-hidden className="size-3.5 shrink-0" />
          <span className="min-w-0 truncate">
            <span className="text-text">{workspace.name}</span> from <code className="font-code">{workspace.base_branch}</code>
          </span>
        </>
      ) : (
        'Pick a workspace in the sidebar first.'
      )}
    </p>
  )
}

/** The run's own limits, collapsed until opened; an empty field follows the server's limit. */
export function RunLimitsOption({ value, onChange, effective, disabled }: {
  value: LimitsDraft
  onChange: (value: LimitsDraft) => void
  /** What a run with no override gets, unknown until read. */
  effective: RunLimits | undefined
  disabled?: boolean
}) {
  const parsed = parseLimits(value)
  const superAdmin = useIsSuperAdmin()
  const holds = useStore((s) => !!s.info?.features?.includes(launchLimitsFeature))
  const ceiling = holds && !superAdmin ? effective : undefined
  const held = parsed.limits && ceiling ? heldLimits(parsed.limits, ceiling) : parsed.limits
  const summary = held ? limitsText(held) : ''
  const lowered = parsed.limits && ceiling ? loweredText(parsed.limits, ceiling) : ''
  const help = lowered
    ? `This session gets ${lowered}: that is the server limit. A super admin can raise it in Settings > Server > Session limits.`
    : !holds
      ? 'Empty fields use the server limit, shown in grey.'
      : superAdmin
      ? 'Empty fields use the server limit, shown in grey. As a super admin you may go above it.'
      : 'Up to the server limit, shown in grey. Empty fields use it.'
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button type="button" variant="ghost" aria-label={`Session limits: ${summary || 'Default'}`} hint={`Session limits: ${summary || 'Default'}`} fold={cn('min-w-0 truncate', summary ? stationFold.limitsSet : stationFold.limits)} className={cn(pill, 'shrink font-normal')}>
          <SlidersHorizontal aria-hidden />
          {summary || 'Limits'}
        </Button>
      </PopoverTrigger>
      <PopoverContent data-launch-option="" aria-label="Session limits" className="flex flex-col gap-2">
        <RunLimitsFields idPrefix="launch-limit" value={value} onChange={onChange} placeholders={effective} disabled={disabled} />
        <p className={parsed.error ? 'text-ui-sm text-state-failed' : lowered ? 'text-ui-sm text-state-warning' : 'text-ui-sm text-muted'} role={parsed.error ? 'alert' : 'status'}>
          {parsed.error ?? help}
        </p>
      </PopoverContent>
    </Popover>
  )
}
