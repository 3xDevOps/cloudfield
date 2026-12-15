import { useId, useRef, useState } from 'react'
import { toast } from 'sonner'
import { Confirm } from '@/components/confirm'
import { History, Pencil } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { MemberRule, MemberRuleScope, MemberRuleUntil, MemberRuleWaiting } from '@/lib/member-rule-types'
import { runLabel } from '@/lib/status'
import { cn } from '@/lib/utils'
import { type Scope, ScopePills } from '@/routes/settings/memory-row'
import { useStore } from '@/store'

export const day = (iso: string) => new Date(iso).toLocaleDateString('en-GB', { day: 'numeric', month: 'short' })

const undoMs = 8000

function useRunTitle(): (id: string) => string {
  const runs = useStore((s) => s.runs)
  return (id) => (runs[id] ? runLabel(runs[id]) : id)
}

const times = (n: number, verb: string) => (n === 1 ? `${verb} once` : `${verb} ${n} times`)

export function countPart(rule: MemberRule): string {
  if (rule.enforcement === 'enforced') return times(rule.applied_count, 'applied')
  if (rule.used_count === undefined) return 'Judged: not counted'
  return rule.used_count === 0 ? 'not used' : times(rule.used_count, 'used')
}

function sourcePart(rule: MemberRule): string {
  const on = day(rule.said_at)
  switch (rule.source) {
    case 'message': return `You said this on ${on} in the Assistant`
    case 'settings': return `You wrote this on ${on} in Settings`
    case 'setup': return `You answered this on ${on} on the setup screen`
    case 'import': return `Imported on ${on}`
  }
}

function untilPart(rule: MemberRule, title: (id: string) => string): string | undefined {
  if (rule.until_at) return `until ${day(rule.until_at)}`
  const [kind, session] = rule.until_event?.split(':') ?? []
  if (!session) return undefined
  return kind === 'session_merged' ? `until ${title(session)}'s work is merged` : `until ${title(session)} ends`
}

/** The caption under a rule's words: where it was said, why, until when, and how often it applied. */
export function ruleCaption(rule: MemberRule, title: (id: string) => string): string {
  if (rule.held) return [`Since ${day(rule.said_at)}`, rule.held_at && `words forgotten ${day(rule.held_at)}`, countPart(rule)].filter(Boolean).join(' · ')
  return [
    sourcePart(rule),
    rule.reason && `because ${rule.reason}${rule.reason_by === 'assistant' ? ' (the Assistant’s summary)' : ''}`,
    !rule.lapsed && untilPart(rule, title),
    countPart(rule),
    rule.state === 'off' && `off since ${day(rule.changed_at)}`,
  ].filter(Boolean).join(' · ')
}

/** "1 h 20 min": the age of the oldest call a rule holds. */
export function waitAge(since: string, now = Date.now()): string {
  const minutes = Math.max(0, Math.floor((now - Date.parse(since)) / 60_000))
  if (minutes < 60) return `${minutes} min`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return minutes % 60 ? `${hours} h ${minutes % 60} min` : `${hours} h`
  return `${Math.floor(hours / 24)} d`
}

/** Calls held now because of the rule, each linked, so nothing waits on the member unseen. */
export function WaitingLine({ waiting }: { waiting?: MemberRuleWaiting }) {
  const title = useRunTitle()
  if (!waiting || waiting.count === 0) return null
  const openCard = (id: string) => {
    useStore.getState().setAssistantCard(id)
    useStore.getState().setAssistantOpen(true)
  }
  return (
    <Callout tone="needs-you" className="text-ui-sm">
      <span className="font-medium">Waiting on you: {waiting.count} · oldest {waitAge(waiting.oldest_at)}</span>
      {waiting.items.map((item) => (
        <span key={item.id}>
          {' · '}
          {item.kind === 'card'
            ? <Button variant="link" className="text-ui-sm" onClick={() => openCard(item.id)}>Card on {item.run_id ? title(item.run_id) : item.id}</Button>
            : item.run_id && <Button variant="link" className="text-ui-sm" onClick={() => useStore.getState().navigate('run', { runId: item.run_id! })}>{title(item.run_id)}</Button>}
        </span>
      ))}
    </Callout>
  )
}

export type UntilChoice = 'none' | 'today' | 'friday' | 'week' | 'pick'

