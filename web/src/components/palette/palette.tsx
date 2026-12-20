import { useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { StateBadge } from '@/components/ui/status-dot'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import {
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from '@/components/ui/command'
import {
  boardCommands,
  handoffCommands,
  runCommands,
  useCommandRunner,
  type Command,
} from '@/lib/commands'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { branchLabel } from '@/lib/repos'
import { presentRun, runLabel, stateLabel, stateMark, stateTone } from '@/lib/status'
import { surfaces } from '@/lib/surfaces'
import { useStore } from '@/store'
import { useCapability, useSelf, useStale, useStateContext } from '@/store/hooks'
import { isTerminal, toRecord, type RunRecord } from '@/store/runs'
import { listedRuns, ownedBy, type RunRow } from '@/store/selectors'

// Browsing shows the most urgent runs; a search reaches every run.
const browseRunLimit = 50
const peopleShown = 3
const personRunLimit = 8

const destinationCommandIDs: Record<string, true> = {
  board: true,
  overview: true,
  overlaps: true,
  connectors: true,
  assistant: true,
  launch: true,
  template: true,
  inject: true,
  forward: true,
  close: true,
}

const navigationCommandIDs = new Set(['board', 'overview', 'overlaps', 'connectors'])

// The label leads so a canonical match outscores an alias.
const searchValue = (command: Command) => (command.value ? `${command.label} ${command.value}` : command.label)

/** Rendered inside CommandDialog, which supplies the cmdk root. */
export function PaletteBody({
  onDone,
  onTemplates,
  onConfirm,
}: {
  onDone: (restoreFocus?: boolean) => void
  // The template form's open state lives with the dialog host, not the
  // store: store dialogs know the launch, inject and forward forms.
  onTemplates: () => void
  onConfirm: (run: RunRecord, command: Command & { confirm: NonNullable<Command['confirm']> }) => void
}) {
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const ctx = useStateContext()
  const runMap = useStore((s) => s.runs)
  const workspaces = useStore((s) => s.workspaces)
  const members = useStore((s) => s.members)
  const route = useStore((s) => s.route)
  const navigate = useStore((s) => s.navigate)
  const setOwnerFilter = useStore((s) => s.setOwnerFilter)
  const pausedRuns = useStore((s) => s.pausedRuns)
  const predicting = useStore((s) => s.predicting)
  const stale = useStale()
  const cap = useCapability()
  const self = useSelf(activeWorkspace)
  const focusedSelf = useSelf(route.params.runId ? runMap[route.params.runId]?.workspace_id : undefined)
  const [search, setSearch] = useState('')
  // The store holds the current sessions and the newest finished ones; a server that pages finds older ones by the words typed.
  // The hits stay with the palette: a list shows what its pages read, and opening a hit reads it into the store.
  const paged = useStore((s) => s.runsPaged)
  const [found, setFound] = useState<Record<string, RunRecord>>({})
  useEffect(() => {
    const query = search.trim()
    if (!query || !paged) return
    let current = true
    const timer = setTimeout(() => {
      // The listing leaves archived sessions out; they come from a second read.
      for (const archived of [false, true]) {
        api.runList({ workspace_id: activeWorkspace, query, ...(archived && { archived }) }).then(
          (page) => {
            if (current) setFound((held) => ({ ...held, ...Object.fromEntries(page.runs.map((hit) => [hit.id, toRecord(hit)])) }))
          },
          // One toast, replaced as the words change.
          (err: unknown) => {
            if (current) toast.error(errorSentence(err), { id: 'palette-search' })
          },
        )
      }
    }, 200)
    return () => {
      current = false
      clearTimeout(timer)
    }
  }, [search, activeWorkspace, paged])
  const runs = useMemo(
    () => listedRuns(activeWorkspace, search ? { ...ctx, runs: { ...found, ...ctx.runs } } : ctx),
    [activeWorkspace, ctx, found, search],
  )
  // The lists hide archived sessions; a search still finds them, among the store's own on a server that does not page.
  const archived = useMemo(
    () => search
      ? Object.values({ ...found, ...ctx.runs })
        .filter((run) => run.archived_at && isTerminal(run.status) && (!activeWorkspace || run.workspace_id === activeWorkspace))
        .map((run) => ({ run, state: presentRun(run, ctx).state }))
      : [],
    [activeWorkspace, ctx, found, search],
  )
  const selected = useRef<Command | null>(null)
  const complete = () => {
    const command = selected.current
    selected.current = null
    onDone(!command || !destinationCommandIDs[command.id])
  }
  const perform = useCommandRunner({ onDone: complete, onTemplates })

  // The run map, not the run list: the list drops archived final runs, whose
  // own page still needs its commands (Restore among them).
  const focused = route.params.runId ? runMap[route.params.runId] : undefined

  const goTo = surfaces(cap).filter((surface) => surface.name !== 'board' && surface.place !== 'link').map((surface) => ({
    ...surface,
    value: `${surface.label} ${surface.name} ${surface.keywords ?? ''}`,
  }))
  const board = boardCommands({ cap, self })
  const navigationCommands = board.filter((command) => navigationCommandIDs.has(command.id))
  const boardActions = board.filter((command) => !navigationCommandIDs.has(command.id))
  // The value is what cmdk scores: the label the row shows, never the full
  // task text. The id keeps two otherwise identical rows distinct.
  const runValue = (run: RunRecord) => {
    const backup = run.working_branch ? ` ${run.branch}` : ''
    const pr = run.start_pr ? ` ${run.start_pr.repository}#${run.start_pr.number}` : ''
    return `${runLabel(run)} ${branchLabel(run)}${backup}${pr} ${run.harness} ${workspaces[run.workspace_id]?.name ?? ''} ${run.id}`
  }
  const runItems = (search ? runs : runs.slice(0, browseRunLimit)).map(({ run, state, since }) => ({ run, state, since, value: runValue(run) }))
  const query = search.trim().toLowerCase()
  const people = query.length < 2 ? [] : Object.values(members)
    .filter((member) => !member.pending && member.display_name.toLowerCase().includes(query))
    .sort((a, b) => Number(b.id === self.id) - Number(a.id === self.id) || a.display_name.localeCompare(b.display_name))
    .slice(0, peopleShown)
  const workspaceItems = Object.values(workspaces).map((workspace) => ({
    workspace,
    value: `${workspace.name} ${workspace.base_branch} ${workspace.id}`,
  }))

  const go = (name: string, params?: Record<string, string>) => {
    onDone(false)
    navigate(name, params)
  }

  // A branch holds a slash, so the second line joins its facts with commas.
  const runItem = ({ run, state, since }: Pick<RunRow, 'run' | 'state'> & { since?: string }, value: string) => (
    <CommandItem
      key={value}
      value={value}
      onSelect={() => go('run', { runId: run.id })}
      className="min-h-11.5 gap-2.5 py-1"
    >
      <IconTile aria-hidden className="size-6 rounded-control-sm"><AgentGlyph agent={run.harness} /></IconTile>
      <span className="min-w-0 flex-1">
        <span className="block truncate font-medium text-text">{runLabel(run)}</span>
        <span className="block truncate text-ui-sm text-muted">
          {[workspaces[run.workspace_id]?.name ?? 'Workspace', run.start_pr && `#${run.start_pr.number}`, branchLabel(run) || 'No branch'].filter(Boolean).join(', ')}
        </span>
      </span>
      <RelativeTime at={since ?? run.stateChangedAt} compact className="shrink-0 text-ui-sm text-muted tabular-nums" />
      <StateBadge tone={stateTone[state]} mark={stateMark[state]}>{stateLabel[state]}</StateBadge>
    </CommandItem>
  )

  const item = (command: Command) => (
    <CommandItem
      key={command.id}
      value={searchValue(command)}
      disabled={command.disabled}
      onSelect={() => {
        if (command.confirm && focused) {
          onConfirm(focused, { ...command, confirm: command.confirm })
          return
        }
        selected.current = command
        void perform(command)
      }}
    >
      <command.Icon />
      <span className="min-w-0 flex-1 truncate">{command.label}</span>
      {command.disabled && (
        <span className="shrink-0 text-ui-sm text-muted">Unavailable</span>
      )}
    </CommandItem>
  )

  const focusedContext = focused && {
    run: focused,
    paused: pausedRuns[focused.id],
    predicting: Boolean(predicting[focused.id]),
    stale,
    cap,
    members,
    self: focusedSelf,
    steerOthers: workspaces[focused.workspace_id]?.steer_others,
  }
  const focusedCommands = focusedContext
    ? [...runCommands(focusedContext), ...handoffCommands(focusedContext)]
    : []
  const browseOrder = [
    ...navigationCommands.map(searchValue),
    ...goTo.map(({ value }) => value),
    ...runItems.map(({ value }) => value),
    ...workspaceItems.map(({ value }) => value),
    ...focusedCommands.map(searchValue),
    ...boardActions.map(searchValue),
  ]

  return (
    <>
      <CommandInput
        value={search}
        onValueChange={setSearch}
        placeholder="Search commands, sessions, people, workspaces…"
      />
      <CommandList browseOrder={browseOrder} className="min-h-0 px-1 pb-1">
        <CommandEmpty>No commands, sessions, people, or workspaces match.</CommandEmpty>

        <CommandGroup heading="Navigate">
          {navigationCommands.map(item)}
          {goTo.map(({ name, label, Icon, value }) => (
            <CommandItem
              key={name}
              value={value}
              onSelect={() => go(name)}
            >
              <Icon />
              <span className="min-w-0 truncate">{label}</span>
            </CommandItem>
          ))}
        </CommandGroup>

        {people.map((member) => {
          const you = member.id === self.id
          return (
            <CommandGroup key={member.id} heading={you ? `${member.display_name} (you)` : member.display_name}>
              <CommandItem
                value={`${member.display_name} show only sessions ${member.id}`}
                onSelect={() => {
                  setOwnerFilter(member.id)
                  go('board')
                }}
              >
                <span aria-hidden className="flex shrink-0"><Avatar name={member.display_name} member={member} /></span>
                <span className="min-w-0 flex-1 truncate">{you ? 'Show only your sessions' : `Show only ${member.display_name}'s sessions`}</span>
              </CommandItem>
              {runs.filter(({ run }) => ownedBy(ctx, run, member.id)).slice(0, personRunLimit).map((row) => runItem(row, `${member.display_name} ${runLabel(row.run)} ${row.run.id}`))}
            </CommandGroup>
          )
        })}

        <CommandGroup heading="Sessions">
          {runItems.map(({ value, ...row }) => runItem(row, value))}
        </CommandGroup>

        {archived.length > 0 && (
          <CommandGroup heading="Archived">
            {archived.map((row) => runItem(row, `${runValue(row.run)} archived`))}
          </CommandGroup>
        )}

        <CommandGroup heading="Workspaces">
          {workspaceItems.map(({ workspace: w, value }) => (
            <CommandItem
              key={w.id}
              value={value}
              onSelect={() => go('workspace', { workspaceId: w.id })}
            >
              <WorkspaceIcon workspace={w} className="size-4" />
              <span className="min-w-0 flex-1 truncate">{w.name}</span>
              <span className="max-w-32 truncate text-ui-sm text-muted">{w.base_branch}</span>
            </CommandItem>
          ))}
        </CommandGroup>

        {focusedContext && (
          <>
            <CommandSeparator />
            <CommandGroup heading={`Focused session / ${runLabel(focusedContext.run)}`}>
              {focusedCommands.map(item)}
            </CommandGroup>
          </>
        )}
        <CommandGroup heading="Board actions">
          {boardActions.map(item)}
        </CommandGroup>
      </CommandList>
    </>
  )
}
