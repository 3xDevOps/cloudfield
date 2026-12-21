import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import type * as React from 'react'
import { DictationButton } from '@/components/dictation/dictation-button'
import { DictationNotice } from '@/components/dictation/dictation-notice'
import { AgentPicker, customAgent, launchable, type PickedLogin } from '@/components/launch/agent-picker'
import { EffortPicker } from '@/components/launch/effort-picker'
import { LaunchImageButton, LaunchImageThumbs, type LaunchImages } from '@/components/launch/launch-images'
import { ModeControl, ModeSelect } from '@/components/launch/mode-control'
import { ModelPicker } from '@/components/launch/model-picker'
import { initialMode, modeRefusal, refusals } from '@/components/launch/modes'
import { Callout } from '@/components/ui/callout'
import { FormField } from '@/components/ui/form-field'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { api, type Api } from '@/lib/api'
import { noteTextOnlyPaste } from '@/lib/clipboard'
import { message } from '@/lib/format'
import { clipboardFiles } from '@/lib/term-clipboard'
import type { AgentInfo, LaunchDefaultsResult, LaunchMode } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { type LaunchDefaultsRead, rememberedChoice } from '@/store/launch-defaults'

function preselect(list: AgentInfo[], saved: LaunchDefaultsResult | null, preferred?: string, fallback?: string): string {
  const { launchDefaults, runs } = useStore.getState()
  const ok = list.filter(launchable)
  const can = (name?: string): name is string => !!name && ok.some((agent) => agent.name === name)
  if (can(preferred)) return preferred
  if (saved && can(saved.defaults.agent)) return saved.defaults.agent
  if (can(fallback)) return fallback
  const last = saved ? undefined : ok.filter((agent) => launchDefaults[agent.name]).sort((a, b) => launchDefaults[b.name].at - launchDefaults[a.name].at)[0]
  if (last) return last.name
  const recent = Object.values(runs)
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
    .find((run) => ok.some((agent) => agent.name === run.harness))
  return recent?.harness ?? ok[0]?.name ?? ''
}

/** The agent, mode, model and effort a launch uses, reloaded for each account; `preferred`
 * wins the first pick when that agent can launch, with `preferredModel` and `preferredEffort`;
 * `fallback` comes right after the saved agent.
 * The first pick waits for `saved`, the server's saved choices, or uses this
 * browser's when the server keeps none or cannot be read. */
export function useAgentChoice({ account, ownAccountID, saved, preferred, preferredModel, preferredEffort, fallback, initial, open = true, hold = false, pick = 0, client = api }: {
  account: string
  ownAccountID: string
  saved: LaunchDefaultsRead
  preferred?: string
  preferredModel?: string
  preferredEffort?: string
  fallback?: string
  open?: boolean
  initial?: { harness: string; mode: LaunchMode; model: string; effort: string }
  /** Holds the first pick while the caller may still switch `account`. */
  hold?: boolean
  /** A change picks again from the saved choices, replacing the current agent. */
  pick?: number
  client?: Api
}) {
  // current turns false while a new read runs, so the last list can stay on screen until it answers.
  const [listed, setListed] = useState<{ account: string; agents: AgentInfo[]; current: boolean } | null>(null)
  const agents = listed?.current && listed.account === account ? listed.agents : null
  const [agentError, setAgentError] = useState<string | null>(null)
  const [harness, setHarness] = useState(initial?.harness ?? '')
  const [mode, setMode] = useState<LaunchMode>(initial?.mode ?? 'tui')
  const [model, setModel] = useState(initial?.model ?? '')
  const [effort, setEffort] = useState(initial?.effort ?? '')
  const [attempt, setAttempt] = useState(0)
  const savedReady = saved.fresh
  const choice = useRef({ harness, mode, preferred, preferredModel, preferredEffort, fallback, saved: saved.result, pick })
  choice.current = { ...choice.current, harness, mode, saved: saved.result }

  const choose = useCallback((name: string, list: AgentInfo[]) => {
    setHarness(name)
    const info = list.find((item) => item.name === name)
    const last = rememberedChoice(name, choice.current.saved)
    setMode(initialMode(info, name, last.mode))
    setModel(last.model ?? '')
    setEffort((current) => (info?.effort_levels?.includes(current) ? current : ''))
  }, [])

  useEffect(() => {
    if (!open) return
    let live = true
    setListed((last) => last && { ...last, current: false })
    setAgentError(null)
    client.agentList(account && account !== ownAccountID ? account : undefined).then((list) => {
      if (live) setListed({ account, agents: list, current: true })
    }).catch((err) => {
      if (!live) return
      setListed({ account, agents: [], current: true })
      setAgentError(message(err))
    })
    return () => { live = false }
  }, [account, ownAccountID, client, attempt, open])

  useEffect(() => {
    if (!agents || agentError !== null || !savedReady || hold) return
    const current = choice.current
    const repick = current.pick !== pick
    current.pick = pick
    const keep = !repick && (current.harness === customAgent || agents.some((item) => item.name === current.harness && launchable(item)))
    if (!keep) {
      const name = preselect(agents, current.saved, current.preferred, current.fallback)
      choose(name, agents)
      if (name === current.preferred && current.preferredModel !== undefined) setModel(current.preferredModel)
      if (name === current.preferred && current.preferredEffort !== undefined) setEffort(current.preferredEffort)
    }
    else if (modeRefusal(agents.find((item) => item.name === current.harness), current.harness, current.mode)) setMode('tui')
  }, [agents, agentError, savedReady, hold, pick, choose])

  const agent = (agents ?? listed?.agents)?.find((item) => item.name === harness)
  const noAgents = agents !== null && agentError === null && !agents.some((item) => item.installed)
  return {
    agents,
    lastAgents: listed?.agents ?? null,
    agentError,
    agent,
    accountMemberID: account && account !== ownAccountID ? account : undefined,
    harness,
    mode,
    setMode,
    model,
    setModel,
    effort,
    setEffort,
    effortLevels: agent?.effort_levels ?? [],
    noAgents,
    choose: (name: string) => choose(name, agents ?? []),
    reload: () => setAttempt((n) => n + 1),
  }
}

