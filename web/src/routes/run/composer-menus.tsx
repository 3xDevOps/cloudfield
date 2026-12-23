import { Fragment, useEffect, useId, useRef, useState } from 'react'
import type { CSSProperties, ReactNode } from 'react'
import { Check, ChevronDown, FileText, Folder, MessagesSquare, Shield, Slash } from '@/components/icons'
import { PeopleRows } from '@/components/mentions/people-list'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Menu, MenuContent, MenuLabel, MenuRadioGroup, MenuRadioItem, MenuTrigger } from '@/components/ui/menu'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { SectionLabel } from '@/components/ui/section-label'
import { Shimmer } from '@/components/ui/shimmer'
import { SuggestionRow } from '@/components/ui/suggestion-row'
import { TextSwap } from '@/components/ui/text-swap'
import { api } from '@/lib/api'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import type { ConfigOption, ConfigValue, SessionCommand } from '@/lib/session-types'
import type { Member } from '@/lib/types'
import { cn, surface } from '@/lib/utils'
import { toolFold } from '@/routes/run/composer-fold'
import { btwCommand } from '@/routes/run/side-questions'
import { useStore } from '@/store'
import { filesKey } from '@/store/files'
import type { RunRecord } from '@/store/runs'

export interface Suggestion {
  id: string
  label: string
  detail?: string
  insert: string
  folder?: boolean
}

export function triggerAt(text: string, caret: number): { kind: '/' | '@'; query: string; start: number } | null {
  const before = text.slice(0, caret)
  const slash = /^\/(\S*)$/.exec(before)
  if (slash) return { kind: '/', query: slash[1]!, start: 0 }
  const at = /(^|\s)@(\S*)$/.exec(before)
  if (at) return { kind: '@', query: at[2]!, start: before.length - at[2]!.length - 1 }
  return null
}

export function commandSuggestions(commands: SessionCommand[], query: string): Suggestion[] {
  return commands
    .filter((command) => command.name.toLowerCase().startsWith(query.toLowerCase()))
    .map((command) => ({ id: command.name, label: `/${command.name}`, detail: command.description, insert: `/${command.name} ` }))
}

export function useFileSuggestions(workspaceID: string, runID: string, query: string | null): Suggestion[] {
  const slash = query === null ? -1 : query.lastIndexOf('/')
  const dir = query === null ? null : query.slice(0, slash + 1)
  const prefix = query === null ? '' : query.slice(slash + 1).toLowerCase()
  const key = dir === null ? null : filesKey(workspaceID, runID, dir.replace(/\/$/, ''))
  const tree = useStore((s) => (key ? s.trees[key] : undefined))
  useEffect(() => {
    if (!key || dir === null || tree) return
    const path = dir.replace(/\/$/, '')
    useStore.getState().setTree(key, { entries: [], loading: true })
    api.filesTree({ workspace_id: workspaceID, run_id: runID, path }).then(
      (result) => useStore.getState().setTree(key, { entries: result.entries, loading: false }),
      (err: unknown) => useStore.getState().setTree(key, { entries: [], loading: false, error: String(err) }),
    )
  }, [key, dir, tree, workspaceID, runID])
  if (!tree || dir === null) return []
  return tree.entries
    .filter((entry) => entry.name.toLowerCase().startsWith(prefix))
    .slice(0, 50)
    .map((entry) => ({
      id: `${dir}${entry.name}`,
      label: `${entry.name}${entry.kind === 'dir' ? '/' : ''}`,
      insert: entry.kind === 'dir' ? `@${dir}${entry.name}/` : `@${dir}${entry.name} `,
      folder: entry.kind === 'dir',
    }))
}

/** Whether the @ list holds a file or folder of this name, or one that begins with a name that ends in ".". */
export function namesFile(run: Pick<RunRecord, 'id' | 'workspace_id'>, name: string): boolean {
  const typed = name.toLowerCase()
  const entries = useStore.getState().trees[filesKey(run.workspace_id, run.id, '')]?.entries ?? []
  return entries.some((entry) => entry.name.toLowerCase() === typed || (typed.endsWith('.') && entry.name.toLowerCase().startsWith(typed)))
}

function SuggestionIcon({ item }: { item: Suggestion }) {
  const Icon = item.insert.startsWith('@') ? (item.folder ? Folder : FileText) : item.id === btwCommand.name ? MessagesSquare : Slash
  // In a 20px box, as wide as a person's avatar, so names and files line up.
  return <Icon aria-hidden className="mx-0.75 size-3.5 shrink-0 text-icon-faint" />
}

