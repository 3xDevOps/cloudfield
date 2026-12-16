import { useCallback, useEffect, useId, useState } from 'react'
import { CapLine } from '@/components/assistant/setup/questions'
import { OrdinaryLines, SetupScreen } from '@/components/assistant/setup/setup-screen'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogTitle, stickyFooterClass } from '@/components/ui/dialog'
import { Radio, RadioGroup } from '@/components/ui/radio'
import { above, levelApi, levelLabel, levels, type LevelChange, type LevelGetResult, type LevelWorkspace } from '@/lib/assistant-level'
import { carryAnswersFeature, setupApi, type SetupForm, type SetupOption } from '@/lib/assistant-setup'
import { useIsMobile } from '@/lib/breakpoints'
import { clockTime, errorSentence } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useAssistantMemory, useAssistantRules } from '@/store/hooks'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'

function setupState(form: SetupForm): string {
  const r = form.record
  if (!r) return 'Not answered'
  if (r.outcome === 'answered') return `Answered · ${clockTime(r.answered_at ?? r.changed_at)}`
  if (r.outcome === 'kept') return 'Kept your earlier settings'
  if (r.outcome === 'card_shown') return 'Not answered'
  return 'Using the defaults'
}

function workspaceLine(w: LevelWorkspace, level: string): string | null {
  if (w.pause || w.effective === 'paused') return `${w.name}: paused`
  if (w.revoked) return `${w.name}: revoked`
  if (w.pending) return `${w.name}: not applied yet`
  if (w.effective && w.effective !== level) return `${w.name}: ${levelLabel(w.effective)}, the most your team allows there`
  return null
}

/** The level that applies where a cap lowers the saved one in every workspace, or null. */
function appliedEverywhere(read: LevelGetResult, level: string): string | null {
  const active = read.workspaces.filter((w) => !w.pause && !w.revoked && !w.pending && w.effective && w.effective !== 'paused')
  if (active.length === 0 || active.length !== read.workspaces.length) return null
  const applied = active[0].effective!
  return applied !== level && active.every((w) => w.effective === applied) ? applied : null
}

function levelHelp(read: LevelGetResult): string {
  if (!read.level) return 'Not set'
  const applied = appliedEverywhere(read, read.level.level)
  return applied
    ? `Saved: ${levelLabel(read.level.level)} · Applies: ${levelLabel(applied)}, the most your team allows`
    : levelLabel(read.level.level)
}

const viaNames: Record<string, string> = { dashboard: 'from the dashboard', cli: 'from the CLI' }

function changeLine(c: LevelChange): string {
  return `${clockTime(c.at)} · Level set to ${levelLabel(c.to)} · ${viaNames[c.via] ?? `via ${c.via}`}`
}

/** What the setup's third question saved: its chips by name and the member's own line. */
function askFirstLine(form: SetupForm): string {
  const q = form.questions.find((x) => x.kind === 'ask_first')
  const chips = q?.options.filter((o) => form.prefill.chips.includes(o.id)).map((o) => o.label) ?? []
  const items = [...chips, ...(form.prefill.typed ? [`“${form.prefill.typed}”`] : [])]
  return items.length > 0 ? items.join(', ') : 'Nothing yet.'
}

/**
 * The level editor. It saves against the version it opened on, so a change made elsewhere meanwhile is refused rather
 * than overwritten. A level above the team's limit in every workspace stays a choice, tagged with the limit. It opens on
 * the saved level; with none saved, on the most the team allows. On a phone it is a bottom sheet with Save pinned. The
 * server refuses a raise from a connection without a signed-in device, which the dashboard the server serves never has,
 * so there it offers only the saved level and those below.
 */