export function RunFields({ choice, task, onTask, onSetUp, disabled = false }: {
  choice: ReturnType<typeof useAgentChoice>
  task: string
  onTask: (task: string) => void
  onSetUp: () => void
  disabled?: boolean
}) {
  return (
    <>
      <TaskField mode={choice.mode} task={task} onTask={onTask} />
      <AgentField choice={choice} onSetUp={onSetUp} disabled={disabled} />
      <AgentOptions choice={choice} onSetUp={onSetUp} disabled={disabled} />
    </>
  )
}

export function AgentField({ choice, onSetUp, onChoice, owner, picked, disabled = false }: {
  choice: ReturnType<typeof useAgentChoice>
  onSetUp: () => void
  onChoice?: () => void
  owner?: string
  picked?: PickedLogin
  disabled?: boolean
}) {
  const { agents, lastAgents, harness, noAgents } = choice
  const shown = agents ?? lastAgents
  return shown === null ? (
    <div className="flex flex-col gap-1">
      <Label asChild>
        <p>Agent</p>
      </Label>
      <p role="status" className="flex h-8 items-center px-2 text-ui-sm text-muted coarse:h-11">Loading agents…</p>
    </div>
  ) : (
    <div aria-busy={agents === null} className={cn(agents === null && 'opacity-60')}>
      <AgentPicker
        label="Agent"
        agents={shown}
        value={harness}
        onChange={(name) => { onChoice?.(); choice.choose(name) }}
        onSetUp={noAgents ? undefined : onSetUp}
        owner={owner}
        picked={picked}
        disabled={disabled || agents === null}
      />
    </div>
  )
}

/** The task box. `shared` titles a notice over text handed over from elsewhere, which shows whole until edited; `chips` sit
 * above the text with the attached images, and `tools` in the row under it, between Attach and Dictate. */