const localDate = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`

export function untilFor(choice: UntilChoice, picked: string, now = new Date()): MemberRuleUntil | null {
  const d = new Date(now)
  switch (choice) {
    case 'none': return null
    case 'today': return { at: localDate(d) }
    case 'friday':
      d.setDate(d.getDate() + ((5 - d.getDay() + 7) % 7))
      return { at: localDate(d) }
    case 'week':
      d.setDate(d.getDate() + 7)
      return { at: localDate(d) }
    case 'pick': return picked ? { at: picked } : null
  }
}

export function UntilField({ choice, picked, onChoice, onPicked, disabled }: { choice: UntilChoice; picked: string; onChoice: (c: UntilChoice) => void; onPicked: (date: string) => void; disabled?: boolean }) {
  return (
    <span className="flex flex-wrap items-center gap-2">
      <Select value={choice} disabled={disabled} onValueChange={(value) => onChoice(value as UntilChoice)}>
        <SelectTrigger aria-label="Until" className="w-36"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value="none">No end</SelectItem>
          <SelectItem value="today">Today</SelectItem>
          <SelectItem value="friday">Friday</SelectItem>
          <SelectItem value="week">In a week</SelectItem>
          <SelectItem value="pick">Pick a date…</SelectItem>
        </SelectContent>
      </Select>
      {choice === 'pick' && <Input type="date" aria-label="Pick a date…" className="w-40" value={picked} disabled={disabled} onChange={(event) => onPicked(event.target.value)} />}
    </span>
  )
}

const quoted = (words: string) => `“${words}”`

function Badges({ rule, workspaceName }: { rule: MemberRule; workspaceName?: string }) {
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      {rule.lapsed
        ? <Badge>Ended {day(rule.until_at ?? rule.changed_at)}</Badge>
        : <Badge tone={rule.enforcement === 'enforced' ? 'done' : 'neutral'}>{rule.enforcement === 'enforced' ? 'Enforced' : 'Judged'}</Badge>}
      <Badge>{rule.workspace_id ? rule.workspace_name ?? workspaceName ?? rule.workspace_id : 'All my workspaces'}</Badge>
      {rule.work_id && <Badge>Only {rule.work_name ?? rule.work_id}</Badge>}
    </span>
  )
}

export type RowActions = {
  client: Api
  /** Switch off after on: only Off, Lift and reading remain. */
  readOnly: boolean
  phone: boolean
  activeWorkspace: string
  activeWorkspaceName?: string
  onChanged: (rule: MemberRule) => void
  /** `replaced` is the rule an edit superseded or Remove took off the page. */
  onReplaced: (gone: string, rule?: MemberRule) => void
  onOpen: (id: string) => void
  /** After Remove or Lift: the next row's first control, else the group heading. */
  onLeft: (id: string) => void
}

function useWrite() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const run = async (action: () => Promise<void>) => {
    setBusy(true)
    setError(null)
    try {
      await action()
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, setError, run }
}

function RuleEditor({ rule, actions, onDone }: { rule: MemberRule; actions: RowActions; onDone: () => void }) {
  const { client, activeWorkspace, activeWorkspaceName, onReplaced } = actions
  const [words, setWords] = useState(rule.words)
  const [reason, setReason] = useState(rule.reason ?? '')
  const [choice, setChoice] = useState<UntilChoice>(rule.until_at ? 'pick' : 'none')
  const [picked, setPicked] = useState(rule.until_at?.slice(0, 10) ?? '')
  const [untilTouched, setUntilTouched] = useState(false)
  const [scope, setScope] = useState<Scope>(rule.workspace_id ? 'workspace' : 'all')
  const { busy, error, run } = useWrite()
  const scopeChanged = scope !== (rule.workspace_id ? 'workspace' : 'all')
  const changed = words.trim() !== rule.words || reason.trim() !== (rule.reason ?? '') || untilTouched || scopeChanged
  const scopeTo: MemberRuleScope | null = scope === 'workspace' ? { workspace: rule.workspace_id ?? activeWorkspace } : null
  const save = () => run(async () => {
    const result = await client.assistantMemoryRuleEdit({
      id: rule.id,
      expected_changed_at: rule.changed_at,
      ...(words.trim() !== rule.words ? { words: words.trim() } : {}),
      ...(reason.trim() !== (rule.reason ?? '') ? { reason: reason.trim() } : {}),
      ...(untilTouched ? { until: untilFor(choice, picked) } : {}),
      ...(scopeChanged ? { scope: scopeTo } : {}),
    })
    onReplaced(rule.id, result.rule)
    onDone()
    toast('Rule saved', {
      duration: undoMs,
      action: {
        label: 'Undo',
        onClick: () => {
          client.assistantMemoryRuleUndo(result.rule.id).then(
            (undone) => {
              onReplaced(result.rule.id, undone.restored)
            },
            (err: unknown) => toast(errorSentence(err)),
          )
        },
      },
    })
  })
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <Textarea aria-label="Rule words" rows={2} value={words} disabled={busy} onChange={(event) => setWords(event.target.value)} />
      {rule.enforcement === 'enforced' && <p className="text-ui-sm text-muted">Changing the words does not change what is enforced. To change that, say it in the conversation.</p>}
      <Input aria-label="Why" placeholder="Why" value={reason} disabled={busy} onChange={(event) => setReason(event.target.value)} />
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-ui-sm text-muted">
        <span className="flex items-center gap-2">Until<UntilField choice={choice} picked={picked} disabled={busy} onChoice={(c) => { setChoice(c); setUntilTouched(true) }} onPicked={(d) => { setPicked(d); setUntilTouched(true) }} /></span>
        <span className="flex items-center gap-2">Applies to<ScopePills label="Applies to" value={scope} onChange={setScope} disabled={busy} workspace={rule.workspace_name ?? activeWorkspaceName} /></span>
      </div>
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" disabled={busy || !changed || words.trim() === '' || (scope === 'workspace' && !rule.workspace_id && !activeWorkspace)} onClick={() => void save()}>Save</Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={onDone}>Cancel</Button>
      </div>
    </div>
  )
}

function KeepLapsed({ rule, actions, onDone }: { rule: MemberRule; actions: RowActions; onDone: () => void }) {
  const [choice, setChoice] = useState<UntilChoice>('week')
  const [picked, setPicked] = useState('')
  const { busy, error, run } = useWrite()
  const keep = () => run(async () => {
    const result = await actions.client.assistantMemoryRuleEdit({ id: rule.id, expected_changed_at: rule.changed_at, until: untilFor(choice, picked) })
    actions.onReplaced(rule.id, result.rule)
    onDone()
  })
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2 text-ui-sm text-muted">
        Until<UntilField choice={choice} picked={picked} disabled={busy} onChoice={setChoice} onPicked={setPicked} />
      </div>
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" disabled={busy || (choice === 'pick' && !picked)} onClick={() => void keep()}>Keep</Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={onDone}>Cancel</Button>
      </div>
    </div>
  )
}

/** One rule in the member's words: badges, caption, what is enforced, and its switch, Edit and History. */
export function RuleRow({ rule, actions, workspaceName, selectable, selected, onSelect }: {
  rule: MemberRule
  actions: RowActions
  workspaceName?: string
  selectable?: boolean
  selected?: boolean
  onSelect?: (selected: boolean) => void
}) {
  const { client, readOnly, phone, onChanged, onReplaced, onOpen, onLeft } = actions
  const [mode, setMode] = useState<'view' | 'edit' | 'keep'>('view')
  const { busy, error, run } = useWrite()
  const title = useRunTitle()
  const wordsID = useId()
  const captionID = useId()
  const on = rule.state === 'active'
  const lapsed = rule.lapsed
  const showSwitch = !lapsed && (on || !readOnly)

  const setState = (next: boolean) => run(async () => {
    const result = await client.assistantMemoryRuleState({ id: rule.id, state: next ? 'active' : 'off', expected_changed_at: rule.changed_at })
    onChanged(result.rule)
    toast(next ? `Rule on: ${rule.words}` : `Rule off: ${rule.words}`, {
      duration: undoMs,
      ...(!readOnly && {
        action: {
          label: 'Undo',
          onClick: () => {
            client.assistantMemoryRuleState({ id: rule.id, state: next ? 'off' : 'active', expected_changed_at: result.rule.changed_at }).then(
              (back) => onChanged(back.rule),
              (err: unknown) => toast(errorSentence(err)),
            )
          },
        },
      }),
    })
  })
  const remove = () => run(async () => {
    await client.assistantMemoryRuleRemove(rule.id)
    onLeft(rule.id)
    onReplaced(rule.id)
  })

  return (
    <li id={`rule-${rule.id}`} data-rule={rule.id} className="flex min-w-0 scroll-mt-4 flex-col gap-1.5 px-3 py-3">
      <div className="flex items-start justify-between gap-3">
        {selectable && (
          <Checkbox aria-labelledby={wordsID} checked={selected} onCheckedChange={(checked) => onSelect?.(checked === true)} className="mt-0.5" />
        )}
        <p id={wordsID} className={cn('min-w-0 flex-1 text-ui font-medium break-words whitespace-pre-wrap', on || lapsed ? 'text-text' : 'text-muted')}>{quoted(rule.words)}</p>
        {showSwitch && mode !== 'edit' && (
          <label className="-my-2 -mr-2 flex min-h-11 min-w-11 shrink-0 cursor-pointer items-center justify-end gap-2 rounded-control px-2 text-ui-sm text-muted hover:bg-hover">
            {on ? 'On' : 'Off'}
            <Switch data-rule-switch={rule.id} checked={on} disabled={busy} aria-labelledby={wordsID} aria-describedby={captionID} onCheckedChange={(next) => void setState(next)} />
          </label>
        )}
      </div>
      {mode === 'edit'
        ? <RuleEditor rule={rule} actions={actions} onDone={() => setMode('view')} />
        : (
          <>
            <Badges rule={rule} workspaceName={workspaceName} />
            <p id={captionID} className="text-ui-sm text-muted">{ruleCaption(rule, title)}</p>
            {rule.enforcement === 'enforced' && rule.sentence && !lapsed && <p className="text-ui-sm text-text">Enforced as: {rule.sentence}</p>}
            <WaitingLine waiting={rule.waiting} />
            {lapsed
              ? mode === 'keep'
                ? <KeepLapsed rule={rule} actions={actions} onDone={() => setMode('view')} />
                : (
                  <div className="flex flex-wrap items-center gap-2 pt-1">
                    <p className="mr-auto text-ui-sm text-text">It no longer applies.</p>
                    {!readOnly && (
                      <div className={cn('flex gap-2', phone && 'w-full [&>*]:flex-1')}>
                        <Button size="sm" variant="secondary" disabled={busy} onClick={() => setMode('keep')}>Keep…</Button>
                        <Button size="sm" variant="ghost" disabled={busy} onClick={() => void remove()}>Remove</Button>
                      </div>
                    )}
                  </div>
                )
              : (
                <div className="flex gap-1 pt-0.5">
                  {!readOnly && <Button size="sm" variant="ghost" className="-ml-2" disabled={busy} onClick={() => setMode('edit')}><Pencil />Edit</Button>}
                  <Button size="sm" variant="ghost" className={cn(readOnly && '-ml-2')} onClick={() => onOpen(rule.id)}><History />{rule.versions > 1 ? `History ${rule.versions}` : 'History'}</Button>
                </div>
              )}
          </>
        )}
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
    </li>
  )
}

// The server's sentence reads "Asks you before …"; after "will no longer" it takes the verb's base form.
const lowerSentence = (sentence: string) => (sentence.charAt(0).toLowerCase() + sentence.slice(1)).replace(/^asks\b/, 'ask').replace(/\.$/, '')

/** A restriction kept after its words were forgotten: no words, the server's sentence, and Lift behind a confirmation. */
export function HoldRow({ rule, actions }: { rule: MemberRule; actions: RowActions }) {
  const { client, phone, onOpen, onReplaced, onLeft } = actions
  const [lifting, setLifting] = useState(false)
  const lifted = useRef(false)
  const title = useRunTitle()
  const sentence = rule.sentence ?? ''
  return (
    <li id={`rule-${rule.id}`} data-rule={rule.id} data-hold className="flex min-w-0 scroll-mt-4 flex-col gap-1.5 bg-state-needs-you-soft/40 px-3 py-3">
      <p className="text-ui font-medium text-text">Restriction kept · Review or lift</p>
      <Badges rule={rule} />
      <p className="text-ui-sm text-text">{sentence}</p>
      <p className="text-ui-sm text-muted">{ruleCaption(rule, title)}</p>
      <WaitingLine waiting={rule.waiting} />
      <div className={cn('flex gap-2 pt-1', phone ? 'w-full [&>*]:flex-1' : 'justify-end')}>
        <Button size="sm" variant="secondary" aria-label={`Review restriction: ${sentence}`} onClick={() => onOpen(rule.id)}>Review</Button>
        <Button size="sm" variant="ghost" aria-label={`Lift restriction: ${sentence}`} onClick={() => setLifting(true)}>Lift…</Button>
      </div>
      {lifting && (
        <Confirm
          title="Lift this restriction?"
          description={`Your Assistant will no longer ${lowerSentence(sentence)} because of it. Your other rules and the default still apply.`}
          action="Lift"
          onConfirm={async () => {
            await client.assistantMemoryRuleLiftHold(rule.id)
            lifted.current = true
          }}
          onClose={() => {
            setLifting(false)
            if (!lifted.current) return
            onLeft(rule.id)
            onReplaced(rule.id)
          }}
        />
      )}
    </li>
  )
}