function LevelEditor({ read, base, onSaved, onCancel }: { read: LevelGetResult; base: number; onSaved: () => void; onCancel: () => void }) {
  const level = read.level?.level ?? ''
  const capped = (id: string) => read.workspaces.length > 0 && read.workspaces.every((w) => above(id, w.max))
  const inPerson = useStore((s) => s.capabilities?.gateway !== 'server')
  const raise = (id: string) => !inPerson && above(id, level || 'ask_everything')
  const allowed = levels.find((l) => !capped(l.id))
  const [choice, setChoice] = useState(() => level || levels.find((l) => !capped(l.id) && !raise(l.id))?.id || '')
  const whyId = useId()
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const phone = useIsMobile()
  const save = () => {
    setSaving(true)
    setSaveError(null)
    levelApi.set(choice, base).then(onSaved, (err: unknown) => setSaveError(errorSentence(err))).finally(() => setSaving(false))
  }
  const body = (
    <>
      <RadioGroup aria-label="Level" aria-describedby={inPerson ? undefined : whyId} value={choice} onValueChange={setChoice} disabled={saving}>
        {levels.map((l) => (
          <label key={l.id} className={cn('flex min-h-8 items-center gap-2 text-ui-sm coarse:min-h-11', raise(l.id) && 'text-muted')}>
            <Radio value={l.id} disabled={raise(l.id)} />
            {l.name}
            {capped(l.id) && allowed && (
              <span className="rounded-control bg-chrome px-1.5 py-0.5 text-ui-xs text-muted">Team limit: {allowed.name}</span>
            )}
          </label>
        ))}
      </RadioGroup>
      {!inPerson && <p id={whyId} className="text-ui-sm text-muted">Raising your level needs the Cloudfield app or CLI on a signed-in device.</p>}
      {saveError && <p role="alert" className="text-ui-sm text-state-failed">{saveError}</p>}
      <div className={cn('flex gap-2', phone && stickyFooterClass)}>
        <Button size="sm" variant="primary" disabled={saving || !choice || choice === level} onClick={save}>
          {saving ? 'Saving…' : 'Save'}
        </Button>
        <Button size="sm" variant="secondary" disabled={saving} onClick={onCancel}>Cancel</Button>
      </div>
    </>
  )
  if (phone) {
    return (
      <Dialog open onOpenChange={(open) => !open && onCancel()}>
        <DialogContent aria-describedby={undefined} className="flex flex-col gap-3 p-4">
          <DialogTitle>Level</DialogTitle>
          {body}
        </DialogContent>
      </Dialog>
    )
  }
  return <div className="flex flex-col gap-2">{body}</div>
}

/**
 * The member's level, where a cap, a Pause or a revoked grant changes it, why the team's limit applies, and each change
 * with its words.
 */
function LevelRows({ identity, generation, setUp, options, onSaved }: {
  identity: string | null
  generation: number
  /** Whether the member saved the setup; the server saves a level only after it. */
  setUp: boolean
  /** The setup's level options, whose caps say why a saved level is lowered. */
  options: SetupOption[]
  onSaved: () => void
}) {
  const [read, setRead] = useState<LevelGetResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [editBase, setEditBase] = useState<number | null>(null)

  const load = useCallback(() => {
    levelApi.get().then((r) => {
      if (useStore.getState().identityKey === identity) {
        setRead(r)
        setError(null)
      }
    }, (err: unknown) => {
      if (useStore.getState().identityKey === identity) setError(errorSentence(err))
    })
  }, [identity])

  useEffect(() => {
    load()
    window.addEventListener('focus', load)
    return () => window.removeEventListener('focus', load)
  }, [load, generation])

  if (error) return <SettingRow label="Level" help={error} control={<TryAgain onClick={load} />} />
  if (!read) return <SettingRow label="Level" help="Reading your level…" />
  const level = read.level?.level ?? ''
  const lines = read.workspaces.map((w) => workspaceLine(w, level)).filter((l): l is string => l !== null)
  const cap = options.find((o) => o.id === level)?.cap
  return (
    <>
      <SettingRow
        label="Level"
        help={levelHelp(read)}
        stackControl
        control={setUp && editBase === null && <Button size="sm" variant="secondary" onClick={() => setEditBase(read.level?.version ?? 0)}>Change</Button>}
      >
        {lines.length > 0 && <ul className="flex flex-col gap-0.5 text-ui-sm text-muted">{lines.map((l) => <li key={l}>{l}</li>)}</ul>}
        {cap && <CapLine cap={cap} />}
        {editBase !== null && (
          <LevelEditor read={read} base={editBase} onCancel={() => setEditBase(null)} onSaved={() => {
            setEditBase(null)
            onSaved()
          }} />
        )}
      </SettingRow>
      <SettingRow label="Changes" help={read.changes.length === 0 ? 'No changes yet.' : undefined}>
        {read.changes.length > 0 && (
          <ul className="flex flex-col gap-2 text-ui-sm">
            {read.changes.map((c) => (
              <li key={c.version} className="flex flex-col gap-0.5">
                <span>{changeLine(c)}</span>
                {c.words && <span className="text-muted">“{c.words}”</span>}
              </li>
            ))}
          </ul>
        )}
      </SettingRow>
    </>
  )
}