export function TaskField({ mode, task, onTask, autoFocus = false, shared, chips, tools, disabled = false, images }: {
  mode: LaunchMode
  task: string
  onTask: (task: string) => void
  autoFocus?: boolean
  shared?: string
  chips?: React.ReactNode
  tools?: React.ReactNode
  disabled?: boolean
  images?: LaunchImages
}) {
  const id = useId()
  const headless = mode === 'headless'
  const characters = [...task].length
  const lines = task.split('\n').length
  const imageNote = headless
    ? `A Background session cannot take images: its task is text only and it takes no input after it starts.${images ? ' Enhanced attaches images to the task.' : ''}`
    : images
      ? "Enhanced attaches images to the task. In Standard, paste them into the session's message box once it starts."
      : "The task takes text only. Paste images into the session's message box once it starts."
  return (
    <>
      {shared && (
        <Callout tone="neutral" role="status" title={shared}>
          {characters} {characters === 1 ? 'character' : 'characters'}, {lines} {lines === 1 ? 'line' : 'lines'}. Nothing runs until you choose Launch.
        </Callout>
      )}
      <div className="flex min-w-0 flex-col gap-1.5">
        {/* New session names the box by its placeholder and says in its footer why Launch is off. */}
        <div className={cn('flex items-baseline gap-1.5', tools && 'sr-only')}>
          <Label htmlFor={id}>Task</Label>
          {headless && !tools && <span id={`${id}-help`} className="text-ui-sm text-muted">Required in Background mode.</span>}
        </div>
        <TaskBox
          id={id}
          aria-describedby={headless && !tools ? `${id}-help` : undefined}
          className={shared ? 'max-h-none' : 'max-h-80'}
          autoFocus={autoFocus}
          readOnly={disabled}
          required={headless}
          value={task}
          onTask={onTask}
          images={images}
          imagesOff={mode !== 'acp'}
          imageNote={imageNote}
          chips={chips}
          tools={tools}
        />
      </div>
    </>
  )
}

/** New session's pickers as pills in the task box's tools row: agent, model, effort and mode. */
export function LaunchTools({ choice, onSetUp, onChoice, owner, picked, disabled = false }: {
  choice: ReturnType<typeof useAgentChoice>
  onSetUp: () => void
  onChoice: () => void
  owner?: string
  picked?: PickedLogin
  disabled?: boolean
}) {
  const { agents, lastAgents, agent, harness, mode, noAgents } = choice
  const shown = agents ?? lastAgents
  return (
    <>
      {shown === null ? (
        <p role="status" className="flex h-7.5 items-center px-2 text-ui text-muted coarse:h-11">Loading agents…</p>
      ) : (
        <span aria-busy={agents === null} className={cn('flex min-w-0', agents === null && 'opacity-muted')}>
          <AgentPicker
            look="pill"
            label="Agent"
            agents={shown}
            value={harness}
            onChange={(name) => { onChoice(); choice.choose(name) }}
            onSetUp={noAgents ? undefined : onSetUp}
            owner={owner}
            picked={picked}
            disabled={disabled || agents === null}
          />
        </span>
      )}
      {harness && (
        <>
          <ModelPicker look="pill" aria-label="Model" harness={harness} accountMemberID={choice.accountMemberID} value={choice.model} onChange={(next) => { onChoice(); choice.setModel(next) }} disabled={disabled} />
          {choice.effortLevels.length > 0 && (
            <EffortPicker look="pill" aria-label="Effort" levels={choice.effortLevels} value={choice.effort} onChange={(next) => { onChoice(); choice.setEffort(next) }} disabled={disabled} />
          )}
          <ModeSelect value={mode} onChange={(next) => { onChoice(); choice.setMode(next) }} refused={refusals(agent, harness)} onSetUp={onSetUp} disabled={disabled} />
        </>
      )}
    </>
  )
}

export function AgentOptions({ choice, onSetUp, onChoice, disabled = false }: {
  choice: ReturnType<typeof useAgentChoice>
  onSetUp: () => void
  onChoice?: () => void
  disabled?: boolean
}) {
  const { agent, harness, mode } = choice
  const effort = choice.effortLevels.length > 0
  if (!harness) return null
  return (
    <>
      <ModeControl label="Mode" value={mode} onChange={(next) => { onChoice?.(); choice.setMode(next) }} refused={refusals(agent, harness)} onSetUp={onSetUp} />
      <div className={cn('grid gap-2', effort && 'grid-cols-[minmax(0,2fr)_minmax(0,1fr)]')}>
        <ModelField harness={harness} accountMemberID={choice.accountMemberID} value={choice.model} onChange={(next) => { onChoice?.(); choice.setModel(next) }} disabled={disabled} />
        {effort && <EffortField levels={choice.effortLevels} value={choice.effort} onChange={(next) => { onChoice?.(); choice.setEffort(next) }} disabled={disabled} />}
      </div>
    </>
  )
}

/** The composer's text box: chips and images over the text, the tools row under it. With `imagesOff` the box takes no
 * images and Attach stays in place, off, with `imageNote` as the reason. */