/** Its label stays at the top while the group scrolls under it; the list's scroll padding keeps a row clear of it. */
function SuggestionGroup({ label, children }: { label: string; children: ReactNode }) {
  return (
    <ul role="group" aria-label={label}>
      <li aria-hidden className="sticky top-0 bg-raised px-2 pt-1.5 pb-0.5"><SectionLabel>{label}</SectionLabel></li>
      {children}
    </ul>
  )
}

/** People lead, then files; row n of them all is `${id}-${n}`. */
export function SuggestionList({ id, people, items, active, onPerson, onPick }: {
  id: string
  people: Member[]
  items: Suggestion[]
  active: number
  onPerson: (person: Member) => void
  onPick: (item: Suggestion) => void
}) {
  if (people.length + items.length === 0) return null
  return (
    <div className={cn(surface, 'absolute inset-x-0 bottom-full z-10 mb-2 flex max-h-64 animate-overlay-in flex-col overflow-hidden p-1 motion-reduce:animate-none')}>
      <div id={id} role="listbox" aria-label="Suggestions" className="min-h-0 scroll-pt-7 overflow-y-auto">
        {people.length > 0 && <SuggestionGroup label="People"><PeopleRows id={id} people={people} active={active} onPick={onPerson} /></SuggestionGroup>}
        {items.length > 0 && (
          <SuggestionGroup label={items[0]!.insert.startsWith('@') ? 'Files' : 'Commands'}>
            {items.map((item, index) => (
              <SuggestionRow key={item.id} id={`${id}-${people.length + index}`} active={people.length + index === active} onPick={() => onPick(item)}>
                <SuggestionIcon item={item} />
                <span className="max-w-[60%] min-w-20 shrink-0 truncate font-code text-ui-sm text-text">{item.label}</span>
                {item.detail && <span className="min-w-0 flex-1 truncate coarse:line-clamp-2 coarse:whitespace-normal">{item.detail}</span>}
              </SuggestionRow>
            ))}
          </SuggestionGroup>
        )}
      </div>
    </div>
  )
}

const footerCategories = ['mode', 'model', 'thought_level']

/** Older ACP adapters identify model and mode by their conventional IDs alone. */
export function optionCategory(option: ConfigOption): string | undefined {
  return option.category || (option.id === 'model' || option.id === 'mode' ? option.id : undefined)
}

function choices(option: ConfigOption): ConfigValue[] {
  return (option.options ?? []).flatMap((entry) => ('group' in entry ? entry.options : [entry]))
}

export function currentChoice(option: ConfigOption): ConfigValue | undefined {
  return choices(option).find((choice) => choice.value === option.currentValue)
}

const named = (option: ConfigOption) => `${option.name}: ${currentChoice(option)?.name ?? 'not set'}`

type OptionPillProps = {
  option: ConfigOption
  /** The agent whose logo leads the model pill. */
  harness: string
  /** The effort option a model pill also names and sets. */
  effort?: ConfigOption
  disabled: boolean
  /** Resolves to whether the agent took the value. */
  onSet: (option: ConfigOption, value: string) => Promise<boolean>
}

function EffortRow({ option, sending, onChoose }: { option: ConfigOption; sending?: string; onChoose: (value: string) => void }) {
  const label = useId()
  const [pointed, setPointed] = useState<string>()
  // A navigation key brings a click with it, in the same task, that must not choose.
  const byKey = useRef(false)
  const markKey = () => {
    byKey.current = true
    queueMicrotask(() => {
      byKey.current = false
    })
  }
  const levels = choices(option)
  const shown = pointed ?? option.currentValue
  return (
    <div className="flex shrink-0 flex-col gap-1.5 border-t border-seam px-2 pt-2">
      <span id={label} className="text-ui-sm font-medium text-muted">{option.name}</span>
      {/* A touch screen cannot fit the levels on one row, so it gets even rows instead of one left over. */}
      <RadioPills
        aria-labelledby={label}
        value={String(option.currentValue ?? '')}
        onBlur={() => setPointed(undefined)}
        onPointerLeave={() => setPointed(undefined)}
        style={{ '--columns': Math.ceil(levels.length / Math.ceil(levels.length / 4)) } as CSSProperties}
        className="w-full flex-wrap coarse:grid coarse:grid-cols-[repeat(var(--columns),minmax(0,1fr))]"
      >
        {levels.map((choice, index) => (
          <RadioPillsItem
            key={choice.value}
            value={choice.value}
            aria-busy={choice.value === sending || undefined}
            aria-describedby={choice.description ? `${label}-${index}` : undefined}
            className="coarse:justify-center coarse:px-1"
            onPointerEnter={() => setPointed(choice.value)}
            onFocus={() => {
              setPointed(choice.value)
              markKey()
            }}
            onClick={() => {
              if (!byKey.current) onChoose(choice.value)
            }}
            onKeyDown={(event) => {
              if (event.key === 'Enter') onChoose(choice.value)
              else if (event.key === 'Home' || event.key === 'End') markKey()
            }}
          >
            {choice.value === sending ? <Shimmer text={choice.name} /> : choice.name}
          </RadioPillsItem>
        ))}
      </RadioPills>
      {/* Every description shares one cell: each level keeps its own for a screen reader, and the cell never changes height. */}
      {levels.some((choice) => choice.description) && (
        <div className="grid text-ui-sm text-muted">
          {levels.map((choice, index) => (
            <p key={choice.value} id={`${label}-${index}`} className={cn('[grid-area:1/1]', choice.value !== shown && 'invisible')}>{choice.description}</p>
          ))}
        </div>
      )}
    </div>
  )
}