/**
 * Settings → Assistant → How I work: the level, the setup answers, and the form to change them, while carried answers
 * are on. A save in either part reads both again. Each signed-in member gets their own, so no draft crosses accounts.
 */
export function HowIWorkSection() {
  const identity = useStore((s) => s.identityKey)
  return <HowIWork key={identity ?? ''} identity={identity} />
}

function HowIWork({ identity }: { identity: string | null }) {
  const on = useStore((s) => !!s.info?.features?.includes(carryAnswersFeature))
  const memory = useAssistantMemory()
  const rules = useAssistantRules()
  const rulesPage = memory || rules
  const [form, setForm] = useState<SetupForm | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [open, setOpen] = useState(false)
  const [notice, setNotice] = useState<string | null>(null)
  const [generation, setGeneration] = useState(0)
  const saved = useCallback(() => setGeneration((g) => g + 1), [])

  const load = useCallback(() => {
    setError(null)
    setupApi.get().then((f) => {
      if (useStore.getState().identityKey === identity) setForm(f)
    }, (err: unknown) => {
      if (useStore.getState().identityKey === identity) setError(errorSentence(err))
    })
  }, [identity])

  useEffect(() => {
    if (!on) return
    load()
    window.addEventListener('focus', load)
    return () => window.removeEventListener('focus', load)
  }, [on, load, generation])

  if (!on) return null
  const answered = !!form?.record?.set_up_at
  const review = () => {
    setNotice(null)
    setOpen(true)
  }
  return (
    <SettingsSection title="How I work" id="how-i-work" scope="Your account">
      {form?.assistant_off && (
        <div className="px-4 py-3">
          <Callout role="status" tone="neutral" className="text-ui-sm">The Assistant is off. What you save here applies once you turn it on.</Callout>
        </div>
      )}
      <LevelRows identity={identity} generation={generation} onSaved={saved} setUp={answered}
        options={form?.questions.find((q) => q.kind === 'level')?.options ?? []} />
      {form && form.ordinary.length > 0 && !open && (
        <SettingRow label="Ordinary sessions"><OrdinaryLines lines={form.ordinary} /></SettingRow>
      )}
      {form && answered && form.questions.some((q) => q.kind === 'ask_first') && (
        <SettingRow label="Ask me first about" help={askFirstLine(form)} stackControl
          control={!open && (
            <>
              <Button size="sm" variant="secondary" aria-label="Change what I ask first" onClick={review}>Change</Button>
              {rulesPage && <Button size="sm" variant="secondary" onClick={() => useStore.getState().navigate('settings', { section: 'rules' })}>All rules</Button>}
            </>
          )} />
      )}
      <SettingRow
        label="Setup"
        stackControl
        help={error ?? (form ? (answered ? setupState(form) : 'You have not answered the setup questions.') : 'Reading the setup…')}
        control={error
          ? <TryAgain onClick={load} />
          : form && !open && <Button size="sm" variant="secondary" onClick={review}>{answered ? 'Review all answers' : 'Answer them now'}</Button>}
      >
        {notice && <p role="status" className="text-ui-sm text-muted">{notice}</p>}
        {form && open && (
          <SetupScreen form={{ ...form, offer: 'none' }} onCancel={() => setOpen(false)} onForm={(f) => {
            setForm(f)
            saved()
          }} onDone={(line) => {
            setNotice(line)
            setOpen(false)
            saved()
          }} />
        )}
      </SettingRow>
    </SettingsSection>
  )
}