function TaskBox({ onTask, images: offered, imagesOff, imageNote, chips, tools, className, ...props }: React.ComponentProps<'textarea'> & {
  value: string
  onTask: (task: string) => void
  images?: LaunchImages
  imagesOff: boolean
  imageNote: string
  chips?: React.ReactNode
  tools?: React.ReactNode
}) {
  const textarea = useRef<HTMLTextAreaElement>(null)
  const textSize = useStore((s) => s.textSize)
  useLayoutEffect(() => {
    const el = textarea.current
    if (!el) return
    const resize = () => {
      el.style.height = '0px'
      const style = getComputedStyle(el)
      const maxHeight = Number.parseFloat(style.maxHeight)
      const borderHeight = Number.parseFloat(style.borderTopWidth) + Number.parseFloat(style.borderBottomWidth)
      const contentHeight = el.scrollHeight + borderHeight
      const height = Number.isFinite(maxHeight) ? Math.min(contentHeight, maxHeight) : contentHeight
      el.style.height = `${height}px`
      el.style.overflowY = contentHeight > height ? 'auto' : 'hidden'
    }
    resize()
    const frame = requestAnimationFrame(resize)
    let width = el.getBoundingClientRect().width
    const observer = new ResizeObserver(([entry]) => {
      if (entry.contentRect.width === width) return
      width = entry.contentRect.width
      resize()
    })
    observer.observe(el)
    return () => {
      cancelAnimationFrame(frame)
      observer.disconnect()
    }
  }, [props.value, textSize])
  const images = imagesOff ? undefined : offered
  const thumbs = images && images.images.length > 0
  return (
    <div
      className="relative flex min-w-0 flex-col rounded-composer bg-canvas shadow-field transition-shadow hover:shadow-field-hover focus-within:shadow-field-focus motion-reduce:transition-none forced-colors:outline-1 forced-colors:outline-solid"
      onDragOver={images && !props.readOnly ? (event) => { if (event.dataTransfer.types.includes('Files')) event.preventDefault() } : undefined}
      onDrop={images && !props.readOnly ? (event) => {
        const files = clipboardFiles(event.dataTransfer)
        if (!files.length) return
        event.preventDefault()
        images.add(files)
      } : undefined}
    >
      {(chips || thumbs) && (
        <div className="flex min-w-0 flex-wrap gap-1.5 px-2.5 pt-2.5">
          {chips}
          {images && <LaunchImageThumbs images={images} disabled={Boolean(props.readOnly)} />}
        </div>
      )}
      <Textarea
        variant="embedded"
        rows={3}
        placeholder="What should the agent do?"
        className={cn('resize-none px-3 pt-2.5 text-prose', className)}
        onChange={(event) => onTask(event.target.value)}
        onPaste={images ? (event) => {
          const files = clipboardFiles(event.clipboardData)
          if (props.readOnly || !files.length) return
          if (!event.clipboardData.getData('text/plain').trim()) event.preventDefault()
          images.add(files)
        } : (event) => noteTextOnlyPaste(event, imageNote)}
        {...props}
        ref={textarea}
      />
      <div className="flex min-w-0 items-start gap-0.5 px-1.5 pt-1 pb-1.5">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-0.5">
          {offered && <LaunchImageButton images={offered} refusal={imagesOff ? imageNote : undefined} disabled={Boolean(props.readOnly)} />}
          {tools}
        </div>
        <DictationButton textarea={textarea} onInsert={onTask} />
      </div>
      <div className="px-3 pb-2 empty:hidden"><DictationNotice textarea={textarea} /></div>
      {images?.error && <p role="alert" className="px-3 pb-2 text-ui-sm text-state-failed">{images.error}</p>}
    </div>
  )
}

export function ModelField({ harness, accountMemberID, value, onChange, disabled = false }: {
  harness: string
  accountMemberID?: string
  value: string
  onChange: (model: string) => void
  disabled?: boolean
}) {
  return (
    <FormField label="Model">
      <ModelPicker harness={harness} accountMemberID={accountMemberID} value={value} onChange={onChange} disabled={disabled} />
    </FormField>
  )
}

export function EffortField({ levels, value, onChange, disabled = false }: {
  levels: string[]
  value: string
  onChange: (effort: string) => void
  disabled?: boolean
}) {
  return (
    <FormField label="Effort">
      <EffortPicker levels={levels} value={value} onChange={onChange} disabled={disabled} />
    </FormField>
  )
}

export function needsTask(mode: LaunchMode, task: string): boolean {
  return mode === 'headless' && task.trim() === ''
}