function OptionPill({ option, harness, effort, disabled, onSet }: OptionPillProps) {
  const [open, setOpen] = useState(false)
  const [sending, setSending] = useState<[ConfigOption, string]>()
  const queued = useRef<[ConfigOption, string]>(undefined)
  const inFlight = useRef(false)
  const latestSet = useRef(onSet)
  latestSet.current = onSet
  const coarse = useMediaQuery(coarsePointer)
  const busy = sending !== undefined
  useEffect(() => () => {
    queued.current = undefined
  }, [])
  // The picker's own request disables it too, and an effort change keeps it open.
  useEffect(() => {
    if (disabled && !busy) setOpen(false)
  }, [disabled, busy])
  const current = currentChoice(option)
  const unavailable = disabled || busy
  const changeOpen = (next: boolean) => {
    if (next && (unavailable || inFlight.current)) return
    setOpen(next)
  }
  const send = (target: ConfigOption, value: string) => {
    inFlight.current = true
    setSending([target, value])
    void latestSet.current(target, value).then((taken) => {
      inFlight.current = false
      setSending(undefined)
      const next = queued.current
      queued.current = undefined
      // After a refusal the next request would clear its error from the composer.
      if (next && taken) send(...next)
    })
  }
  // A pick made while another is on its way waits for it, so the last one wins.
  const select = (target: ConfigOption, value: string) => {
    if (target !== effort) setOpen(false)
    if (inFlight.current) queued.current = [target, value]
    else if (!disabled) send(target, value)
  }
  // Keep the trigger focusable so Radix can return focus on close, not after the request.
  const model = optionCategory(option) === 'model'
  const mode = optionCategory(option) === 'mode'
  // A pill with a mark folds to it; its name stays in the tooltip.
  const fold = model ? toolFold.model : mode ? toolFold.mode : undefined
  const name = effort ? `${named(option)}, ${named(effort)}` : named(option)
  const trigger = (
    <Button
      variant="ghost"
      size="sm"
      className={cn('h-7.5 min-w-0 shrink gap-1.5 px-2 coarse:px-2.75 aria-expanded:bg-hover aria-expanded:text-text', model ? cn('text-text', toolFold.modelGone) : mode && toolFold.modeGone)}
      aria-disabled={(unavailable && !(open && busy)) || undefined}
      aria-busy={busy || undefined}
      aria-label={name}
      hint={name}
    >
      {model ? <AgentGlyph agent={harness} colored className="size-3.5" /> : mode && <Shield />}
      <TextSwap
        className={cn(model ? 'max-w-[min(12rem,24cqw)]' : 'max-w-32', fold)}
        layerClassName="min-w-0 truncate"
      >
        {current?.name ?? option.name}
      </TextSwap>
      {effort && <TextSwap className={cn('text-icon-faint', toolFold.effort)}>{currentChoice(effort)?.name ?? effort.name}</TextSwap>}
      <ChevronDown className={cn('-ml-0.5 size-3 text-icon-faint', fold)} />
    </Button>
  )

  if (model) {
    const item = (choice: ConfigValue, group?: { group: string; name: string }) => (
      <CommandItem
        key={`value:${choice.value}`}
        value={JSON.stringify(choice.value)}
        keywords={[choice.value, choice.name, choice.description ?? '', group?.name ?? '', group?.group ?? '']}
        onSelect={() => select(option, choice.value)}
      >
        <span className="flex size-4 shrink-0 items-center">
          {choice.value === option.currentValue && <Check aria-hidden />}
        </span>
        <span className="flex min-w-0 flex-1 flex-col whitespace-normal py-1 [overflow-wrap:anywhere]">
          <span>{choice.name}</span>
          <span className="text-ui-sm text-muted">{choice.value}</span>
          {choice.description && <span className="text-ui-sm text-muted">{choice.description}</span>}
          {choice.value === option.currentValue && <span className="sr-only">Current model</span>}
        </span>
      </CommandItem>
    )
    return (
      <Popover open={open && (busy || !disabled)} onOpenChange={changeOpen}>
        <PopoverTrigger asChild>{trigger}</PopoverTrigger>
        <PopoverContent
          side="top"
          aria-label={option.name}
          className="flex flex-col overflow-hidden"
          onOpenAutoFocus={(event) => {
            const content = event.target as HTMLElement
            // A focused field raises a touch screen's keyboard over the list.
            const first = coarse ? content : content.querySelector<HTMLInputElement>('[cmdk-input]')
            if (first) {
              first.focus({ preventScroll: true })
              event.preventDefault()
            }
            content.querySelector('[cmdk-item][data-selected=true]')?.scrollIntoView({ block: 'nearest' })
          }}
        >
          <Command label={option.name} defaultValue={current ? JSON.stringify(current.value) : undefined} className="[&_[cmdk-input-wrapper]]:shrink-0">
            <CommandInput placeholder={`Search ${option.name.toLowerCase()}…`} aria-label={`Search ${option.name}`} />
            <CommandList className="min-h-0">
              <CommandEmpty>No models found. Try another search.</CommandEmpty>
              {(option.options ?? []).map((entry) => 'group' in entry ? (
                <CommandGroup
                  key={`group:${entry.group}`}
                  heading={entry.name}
                  className="[&_[cmdk-group-heading]]:whitespace-normal [&_[cmdk-group-heading]]:[overflow-wrap:anywhere]"
                >
                  {entry.options.map((choice) => item(choice, entry))}
                </CommandGroup>
              ) : item(entry))}
            </CommandList>
          </Command>
          {effort && (
            <EffortRow
              option={effort}
              sending={sending?.[0].id === effort.id ? sending[1] : undefined}
              onChoose={(value) => {
                if (inFlight.current || value !== effort.currentValue) select(effort, value)
              }}
            />
          )}
        </PopoverContent>
      </Popover>
    )
  }

  const item = (choice: ConfigValue) => (
    <MenuRadioItem
      key={choice.value}
      value={choice.value}
      description={choice.description ?? null}
      disabled={unavailable}
    >
      {choice.name}
    </MenuRadioItem>
  )
  return (
    <Menu open={open && !unavailable} onOpenChange={changeOpen}>
      <MenuTrigger asChild>{trigger}</MenuTrigger>
      <MenuContent align="start" side="top" className="w-[min(360px,calc(100vw-16px))]">
        <MenuLabel className="whitespace-normal [overflow-wrap:anywhere]">{option.name}</MenuLabel>
        <MenuRadioGroup value={String(option.currentValue ?? '')} onValueChange={(value) => select(option, value)}>
          {(option.options ?? []).map((entry) => 'group' in entry ? (
            <Fragment key={entry.group}>
              <MenuLabel className="whitespace-normal [overflow-wrap:anywhere]">{entry.name}</MenuLabel>
              {entry.options.map(item)}
            </Fragment>
          ) : item(entry))}
        </MenuRadioGroup>
      </MenuContent>
    </Menu>
  )
}

export function OptionPills({ options, harness, disabled, onSet }: {
  options: ConfigOption[]
  harness: string
  disabled: boolean
  onSet: (option: ConfigOption, value: string) => Promise<boolean>
}) {
  const shown = footerCategories.flatMap((category) => options.filter((option) => optionCategory(option) === category && option.type === 'select'))
  const model = shown.find((option) => optionCategory(option) === 'model')
  const effort = model && shown.find((option) => option.category === 'thought_level')
  return (
    <>
      {shown.filter((option) => option !== effort).map((option) => (
        <OptionPill key={`${harness}:${option.id}`} option={option} harness={harness} effort={option === model ? effort : undefined} disabled={disabled} onSet={onSet} />
      ))}
    </>
  )
}
